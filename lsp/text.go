package lsp

import (
	"net/url"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Position и Range — как в LSP (character — в единицах UTF-16).
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// lineStarts — смещения начал строк.
func lineStarts(text []byte) []int {
	ls := []int{0}
	for i, b := range text {
		if b == '\n' {
			ls = append(ls, i+1)
		}
	}
	return ls
}

// text — содержимое документа с индексом строк.
type text struct {
	b  []byte
	ls []int
}

func newText(b []byte) *text { return &text{b: b, ls: lineStarts(b)} }

// offset переводит LSP-позицию в смещение (байты).
func (t *text) offset(p Position) int {
	if p.Line < 0 {
		return 0
	}
	if p.Line >= len(t.ls) {
		return len(t.b)
	}
	off := t.ls[p.Line]
	end := len(t.b)
	if p.Line+1 < len(t.ls) {
		end = t.ls[p.Line+1] - 1
	}
	u := 0
	for off < end && u < p.Character {
		r, size := utf8.DecodeRune(t.b[off:end])
		if r == '\r' && off+1 == end {
			break
		}
		u += runeLen16(r)
		if u > p.Character { // посередине суррогатной пары
			break
		}
		off += size
	}
	return off
}

// position переводит смещение в LSP-позицию.
func (t *text) position(off int) Position {
	if off < 0 {
		off = 0
	}
	if off > len(t.b) {
		off = len(t.b)
	}
	line := searchLE(t.ls, off)
	u := 0
	for i := t.ls[line]; i < off; {
		r, size := utf8.DecodeRune(t.b[i:])
		u += runeLen16(r)
		i += size
	}
	return Position{Line: line, Character: u}
}

// lineCol переводит 1-based строку и байтовую колонку в смещение.
func (t *text) lineCol(line, col int) int {
	if line < 1 {
		return 0
	}
	if line > len(t.ls) {
		return len(t.b)
	}
	off := t.ls[line-1] + col - 1
	if off > len(t.b) {
		off = len(t.b)
	}
	return off
}

// searchLE — индекс последнего элемента xs, не большего v (xs отсортирован, xs[0] <= v).
func searchLE(xs []int, v int) int {
	lo, hi := 0, len(xs)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if xs[mid] <= v {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// applyChange применяет изменение textDocument/didChange (r == nil — весь текст).
func applyChange(b []byte, r *Range, repl string) []byte {
	if r == nil {
		return []byte(repl)
	}
	t := newText(b)
	s, e := t.offset(r.Start), t.offset(r.End)
	if e < s {
		s, e = e, s
	}
	out := make([]byte, 0, len(b)-(e-s)+len(repl))
	out = append(out, b[:s]...)
	out = append(out, repl...)
	out = append(out, b[e:]...)
	return out
}

// uriToPath / pathToURI — file:// URI <-> путь.
func uriToPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	p := u.Path
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' { // /C:/x на Windows
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

func pathToURI(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// runeLen16 — длина руны в единицах UTF-16.
func runeLen16(r rune) int {
	if r >= 0x10000 {
		return 2
	}
	return 1
}
