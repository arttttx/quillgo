package lsp

import (
	"encoding/json"
	"strings"

	"github.com/arttttx/quillgo/transpile"
)

func (s *Server) fromGopls(m *message) {
	s.logger.Printf("<- gopls %s %s", m.Method, idKey(m.ID))
	switch {
	case m.isResponse():
		s.onGoplsResponse(m)
	case m.isRequest():
		if m.Method == "client/registerCapability" {
			m.Params = stripCommandRegistrations(m.Params)
		}
		s.mu.Lock()
		s.pendG[idKey(m.ID)] = goplsRequest{method: m.Method, params: m.Params}
		s.mu.Unlock()
		s.client.write(m)
	case m.Method == "textDocument/publishDiagnostics":
		s.onGoplsDiagnostics(m)
	default:
		s.client.write(m)
	}
}

// onGoplsResponse переводит ответ gopls в координаты исходников QuillGo.
func (s *Server) onGoplsResponse(m *message) {
	s.mu.Lock()
	pd, ok := s.pendC[idKey(m.ID)]
	delete(s.pendC, idKey(m.ID))
	switch {
	case !ok || m.Result == nil:
	case pd.method == "initialize":
		m.Result = stripCommands(m.Result)
	case len(s.byGen) > 0:
		if res, err := s.mapResult(m.Result, pd); err != nil {
			m.Result, m.Error = nil, &rpcError{Code: codeRequestFailed, Message: err.Error()}
		} else {
			m.Result = res
		}
	}
	s.mu.Unlock()
	s.client.write(m)
}

// onGoplsDiagnostics: диагностики сгенерированного кода — в координаты исходника.
func (s *Server) onGoplsDiagnostics(m *message) {
	var p struct {
		URI         string           `json:"uri"`
		Version     *int             `json:"version"`
		Diagnostics []map[string]any `json:"diagnostics"`
	}
	json.Unmarshal(m.Params, &p)
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.byGen[uriToPath(p.URI)]
	if d == nil {
		s.client.write(m)
		return
	}
	if p.Version != nil && *p.Version != d.genVersion {
		return // диагностики старой версии сгенерированного кода: позиции уже не те
	}
	var mapped []map[string]any
	if d.m != nil {
		for _, dg := range p.Diagnostics {
			if r, ok := toRange(dg["range"]); ok {
				dg["range"], _ = d.m.genRangeToSrc(r)
			}
			if msg, ok := dg["message"].(string); ok {
				dg["message"] = transpile.Sanitize(msg)
			}
			delete(dg, "relatedInformation")
			delete(dg, "data") // quick-fix'ы gopls относятся к сгенерированному коду
			mapped = append(mapped, dg)
		}
	}
	d.goplsDiags = mapped
	s.publish(d)
}

// stripCommands убирает executeCommandProvider из возможностей gopls.
// Клиент LSP регистрирует эти команды в редакторе глобально (gopls.add_dependency
// и т.д.), и официальное расширение Go, у которого свой gopls, падает с
// "command already exists". Для .qgo команды gopls не нужны.
func stripCommands(raw json.RawMessage) json.RawMessage {
	var v map[string]any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	if caps, ok := v["capabilities"].(map[string]any); ok {
		delete(caps, "executeCommandProvider")
	}
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}

// stripCommandRegistrations убирает динамическую регистрацию workspace/executeCommand.
func stripCommandRegistrations(raw json.RawMessage) json.RawMessage {
	var p struct {
		Registrations []map[string]any `json:"registrations"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return raw
	}
	kept := []map[string]any{}
	for _, r := range p.Registrations {
		if r["method"] != "workspace/executeCommand" {
			kept = append(kept, r)
		}
	}
	out, err := json.Marshal(map[string]any{"registrations": kept})
	if err != nil {
		return raw
	}
	return out
}

// injectConfigFlags добавляет -tags=qgo в настройки gopls из ответа редактора
// на workspace/configuration. Секции, не относящиеся к gopls, не трогаются.
func injectConfigFlags(params, raw json.RawMessage) json.RawMessage {
	var req struct {
		Items []struct {
			Section string `json:"section"`
		} `json:"items"`
	}
	json.Unmarshal(params, &req)
	var items []any
	if json.Unmarshal(raw, &items) != nil {
		return raw
	}
	for i, it := range items {
		if i < len(req.Items) {
			if sec := req.Items[i].Section; sec != "gopls" && !strings.HasPrefix(sec, "gopls.") && !strings.HasPrefix(sec, "gopls-") {
				continue
			}
		}
		obj, ok := it.(map[string]any)
		if !ok {
			if it != nil {
				continue
			}
			obj = map[string]any{}
		}
		obj["buildFlags"] = mergeTags(obj["buildFlags"])
		items[i] = obj
	}
	out, err := json.Marshal(items)
	if err != nil {
		return raw
	}
	return out
}
