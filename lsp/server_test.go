package lsp

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arttttx/quillgo/transpile"
)

func findGoplsForTest(t *testing.T) string {
	if p, err := exec.LookPath("gopls"); err == nil {
		return p
	}
	out, err := exec.Command("go", "env", "GOPATH").Output()
	if err == nil {
		p := filepath.Join(strings.TrimSpace(string(out)), "bin", "gopls")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	t.Skip("gopls not installed")
	return ""
}

// client — фейковый LSP-клиент поверх процесса `qgo lsp`.
type client struct {
	t      *testing.T
	c      *conn
	cmd    *exec.Cmd
	mu     sync.Mutex
	nextID int
	waits  map[string]chan *message
	diags  map[string][]map[string]any
	diagCh chan struct{}
}

func startClient(t *testing.T, root string) *client {
	t.Helper()
	gopls := findGoplsForTest(t)
	bin := filepath.Join(t.TempDir(), "qgo")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	_, self, _, _ := runtime.Caller(0)
	repo := filepath.Dir(filepath.Dir(self))
	args := []string{"build", "-o", bin}
	if os.Getenv("QGO_TEST_RACE") != "" {
		args = append(args, "-race")
	}
	build := exec.Command("go", append(args, "./cmd/qgo")...)
	build.Dir = repo
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build qgo: %v\n%s", err, out)
	}
	cmd := exec.Command(bin, "lsp", "-gopls", gopls)
	cmd.Dir = root
	if p := os.Getenv("QGO_TEST_SERVER_PATH"); p != "" {
		// окружение как у редактора, запущенного не из терминала (без go в PATH)
		cmd.Env = append(os.Environ(), "PATH="+p)
	}
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	cl := &client{t: t, c: newConn(out, in), cmd: cmd, waits: map[string]chan *message{},
		diags: map[string][]map[string]any{}, diagCh: make(chan struct{}, 100)}
	go cl.loop()
	t.Cleanup(func() {
		cl.request("shutdown", nil)
		cl.c.notify("exit", nil)
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
		}
	})
	return cl
}

func (cl *client) loop() {
	for {
		m, err := cl.c.read()
		if err != nil {
			return
		}
		switch {
		case m.isResponse():
			cl.mu.Lock()
			ch := cl.waits[idKey(m.ID)]
			cl.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		case m.isRequest():
			var result any
			if m.Method == "workspace/configuration" {
				var p struct{ Items []any }
				json.Unmarshal(m.Params, &p)
				arr := make([]any, len(p.Items))
				for i := range arr {
					arr[i] = map[string]any{}
				}
				result = arr
			}
			cl.c.reply(m.ID, result)
		case m.Method == "textDocument/publishDiagnostics":
			var p struct {
				URI         string           `json:"uri"`
				Diagnostics []map[string]any `json:"diagnostics"`
			}
			json.Unmarshal(m.Params, &p)
			cl.mu.Lock()
			cl.diags[p.URI] = p.Diagnostics
			cl.mu.Unlock()
			select {
			case cl.diagCh <- struct{}{}:
			default:
			}
		}
	}
}

func (cl *client) request(method string, params any) (json.RawMessage, *rpcError) {
	cl.mu.Lock()
	cl.nextID++
	id := json.RawMessage(fmt.Sprint(cl.nextID))
	ch := make(chan *message, 1)
	cl.waits[string(id)] = ch
	cl.mu.Unlock()
	p, _ := json.Marshal(params)
	cl.c.write(&message{ID: &id, Method: method, Params: p})
	select {
	case m := <-ch:
		return m.Result, m.Error
	case <-time.After(90 * time.Second):
		cl.t.Fatalf("timeout waiting for %s", method)
	}
	return nil, nil
}

// waitDiags ждёт, пока диагностики документа не удовлетворят условию.
func (cl *client) waitDiags(uri string, ok func([]map[string]any) bool) []map[string]any {
	deadline := time.After(90 * time.Second)
	for {
		cl.mu.Lock()
		d, have := cl.diags[uri]
		cl.mu.Unlock()
		if have && ok(d) {
			return d
		}
		select {
		case <-cl.diagCh:
		case <-time.After(500 * time.Millisecond):
		case <-deadline:
			cl.t.Fatalf("timeout waiting for diagnostics on %s; last: %v", uri, d)
		}
	}
}

func (cl *client) open(path, lang string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		cl.t.Fatal(err)
	}
	uri := pathToURI(path)
	cl.c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{
		"uri": uri, "languageId": lang, "version": 1, "text": string(b)}})
	return uri
}

func posOf(t *testing.T, src, needle string, extra int) Position {
	t.Helper()
	i := strings.Index(src, needle)
	if i < 0 {
		t.Fatalf("%q not found", needle)
	}
	return newText([]byte(src)).position(i + extra)
}

const (
	libSrc = `package lib

import "strconv"

// Parse разбирает число.
func Parse(s string)? int {
	return strconv.Atoi(s)?
}
`
	mainSrc = `package main

import (
	"fmt"
	"strings"

	"lspt/lib"
)

func run()? {
	x := lib.Parse("1")?; label := strings.Repeat("a", x)
	fmt.Println(label, helper("y")?, twice("2")?, plainFn())
}

func main()? {
	run()?
}
`
	utilSrc = `package main

import "strings"

func helper(s string)? string {
	return strings.ToUpper(s)
}
`
	taggedSrc = `//go:build qgo

package main

import "lspt/lib"

func twice(s string)? int {
	n := lib.Parse(s)?
	return n * 2
}
`
	plainSrc = `package main

func plainFn() int { return 1 }
`
)

func setupModule(t *testing.T) string {
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	files := map[string]string{
		"go.mod":        "module lspt\n\ngo 1.22\n",
		"lib/lib.qgo":   libSrc,
		"app/main.qgo":  mainSrc,
		"app/util.qgo":  utilSrc,
		"app/tagged.go": taggedSrc,
		"app/plain.go":  plainSrc,
		"app/legacy.go": "//go:build !qgo\n\npackage main\n\nfunc twice(s string) (int, error) { return 0, nil }\n",
	}
	for name, src := range files {
		p := filepath.Join(root, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestLSP(t *testing.T) {
	if testing.Short() {
		t.Skip("starts gopls")
	}
	root := setupModule(t)
	cl := startClient(t, root)
	_, rerr := cl.request("initialize", map[string]any{
		"processId": os.Getpid(),
		"rootUri":   pathToURI(root),
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"hover":      map[string]any{"contentFormat": []string{"plaintext"}},
				"completion": map[string]any{"completionItem": map[string]any{"snippetSupport": false}},
			},
			"workspace": map[string]any{"configuration": true},
		},
	})
	if rerr != nil {
		t.Fatalf("initialize: %v", rerr.Message)
	}
	cl.c.notify("initialized", map[string]any{})

	mainPath := filepath.Join(root, "app/main.qgo")
	mainURI := cl.open(mainPath, "qgo")
	// чистый пакет: диагностики пусты
	cl.waitDiags(mainURI, func(d []map[string]any) bool { return len(d) == 0 })

	t.Run("hover after rewrite", func(t *testing.T) {
		// `label` стоит после переписанного `x := lib.Parse("1")?` на той же строке
		pos := posOf(t, mainSrc, "label :=", 0)
		res, err := cl.request("textDocument/hover", map[string]any{
			"textDocument": map[string]any{"uri": mainURI}, "position": pos})
		if err != nil {
			t.Fatal(err.Message)
		}
		if !strings.Contains(string(res), "label string") || strings.Contains(string(res), "__qgo") {
			t.Fatalf("hover: %s", res)
		}
		// hover на результате `?`: тип значения, а не кортеж
		pos = posOf(t, mainSrc, "x := lib", 0)
		res, _ = cl.request("textDocument/hover", map[string]any{
			"textDocument": map[string]any{"uri": mainURI}, "position": pos})
		if !strings.Contains(string(res), "x int") {
			t.Fatalf("hover x: %s", res)
		}
	})

	t.Run("definition into another qgo package", func(t *testing.T) {
		pos := posOf(t, mainSrc, "Parse(\"1\")", 1)
		res, err := cl.request("textDocument/definition", map[string]any{
			"textDocument": map[string]any{"uri": mainURI}, "position": pos})
		if err != nil {
			t.Fatal(err.Message)
		}
		var locs []struct {
			URI   string `json:"uri"`
			Range Range  `json:"range"`
		}
		json.Unmarshal(res, &locs)
		want := posOf(t, libSrc, "Parse(s string)", 0)
		if len(locs) != 1 || locs[0].URI != pathToURI(filepath.Join(root, "lib/lib.qgo")) || locs[0].Range.Start != want {
			t.Fatalf("definition: %s (want lib.qgo %+v)", res, want)
		}
	})

	t.Run("definition into same-package qgo file", func(t *testing.T) {
		pos := posOf(t, mainSrc, "helper(", 1)
		res, _ := cl.request("textDocument/definition", map[string]any{
			"textDocument": map[string]any{"uri": mainURI}, "position": pos})
		want := posOf(t, utilSrc, "helper(s", 0)
		if !strings.Contains(string(res), "app/util.qgo") || !strings.Contains(string(res), fmt.Sprintf(`"line":%d,"character":%d`, want.Line, want.Character)) {
			t.Fatalf("definition helper: %s", res)
		}
	})

	t.Run("completion", func(t *testing.T) {
		// незавершённый код: `strings.` в новой строке
		edited := strings.Replace(mainSrc, "\tfmt.Println(label", "\tstrings.\n\tfmt.Println(label", 1)
		cl.c.notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": mainURI, "version": 2},
			"contentChanges": []any{map[string]any{"text": edited}},
		})
		pos := posOf(t, edited, "strings.\n", len("strings."))
		res, err := cl.request("textDocument/completion", map[string]any{
			"textDocument": map[string]any{"uri": mainURI}, "position": pos})
		if err != nil {
			t.Fatal(err.Message)
		}
		if !strings.Contains(string(res), `"ToUpper"`) {
			t.Fatalf("completion lacks ToUpper: %.400s", res)
		}
		if strings.Contains(string(res), "__qgo") {
			t.Fatalf("completion leaks internals")
		}
	})

	t.Run("diagnostics on unsaved buffer", func(t *testing.T) {
		edited := strings.Replace(mainSrc, "func main()? {", "func main()? {\n\tvar bad int = \"s\"\n\t_ = bad", 1)
		cl.c.notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": mainURI, "version": 3},
			"contentChanges": []any{map[string]any{"text": edited}},
		})
		want := posOf(t, edited, `"s"`, 0)
		d := cl.waitDiags(mainURI, func(d []map[string]any) bool {
			for _, dg := range d {
				r, _ := toRange(dg["range"])
				msg, _ := dg["message"].(string)
				if r.Start == want && strings.Contains(msg, `cannot use "s"`) {
					return true
				}
			}
			return false
		})
		for _, dg := range d {
			if msg, _ := dg["message"].(string); strings.Contains(msg, "__qgo") {
				t.Errorf("message leaks internals: %s", msg)
			}
		}
		// одна ошибка — одна диагностика (qgo и gopls не дублируются)
		n := 0
		for _, dg := range d {
			if msg, _ := dg["message"].(string); strings.Contains(msg, `cannot use "s"`) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("duplicate diagnostics: %v", d)
		}
		// исправляем — диагностики очищаются
		cl.c.notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": mainURI, "version": 4},
			"contentChanges": []any{map[string]any{"text": mainSrc}},
		})
		cl.waitDiags(mainURI, func(d []map[string]any) bool { return len(d) == 0 })
	})

	t.Run("formatting", func(t *testing.T) {
		messy := strings.Replace(mainSrc, "\tx := lib.Parse(\"1\")?;", "\tx:=lib.Parse(  \"1\" )?  ;", 1)
		cl.c.notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": mainURI, "version": 5},
			"contentChanges": []any{map[string]any{"text": messy}},
		})
		res, err := cl.request("textDocument/formatting", map[string]any{
			"textDocument": map[string]any{"uri": mainURI}, "options": map[string]any{"tabSize": 4, "insertSpaces": false}})
		if err != nil {
			t.Fatal(err.Message)
		}
		var edits []struct {
			NewText string `json:"newText"`
		}
		json.Unmarshal(res, &edits)
		want, ferr := transpile.Format([]byte(messy))
		if ferr != nil {
			t.Fatal(ferr)
		}
		if len(edits) != 1 || edits[0].NewText != string(want) {
			t.Fatalf("formatting: %s", res)
		}
		cl.c.notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": mainURI, "version": 6},
			"contentChanges": []any{map[string]any{"text": mainSrc}},
		})
	})

	t.Run("tagged go file", func(t *testing.T) {
		taggedPath := filepath.Join(root, "app/tagged.go")
		uri := cl.open(taggedPath, "go")
		cl.waitDiags(uri, func(d []map[string]any) bool { return len(d) == 0 })
		pos := posOf(t, taggedSrc, "n := lib", 0)
		res, err := cl.request("textDocument/hover", map[string]any{
			"textDocument": map[string]any{"uri": uri}, "position": pos})
		if err != nil || !strings.Contains(string(res), "n int") {
			t.Fatalf("hover in tagged file: %s %v", res, err)
		}
		broken := strings.Replace(taggedSrc, "return n * 2", "return n * undefinedThing", 1)
		cl.c.notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": 2},
			"contentChanges": []any{map[string]any{"text": broken}},
		})
		want := posOf(t, broken, "undefinedThing", 0)
		cl.waitDiags(uri, func(d []map[string]any) bool {
			for _, dg := range d {
				if r, _ := toRange(dg["range"]); r.Start == want {
					return true
				}
			}
			return false
		})
	})

	t.Run("references and rename", func(t *testing.T) {
		pos := posOf(t, mainSrc, "Parse(\"1\")", 1)
		res, err := cl.request("textDocument/references", map[string]any{
			"textDocument": map[string]any{"uri": mainURI}, "position": pos,
			"context": map[string]any{"includeDeclaration": true}})
		if err != nil {
			t.Fatal(err.Message)
		}
		for _, f := range []string{"lib/lib.qgo", "app/main.qgo", "app/tagged.go"} {
			if !strings.Contains(string(res), f) {
				t.Errorf("references miss %s: %s", f, res)
			}
		}
		if strings.Contains(string(res), ".qgo.go") {
			t.Errorf("references leak generated URIs: %s", res)
		}
		pos = posOf(t, mainSrc, "label :=", 0)
		res, err = cl.request("textDocument/rename", map[string]any{
			"textDocument": map[string]any{"uri": mainURI}, "position": pos, "newName": "text"})
		if err != nil {
			t.Fatal(err.Message)
		}
		var we struct {
			Changes         map[string][]struct{ Range Range } `json:"changes"`
			DocumentChanges []struct {
				TextDocument struct{ URI string }    `json:"textDocument"`
				Edits        []struct{ Range Range } `json:"edits"`
			} `json:"documentChanges"`
		}
		json.Unmarshal(res, &we)
		n := 0
		for uri, edits := range we.Changes {
			if uri != mainURI {
				t.Errorf("rename edits %s", uri)
			}
			n += len(edits)
		}
		for _, dc := range we.DocumentChanges {
			if dc.TextDocument.URI != mainURI {
				t.Errorf("rename edits %s", dc.TextDocument.URI)
			}
			for _, e := range dc.Edits {
				if got := mainSrc[newText([]byte(mainSrc)).offset(e.Range.Start):newText([]byte(mainSrc)).offset(e.Range.End)]; got != "label" {
					t.Errorf("rename edit covers %q", got)
				}
			}
			n += len(dc.Edits)
		}
		if n != 2 {
			t.Errorf("rename: want 2 edits, got %d: %s", n, res)
		}
	})

	t.Run("plain go passthrough", func(t *testing.T) {
		uri := cl.open(filepath.Join(root, "app/plain.go"), "go")
		pos := posOf(t, plainSrc, "plainFn", 0)
		res, err := cl.request("textDocument/hover", map[string]any{
			"textDocument": map[string]any{"uri": uri}, "position": pos})
		if err != nil || !strings.Contains(string(res), "func plainFn() int") {
			t.Fatalf("plain hover: %s %v", res, err)
		}
	})
}
