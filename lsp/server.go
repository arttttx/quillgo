package lsp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// pending — запрос редактора, ответ на который придёт от gopls.
type pending struct {
	method string
	d      *doc // документ QuillGo, к которому относятся позиции (или nil)
}

// goplsRequest — запрос gopls к редактору (ответ надо поправить по пути назад).
type goplsRequest struct {
	method string
	params json.RawMessage
}

// Server — прокси между редактором и gopls.
type Server struct {
	client *conn
	gopls  *conn
	cmd    *exec.Cmd

	mu      sync.Mutex
	docs    map[string]*doc // по пути исходника
	byGen   map[string]*doc // по пути, под которым документ знает gopls
	dirs    map[string]*dirState
	pendC   map[string]pending      // запросы редактора -> gopls
	pendG   map[string]goplsRequest // запросы gopls -> редактора
	lastCmp *doc                    // документ последнего completion (для resolve)
	warned  map[string]bool         // показанные предупреждения (warnOnce)

	tmp     string
	overlay map[string]string // путь в пакете -> временный файл (для go list)
	ovFile  string
	ovVer   int
	mods    map[string][2]string // каталог go.mod -> [путь модуля, каталог]

	goplsPath string
	rootPath  string
	logger    *log.Logger
	exiting   atomic.Bool
}

// Run запускает сервер на r/w (обычно stdin/stdout).
func Run(r io.Reader, w io.Writer, args []string) error {
	s := &Server{
		client: newConn(r, w),
		docs:   map[string]*doc{}, byGen: map[string]*doc{}, dirs: map[string]*dirState{},
		pendC: map[string]pending{}, pendG: map[string]goplsRequest{}, warned: map[string]bool{},
		overlay: map[string]string{}, mods: map[string][2]string{},
		logger: log.New(io.Discard, "qgo-lsp ", log.Ltime|log.Lmicroseconds),
	}
	if p := os.Getenv("QGO_LSP_LOG"); p != "" {
		if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			defer f.Close()
			s.logger.SetOutput(f)
		}
	}
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-gopls" {
			s.goplsPath = args[i+1]
		}
	}
	tmp, err := os.MkdirTemp("", "qgo-lsp-")
	if err != nil {
		return err
	}
	s.tmp = tmp
	defer os.RemoveAll(tmp)
	defer s.shutdown()

	for {
		m, err := s.client.read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if m.Method == "exit" {
			s.exiting.Store(true)
			if s.gopls != nil {
				s.gopls.write(m)
			}
			return nil
		}
		s.fromClient(m)
	}
}

// shutdown дописывает очереди и останавливает gopls.
func (s *Server) shutdown() {
	s.exiting.Store(true)
	s.mu.Lock()
	for _, ds := range s.dirs {
		if ds.timer != nil {
			ds.timer.Stop()
			ds.timer = nil
		}
	}
	s.mu.Unlock()
	if s.gopls != nil {
		s.gopls.flush(time.Second)
		s.gopls.close()
	}
	if s.cmd != nil && s.cmd.Process != nil {
		done := make(chan struct{})
		go func() { s.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			s.cmd.Process.Kill()
		}
	}
	s.client.flush(time.Second)
	s.client.close()
}

// ---------------------------------------------------------------- gopls

func (s *Server) findGopls() string {
	if s.goplsPath != "" {
		return s.goplsPath
	}
	if p, err := exec.LookPath("gopls"); err == nil {
		return p
	}
	if out, err := exec.Command("go", "env", "GOPATH").Output(); err == nil {
		for _, gp := range filepath.SplitList(strings.TrimSpace(string(out))) {
			p := filepath.Join(gp, "bin", "gopls")
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return "gopls"
}

func (s *Server) startGopls() error {
	cmd := exec.Command(s.findGopls())
	if s.rootPath != "" {
		cmd.Dir = s.rootPath
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = s.logger.Writer()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("qgo lsp: cannot start gopls (%v); install it with `go install golang.org/x/tools/gopls@latest` or set qgo.goplsPath", err)
	}
	s.cmd = cmd
	s.gopls = newConn(stdout, stdin)
	go func() {
		for {
			m, err := s.gopls.read()
			if err != nil {
				s.goplsDied(err)
				return
			}
			s.fromGopls(m)
		}
	}()
	return nil
}

// goplsDied: gopls завершился. Если это не штатный выход, отвечаем ошибкой
// на ожидающие запросы (иначе редактор ждал бы их вечно) и сообщаем пользователю.
func (s *Server) goplsDied(err error) {
	if s.exiting.Load() {
		return
	}
	s.logger.Printf("gopls exited: %v", err)
	s.mu.Lock()
	ids := make([]string, 0, len(s.pendC))
	for id := range s.pendC {
		ids = append(ids, id)
	}
	s.pendC = map[string]pending{}
	s.warnOnce("gopls", "QuillGo: gopls exited unexpectedly; restart the language server.")
	s.mu.Unlock()
	for _, id := range ids {
		raw := json.RawMessage(id)
		s.client.replyError(&raw, codeInternalError, "gopls exited")
	}
}

func (s *Server) toGopls(m *message) {
	if s.gopls == nil {
		if m.isRequest() {
			s.client.replyError(m.ID, codeServerNotInitialized, "server not initialized")
		}
		return
	}
	s.logger.Printf("-> gopls %s %s", m.Method, idKey(m.ID))
	s.gopls.write(m)
}

func (s *Server) initialize(m *message) {
	var p map[string]any
	json.Unmarshal(m.Params, &p)
	if p == nil {
		p = map[string]any{}
	}
	if u, ok := p["rootUri"].(string); ok && u != "" {
		s.rootPath = uriToPath(u)
	} else if rp, ok := p["rootPath"].(string); ok {
		s.rootPath = rp
	}
	opts, _ := p["initializationOptions"].(map[string]any)
	if opts == nil {
		opts = map[string]any{}
	}
	if g, ok := opts["qgo"].(map[string]any); ok {
		if gp, ok := g["goplsPath"].(string); ok && gp != "" {
			s.goplsPath = gp
		}
		delete(opts, "qgo")
	}
	if gp, ok := opts["qgo.goplsPath"].(string); ok && gp != "" {
		s.goplsPath = gp
		delete(opts, "qgo.goplsPath")
	}
	opts["buildFlags"] = mergeTags(opts["buildFlags"])
	p["initializationOptions"] = opts
	m.Params, _ = json.Marshal(p)
	if err := s.startGopls(); err != nil {
		s.client.replyError(m.ID, codeInternalError, err.Error())
		return
	}
	s.mu.Lock()
	s.pendC[idKey(m.ID)] = pending{method: "initialize"}
	s.mu.Unlock()
	s.toGopls(m)
}

// mergeTags добавляет тег qgo в buildFlags gopls.
func mergeTags(v any) []any {
	var flags []any
	if arr, ok := v.([]any); ok {
		flags = arr
	}
	for i, f := range flags {
		fs, _ := f.(string)
		if t, ok := strings.CutPrefix(fs, "-tags="); ok {
			for _, x := range strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == ' ' }) {
				if x == "qgo" {
					return flags
				}
			}
			if t == "" {
				flags[i] = "-tags=qgo"
			} else {
				flags[i] = "-tags=qgo," + t
			}
			return flags
		}
	}
	return append(flags, "-tags=qgo")
}

// warnOnce показывает предупреждение пользователю один раз за сессию. Под s.mu.
func (s *Server) warnOnce(key, msg string) {
	if s.warned[key] {
		return
	}
	s.warned[key] = true
	s.client.notify("window/showMessage", map[string]any{"type": 2, "message": msg})
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
