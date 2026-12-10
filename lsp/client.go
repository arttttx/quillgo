package lsp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/arttttx/quillgo/transpile"
)

// mappedMethods — запросы, позиции которых переводятся в сгенерированный код.
// Остальные запросы для документов QuillGo получают пустой ответ.
var mappedMethods = map[string]bool{
	"textDocument/hover": true, "textDocument/completion": true, "textDocument/signatureHelp": true,
	"textDocument/definition": true, "textDocument/typeDefinition": true, "textDocument/implementation": true,
	"textDocument/references": true, "textDocument/documentHighlight": true, "textDocument/documentSymbol": true,
	"textDocument/prepareRename": true, "textDocument/rename": true, "textDocument/inlayHint": true,
	"textDocument/declaration": true,
}

// docParams — общая часть параметров textDocument/*.
type docParams struct {
	TextDocument struct {
		URI        string `json:"uri"`
		LanguageID string `json:"languageId"`
		Text       string `json:"text"`
	} `json:"textDocument"`
}

func (s *Server) fromClient(m *message) {
	s.logger.Printf("<- client %s %s", m.Method, idKey(m.ID))
	if m.isResponse() {
		s.onClientResponse(m)
		return
	}
	var p docParams
	if strings.HasPrefix(m.Method, "textDocument/") {
		json.Unmarshal(m.Params, &p)
	}
	switch m.Method {
	case "initialize":
		s.initialize(m)
		return
	case "initialized":
		s.toGopls(m)
		go s.scanWorkspace()
		return
	case "textDocument/didOpen":
		if s.didOpen(p) {
			return
		}
	case "textDocument/didChange":
		if s.didChange(m) {
			return
		}
	case "textDocument/didClose":
		if s.didClose(p.TextDocument.URI) {
			return
		}
	case "textDocument/didSave":
		s.mu.Lock()
		known := s.docs[uriToPath(p.TextDocument.URI)] != nil
		s.mu.Unlock()
		if known {
			return
		}
	case "workspace/didChangeWatchedFiles":
		s.didChangeWatchedFiles(m) // и дальше в gopls
	case "textDocument/formatting":
		if s.format(m, p.TextDocument.URI) {
			return
		}
	case "completionItem/resolve":
		if m.isRequest() {
			s.mu.Lock()
			s.pendC[idKey(m.ID)] = pending{m.Method, s.lastCmp}
			s.mu.Unlock()
			s.toGopls(m)
			return
		}
	}
	if m.isRequest() && strings.HasPrefix(m.Method, "textDocument/") && s.docRequest(m, p.TextDocument.URI) {
		return
	}
	if m.isRequest() {
		s.mu.Lock()
		s.pendC[idKey(m.ID)] = pending{method: m.Method}
		s.mu.Unlock()
	}
	s.toGopls(m)
}

// onClientResponse — ответ редактора на запрос gopls.
func (s *Server) onClientResponse(m *message) {
	s.mu.Lock()
	req := s.pendG[idKey(m.ID)]
	delete(s.pendG, idKey(m.ID))
	s.mu.Unlock()
	if req.method == "workspace/configuration" && m.Result != nil {
		m.Result = injectConfigFlags(req.params, m.Result)
	}
	s.toGopls(m)
}

// didOpen: документ QuillGo не пересылается в gopls — тот получает сгенерированный код.
func (s *Server) didOpen(p docParams) bool {
	path := uriToPath(p.TextDocument.URI)
	if !isQgoFile(path, []byte(p.TextDocument.Text)) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.ensureDoc(path)
	d.uri = p.TextDocument.URI // публикуем под тем же URI, что прислал редактор
	d.open, d.text = true, []byte(p.TextDocument.Text)
	s.regenDir(filepath.Dir(path), map[string]bool{})
	s.publish(d)
	return true
}

func (s *Server) didChange(m *message) bool {
	var p struct {
		TextDocument   struct{ URI string } `json:"textDocument"`
		ContentChanges []struct {
			Range *Range `json:"range"`
			Text  string `json:"text"`
		} `json:"contentChanges"`
	}
	json.Unmarshal(m.Params, &p)
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.docs[uriToPath(p.TextDocument.URI)]
	if d == nil || !d.open {
		return false
	}
	for _, c := range p.ContentChanges {
		d.text = applyChange(d.text, c.Range, c.Text)
	}
	s.schedule(filepath.Dir(d.path))
	return true
}

// didClose: документ остаётся в gopls (его объявления нужны остальному пакету),
// но теперь берётся с диска.
func (s *Server) didClose(uri string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.docs[uriToPath(uri)]
	if d == nil {
		return false
	}
	d.open = false
	if b, err := os.ReadFile(d.path); err == nil {
		d.text = b
	}
	s.client.notify("textDocument/publishDiagnostics", map[string]any{"uri": d.uri, "diagnostics": []any{}})
	s.schedule(filepath.Dir(d.path))
	return true
}

func (s *Server) didChangeWatchedFiles(m *message) {
	var p struct {
		Changes []struct{ URI string } `json:"changes"`
	}
	json.Unmarshal(m.Params, &p)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range p.Changes {
		path := uriToPath(c.URI)
		if d := s.docs[path]; d != nil && !d.open {
			if b, err := os.ReadFile(path); err == nil {
				d.text = b
			}
			s.schedule(filepath.Dir(path))
		} else if strings.HasSuffix(path, ".qgo") || (strings.HasSuffix(path, ".go") && s.dirs[filepath.Dir(path)] != nil) {
			// новый/удалённый .qgo, либо изменился обычный .go в qgo-пакете
			// (от него зависит проверка типов)
			s.schedule(filepath.Dir(path))
		}
	}
}

// format: textDocument/formatting для документов QuillGo — qgo fmt.
func (s *Server) format(m *message, uri string) bool {
	s.mu.Lock()
	d := s.docs[uriToPath(uri)]
	var src []byte
	if d != nil {
		src = append([]byte(nil), d.text...)
	}
	s.mu.Unlock()
	if d == nil {
		return false
	}
	out, err := transpile.Format(src)
	if err != nil || bytes.Equal(out, src) {
		s.client.reply(m.ID, []any{})
		return true
	}
	s.client.reply(m.ID, []any{map[string]any{
		"range":   Range{End: newText(src).position(len(src))},
		"newText": string(out),
	}})
	return true
}

// docRequest переводит запрос к документу QuillGo в координаты сгенерированного кода.
func (s *Server) docRequest(m *message, uri string) bool {
	s.mu.Lock()
	d := s.docs[uriToPath(uri)]
	if d == nil {
		s.mu.Unlock()
		return false
	}
	s.flush(filepath.Dir(d.path))
	if !mappedMethods[m.Method] || !d.genOpen || d.m == nil {
		s.mu.Unlock()
		s.client.reply(m.ID, nil)
		return true
	}
	params, err := mapParams(m.Params, d)
	if err != nil {
		s.mu.Unlock()
		s.client.reply(m.ID, nil)
		return true
	}
	m.Params = params
	s.pendC[idKey(m.ID)] = pending{m.Method, d}
	if m.Method == "textDocument/completion" {
		s.lastCmp = d
	}
	s.mu.Unlock()
	s.toGopls(m)
	return true
}

// mapParams переводит позиции запроса из исходника в сгенерированный код.
func mapParams(raw json.RawMessage, d *doc) (json.RawMessage, error) {
	var p map[string]any
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if td, ok := p["textDocument"].(map[string]any); ok {
		td["uri"] = d.genURI
	}
	mapPos := func(v any) any {
		pm, ok := v.(map[string]any)
		if !ok {
			return v
		}
		g, _ := d.m.srcPosToGen(Position{Line: toInt(pm["line"]), Character: toInt(pm["character"])})
		return g
	}
	if v, ok := p["position"]; ok {
		p["position"] = mapPos(v)
	}
	if r, ok := p["range"].(map[string]any); ok {
		p["range"] = map[string]any{"start": mapPos(r["start"]), "end": mapPos(r["end"])}
	}
	return json.Marshal(p)
}

func toInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	}
	return 0
}
