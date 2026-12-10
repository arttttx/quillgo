package lsp

import (
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestConnWriteDoesNotBlock: запись не должна блокироваться, пока собеседник
// не читает. Раньше запись в gopls шла синхронно под мьютексом сервера: если
// gopls в этот момент сам писал в заполненный пайп (а наш читатель ждал
// мьютекс), оба процесса зависали навсегда.
func TestConnWriteDoesNotBlock(t *testing.T) {
	_, w := io.Pipe() // никто не читает
	c := newConn(strings.NewReader(""), w)
	done := make(chan struct{})
	go func() {
		big := strings.Repeat("x", 1<<20)
		for i := 0; i < 4; i++ {
			c.notify("textDocument/didChange", map[string]any{"text": big})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("conn.write blocked on a peer that does not read")
	}
}

// TestConnOrderAndFlush: сообщения уходят по порядку, flush дожидается отправки.
func TestConnOrderAndFlush(t *testing.T) {
	r, w := io.Pipe()
	c := newConn(strings.NewReader(""), w)
	reader := newConn(r, io.Discard)
	for i := 0; i < 50; i++ {
		c.reply(rawID(i), i)
	}
	for i := 0; i < 50; i++ {
		m, err := reader.read()
		if err != nil {
			t.Fatal(err)
		}
		if idKey(m.ID) != string(*rawID(i)) {
			t.Fatalf("message %d out of order: %s", i, idKey(m.ID))
		}
	}
	c.flush(time.Second)
}

func rawID(i int) *json.RawMessage {
	b, _ := json.Marshal(i)
	r := json.RawMessage(b)
	return &r
}

// testServer — сервер без gopls; сообщения редактору читаются из out.
func testServer(t *testing.T) (*Server, *conn) {
	t.Helper()
	r, w := io.Pipe()
	s := &Server{
		client: newConn(strings.NewReader(""), w),
		docs:   map[string]*doc{}, byGen: map[string]*doc{}, dirs: map[string]*dirState{},
		pendC: map[string]pending{}, pendG: map[string]goplsRequest{}, warned: map[string]bool{},
		overlay: map[string]string{}, mods: map[string][2]string{}, tmp: t.TempDir(),
		logger: log.New(io.Discard, "", 0),
	}
	return s, newConn(r, io.Discard)
}

// readUntil читает сообщения редактору, пока ok не вернёт true.
func readUntil(t *testing.T, c *conn, ok func(*message) bool) *message {
	t.Helper()
	ch := make(chan *message, 1)
	go func() {
		for {
			m, err := c.read()
			if err != nil {
				close(ch)
				return
			}
			if ok(m) {
				ch <- m
				return
			}
		}
	}()
	select {
	case m := <-ch:
		return m
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for a message to the editor")
	}
	return nil
}

// TestGoplsDiedRepliesPending: если gopls упал, ожидающие запросы получают
// ошибку, а не висят вечно.
func TestGoplsDiedRepliesPending(t *testing.T) {
	s, out := testServer(t)
	s.pendC[`7`] = pending{method: "textDocument/hover"}
	go s.goplsDied(io.EOF)
	m := readUntil(t, out, func(m *message) bool { return m.isResponse() })
	if idKey(m.ID) != "7" || m.Error == nil {
		t.Fatalf("want error reply to request 7, got %+v", m)
	}
	if len(s.pendC) != 0 {
		t.Fatal("pending requests must be cleared")
	}
}

// TestStaleGoplsDiagnosticsIgnored: диагностики gopls для прежней версии
// сгенерированного кода отбрасываются (их позиции относятся к старому тексту).
func TestStaleGoplsDiagnosticsIgnored(t *testing.T) {
	s, out := testServer(t)
	src := []byte("package p\n\nfunc f() {}\n")
	path := filepath.Join(t.TempDir(), "a.qgo")
	d := s.ensureDoc(path)
	d.open, d.text = true, src
	d.m = newMapper(path, src, src)
	d.genVersion = 3
	params := func(v int) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"uri": d.genURI, "version": v, "diagnostics": []any{
			map[string]any{"range": Range{Start: Position{2, 5}, End: Position{2, 6}}, "message": "stale"}}})
		return b
	}
	s.onGoplsDiagnostics(&message{Method: "textDocument/publishDiagnostics", Params: params(2)})
	if d.goplsDiags != nil {
		t.Fatal("diagnostics of version 2 must be ignored when the document is at version 3")
	}
	go s.onGoplsDiagnostics(&message{Method: "textDocument/publishDiagnostics", Params: params(3)})
	m := readUntil(t, out, func(m *message) bool { return m.Method == "textDocument/publishDiagnostics" })
	if !strings.Contains(string(m.Params), "stale") {
		t.Fatalf("current-version diagnostics must be published: %s", m.Params)
	}
}

// TestUpdateGenClearsGoplsDiags: после изменения сгенерированного кода старые
// диагностики gopls не показываются (до новой публикации).
func TestUpdateGenClearsGoplsDiags(t *testing.T) {
	s, _ := testServer(t)
	path := filepath.Join(t.TempDir(), "a.qgo")
	d := s.ensureDoc(path)
	d.goplsDiags = []map[string]any{{"message": "old"}}
	s.updateGen(d, []byte("package p\n"), []byte("package p\n\nvar x int\n"))
	if d.goplsDiags != nil {
		t.Fatal("gopls diagnostics of the previous code must be dropped")
	}
}

// TestInjectConfigFlagsOnlyGopls: -tags=qgo добавляется только в секции gopls.
func TestInjectConfigFlagsOnlyGopls(t *testing.T) {
	params := json.RawMessage(`{"items":[{"section":"gopls"},{"section":"editor"},{"section":"gopls"}]}`)
	got := string(injectConfigFlags(params, json.RawMessage(`[{"buildFlags":["-tags=x"]},{"tabSize":4},null]`)))
	want := `[{"buildFlags":["-tags=qgo,x"]},{"tabSize":4},{"buildFlags":["-tags=qgo"]}]`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

// TestFormattingRangeCoversDocument: правка форматирования заменяет весь документ.
func TestFormattingRangeCoversDocument(t *testing.T) {
	s, out := testServer(t)
	path := filepath.Join(t.TempDir(), "a.qgo")
	d := s.ensureDoc(path)
	d.open, d.text = true, []byte("package p\nfunc   f()? int { return 1 }")
	id := rawID(1)
	go s.format(&message{ID: id, Method: "textDocument/formatting"}, d.uri)
	m := readUntil(t, out, func(m *message) bool { return m.isResponse() })
	var edits []struct {
		Range   Range  `json:"range"`
		NewText string `json:"newText"`
	}
	json.Unmarshal(m.Result, &edits)
	if len(edits) != 1 || edits[0].Range.End != (Position{1, 28}) || !strings.Contains(edits[0].NewText, "func f()? int") {
		t.Fatalf("got %+v", edits)
	}
}

// TestDeletedQgoFileDropped: документ, файл которого удалён или переименован,
// убирается из gopls и overlay. Раньше сгенерированный b.qgo.go оставался
// открытым навсегда: после переименования b.qgo -> c.qgo — «F redeclared».
func TestDeletedQgoFileDropped(t *testing.T) {
	s, _ := testServer(t)
	dir := t.TempDir()
	b := filepath.Join(dir, "b.qgo")
	os.WriteFile(b, []byte("package p\n"), 0o644)
	d := s.ensureDoc(b)
	s.updateGen(d, []byte("package p\n"), []byte("package p\n"))
	genPath := uriToPath(d.genURI)
	if s.overlay[genPath] == "" || s.byGen[genPath] == nil {
		t.Fatal("setup: document must be in overlay and byGen")
	}
	os.Remove(b)
	s.regenDir(dir, map[string]bool{})
	if s.docs[b] != nil || s.byGen[genPath] != nil || s.overlay[genPath] != "" {
		t.Fatal("deleted document must be dropped from docs, byGen and overlay")
	}
}

// TestClientURIPreserved (gopls): диагностики публикуются под тем же URI,
// что прислал редактор (VS Code кодирует @ как %40, Go — нет).
func TestClientURIPreserved(t *testing.T) {
	if testing.Short() {
		t.Skip("needs gopls")
	}
	root := filepath.Join(t.TempDir(), "my@proj")
	os.MkdirAll(root, 0o755)
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module uri\n\ngo 1.22\n"), 0o644)
	src := "package main\n\nfunc main()? {\n\tundefinedThing()?\n}\n"
	os.WriteFile(filepath.Join(root, "main.qgo"), []byte(src), 0o644)
	cl := startClient(t, root)
	if _, err := cl.request("initialize", map[string]any{"rootUri": pathToURI(root), "capabilities": map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	cl.c.notify("initialized", map[string]any{})
	uri := strings.Replace(pathToURI(filepath.Join(root, "main.qgo")), "my@proj", "my%40proj", 1)
	cl.c.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{
		"uri": uri, "languageId": "qgo", "version": 1, "text": src}})
	ds := cl.waitDiags(uri, func(ds []map[string]any) bool { return len(ds) > 0 })
	if m, _ := ds[0]["message"].(string); !strings.Contains(m, "undefinedThing") {
		t.Fatalf("got %v", ds)
	}
}
