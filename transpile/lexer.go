package transpile

import (
	"bytes"
	"fmt"
	"go/scanner"
	"go/token"
	"strings"
)

// ---------------------------------------------------------------- сканирование

func (s *state) scan() error {
	s.file = s.fset.AddFile(s.opts.Filename, -1, len(s.src))
	var errs scanner.ErrorList
	var sc scanner.Scanner
	sc.Init(s.file, s.src, func(pos token.Position, msg string) {
		if strings.Contains(msg, "'?'") {
			return
		}
		errs.Add(pos, msg)
	}, scanner.ScanComments)
	for {
		pos, t, lit := sc.Scan()
		off := s.file.Offset(pos)
		k := tok{off: off, tok: t}
		switch {
		case t == token.EOF:
			k.end = off
		case t == token.SEMICOLON && lit == "\n":
			k.end = off
		case t == token.COMMENT:
			k.end = s.commentEnd(off, lit)
			k.text = string(s.src[off:k.end])
		case lit != "":
			k.text = lit
			k.end = off + len(lit)
			if t == token.STRING || t == token.CHAR {
				// raw string: lit без \r, а в исходнике \r может быть
				k.end = s.literalEnd(off, t, lit)
				k.text = string(s.src[off:k.end])
			}
		default:
			k.text = t.String()
			k.end = off + len(k.text)
		}
		s.toks = append(s.toks, k)
		if t == token.EOF {
			break
		}
	}
	if len(errs) > 0 {
		errs.Sort()
		return errs
	}
	return nil
}

func (s *state) commentEnd(off int, lit string) int {
	if strings.HasPrefix(lit, "//") {
		e := bytes.IndexByte(s.src[off:], '\n')
		if e < 0 {
			return len(s.src)
		}
		if e > 0 && s.src[off+e-1] == '\r' {
			e--
		}
		return off + e
	}
	e := bytes.Index(s.src[off+2:], []byte("*/"))
	if e < 0 {
		return len(s.src)
	}
	return off + 2 + e + 2
}

func (s *state) literalEnd(off int, t token.Token, lit string) int {
	if t == token.STRING && strings.HasPrefix(lit, "`") {
		e := bytes.IndexByte(s.src[off+1:], '`')
		if e < 0 {
			return len(s.src)
		}
		return off + 1 + e + 1
	}
	return off + len(lit)
}

func (s *state) isQ(i int) bool {
	return i >= 0 && i < len(s.toks) && s.toks[i].tok == token.ILLEGAL && s.toks[i].text == "?"
}

func (s *state) is(i int, t token.Token) bool {
	return i >= 0 && i < len(s.toks) && s.toks[i].tok == t
}

func (s *state) errorf(i int, format string, args ...any) {
	s.errorAt(s.toks[i].off, format, args...)
}

func (s *state) softAt(off int, format string, args ...any) {
	s.soft.Add(s.file.Position(s.file.Pos(off)), fmt.Sprintf(format, args...))
}

func (s *state) errorAt(off int, format string, args ...any) {
	s.errs.Add(s.file.Position(s.file.Pos(off)), fmt.Sprintf(format, args...))
}
