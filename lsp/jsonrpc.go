// Package lsp реализует `qgo lsp`: языковой сервер QuillGo поверх gopls.
//
// Сервер стоит между редактором и gopls. Для .qgo файлов и .go файлов с
// //go:build qgo он держит сгенерированный Go (с директивами позиций) и
// показывает его gopls как открытые документы, а позиции в запросах и ответах
// переводит между исходником и сгенерированным кодом. Остальные документы
// проходят насквозь.
//
// Готовые реализации JSON-RPC/LSP (go.lsp.dev/jsonrpc2, protocol) здесь не
// используются намеренно: прокси пересылает неизвестные сообщения дословно и
// работает с ответами gopls как с произвольным JSON, а типизированные
// обработчики этому мешают.
package lsp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"time"
)

// message — сообщение JSON-RPC 2.0 (запрос, уведомление или ответ).
type message struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  json.RawMessage  `json:"result,omitempty"`
	Error   *rpcError        `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Коды ошибок JSON-RPC/LSP.
const (
	codeInternalError        = -32603
	codeServerNotInitialized = -32002
	codeRequestFailed        = -32803
)

func (m *message) isRequest() bool  { return m.Method != "" && m.ID != nil }
func (m *message) isResponse() bool { return m.Method == "" && m.ID != nil }

func idKey(id *json.RawMessage) string {
	if id == nil {
		return ""
	}
	return string(*id)
}

// maxMessage — предел размера сообщения (защита от испорченного заголовка).
const maxMessage = 256 << 20

var errClosed = errors.New("lsp: connection closed")

// conn читает и пишет сообщения с заголовком Content-Length.
//
// Запись асинхронная: сообщения ставятся в неограниченную очередь, которую
// разбирает отдельная горутина. Поэтому write никогда не блокируется на
// пайпе собеседника — иначе запись в gopls под мьютексом сервера могла бы
// зависнуть навсегда, пока gopls сам ждёт, когда мы прочитаем его вывод.
type conn struct {
	r *bufio.Reader
	w io.Writer

	mu     sync.Mutex
	cond   *sync.Cond
	queue  [][]byte
	busy   bool // writer пишет пачку
	closed bool
}

func newConn(r io.Reader, w io.Writer) *conn {
	c := &conn{r: bufio.NewReaderSize(r, 1<<16), w: w}
	c.cond = sync.NewCond(&c.mu)
	go c.writer()
	return c
}

func (c *conn) read() (*message, error) {
	hdr, err := textproto.NewReader(c.r).ReadMIMEHeader()
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(hdr.Get("Content-Length")))
	if err != nil || n < 0 || n > maxMessage {
		return nil, fmt.Errorf("lsp: bad Content-Length %q", hdr.Get("Content-Length"))
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(c.r, body); err != nil {
		return nil, err
	}
	var m message
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("lsp: bad message: %v", err)
	}
	return &m, nil
}

// write ставит сообщение в очередь на отправку.
func (c *conn) write(m *message) error {
	m.JSONRPC = "2.0"
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	frame := make([]byte, 0, len(body)+32)
	frame = fmt.Appendf(frame, "Content-Length: %d\r\n\r\n", len(body))
	frame = append(frame, body...)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errClosed
	}
	c.queue = append(c.queue, frame)
	c.cond.Broadcast()
	return nil
}

func (c *conn) writer() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		for len(c.queue) == 0 && !c.closed {
			c.cond.Wait()
		}
		if len(c.queue) == 0 {
			return // закрыто и всё отправлено
		}
		batch := c.queue
		c.queue = nil
		c.busy = true
		c.mu.Unlock()
		failed := false
		for _, b := range batch {
			if _, err := c.w.Write(b); err != nil {
				failed = true // собеседник ушёл: остальное отбрасываем
				break
			}
		}
		c.mu.Lock()
		c.busy = false
		if failed {
			c.closed, c.queue = true, nil
		}
		c.cond.Broadcast()
	}
}

// flush ждёт отправки очереди (не дольше timeout).
func (c *conn) flush(timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		c.mu.Lock()
		for len(c.queue) > 0 || c.busy {
			c.cond.Wait()
		}
		c.mu.Unlock()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

// close отправляет оставшееся и останавливает writer.
func (c *conn) close() {
	c.mu.Lock()
	c.closed = true
	c.cond.Broadcast()
	c.mu.Unlock()
}

func (c *conn) notify(method string, params any) error {
	p, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return c.write(&message{Method: method, Params: p})
}

func (c *conn) reply(id *json.RawMessage, result any) error {
	r, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return c.write(&message{ID: id, Result: r})
}

func (c *conn) replyError(id *json.RawMessage, code int, msg string) error {
	return c.write(&message{ID: id, Error: &rpcError{Code: code, Message: msg}})
}
