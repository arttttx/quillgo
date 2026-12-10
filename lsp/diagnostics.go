package lsp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/scanner"

	"github.com/arttttx/quillgo/transpile"
)

// publish отправляет редактору диагностики документа: собственные (qgo) и
// gopls (в координатах исходника). Ошибка gopls на строке, где уже есть ошибка
// qgo, обычно её следствие и не показывается. Под s.mu.
func (s *Server) publish(d *doc) {
	if !d.open {
		return
	}
	src := newText(d.text)
	out := []map[string]any{}
	lines := map[int]bool{}
	seen := map[string]bool{}
	for _, dg := range d.qgoDiags {
		r := diagRange(src, d.text, dg)
		key := fmt.Sprintf("%d:%d:%s", r.Start.Line, r.Start.Character, dg.Msg)
		if seen[key] {
			continue
		}
		seen[key] = true
		lines[r.Start.Line] = true
		out = append(out, map[string]any{"range": r, "severity": 1, "source": "qgo", "message": dg.Msg})
	}
	if !d.stale {
		for _, dg := range d.goplsDiags {
			r, _ := toRange(dg["range"])
			msg, _ := dg["message"].(string)
			key := fmt.Sprintf("%d:%d:%s", r.Start.Line, r.Start.Character, msg)
			if lines[r.Start.Line] || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, dg)
		}
	}
	s.client.notify("textDocument/publishDiagnostics", map[string]any{"uri": d.uri, "diagnostics": out})
}

// diagRange — диапазон диагностики qgo: от её колонки до конца токена.
func diagRange(src *text, b []byte, dg transpile.Diagnostic) Range {
	col := dg.Pos.Column
	if col < 1 { // колонка неизвестна: первый непробельный символ строки
		col = 1
		if dg.Pos.Line >= 1 && dg.Pos.Line <= len(src.ls) {
			for i := src.ls[dg.Pos.Line-1]; i < len(b) && (b[i] == ' ' || b[i] == '\t'); i++ {
				col++
			}
		}
	}
	off := src.lineCol(dg.Pos.Line, col)
	if bytes.HasPrefix(b, bom) && dg.Pos.Line == 1 {
		off += len(bom)
	}
	return Range{Start: src.position(off), End: src.position(tokenEnd(b, off))}
}

// tokenEnd — конец идентификатора/токена, начинающегося в off.
func tokenEnd(b []byte, off int) int {
	if off >= len(b) {
		return off
	}
	e := off
	for e < len(b) && isIdentByte(b[e]) {
		e++
	}
	if e == off {
		e = off + 1
		if b[off] == '\n' || b[off] == '\r' {
			e = off
		}
	}
	return e
}

func isIdentByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
}

func toDiagList(name string, err error) []transpile.Diagnostic {
	var out []transpile.Diagnostic
	var el scanner.ErrorList
	if errors.As(err, &el) {
		for _, e := range el {
			if e.Pos.Filename == name {
				out = append(out, transpile.Diagnostic{Pos: e.Pos, Msg: e.Msg})
			}
		}
	}
	return out
}

func toRange(v any) (Range, bool) {
	b, err := json.Marshal(v)
	if err != nil {
		return Range{}, false
	}
	var r Range
	if json.Unmarshal(b, &r) != nil {
		return Range{}, false
	}
	return r, true
}
