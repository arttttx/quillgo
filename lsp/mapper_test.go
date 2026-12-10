package lsp

import (
	"go/scanner"
	"go/token"
	"strings"
	"testing"

	"github.com/arttttx/quillgo/transpile"
)

const mapSrc = `package p

import "strconv"

type Config struct{ Port int }

func f(s string)? int {
	n := strconv.Atoi(s)? + strconv.Atoi("Привет")? // два подъёма на одной строке
	m := strconv.Atoi(s)?; k := n + m
	return k
}

func g(p string)? Config {
	port := strconv.Atoi(p)? "port"
	return Config{Port: port}
}
`

func genFor(t *testing.T, path, src string) []byte {
	t.Helper()
	code, err := transpile.SourceLenient([]byte(src), transpile.Options{Filename: path})
	if err != nil {
		t.Fatalf("transpile: %v", err)
	}
	return code
}

// Каждый идентификатор исходника отображается в сгенерированный код
// и обратно в ту же позицию, а текст в отображённой позиции совпадает.
func TestMapperRoundTrip(t *testing.T) {
	path := "/tmp/x/map.qgo"
	gen := genFor(t, path, mapSrc)
	m := newMapper(path, []byte(mapSrc), gen)

	fset := token.NewFileSet()
	f := fset.AddFile("src", -1, len(mapSrc))
	var sc scanner.Scanner
	sc.Init(f, []byte(mapSrc), func(token.Position, string) {}, 0)
	n := 0
	for {
		pos, tk, lit := sc.Scan()
		if tk == token.EOF {
			break
		}
		if tk != token.IDENT {
			continue
		}
		off := f.Offset(pos)
		g, ok := m.srcToGen(off)
		if !ok {
			t.Errorf("ident %q at %d: not mapped to generated code", lit, off)
			continue
		}
		if got := string(gen[g : g+len(lit)]); got != lit {
			t.Errorf("ident %q at %d maps to %q", lit, off, got)
		}
		back, user := m.genToSrc(g + 1)
		if !user || back != off+1 {
			t.Errorf("ident %q: round trip %d -> %d -> %d (user=%v)", lit, off+1, g+1, back, user)
		}
		n++
	}
	if n < 20 {
		t.Fatalf("too few identifiers checked: %d", n)
	}
}

// Синтетический код (проверка ошибки) отображается на `?`, а не в чужие токены.
func TestMapperSynthetic(t *testing.T) {
	path := "/tmp/x/map.qgo"
	gen := genFor(t, path, mapSrc)
	m := newMapper(path, []byte(mapSrc), gen)
	i := strings.Index(string(gen), "__qgoErr")
	if i < 0 {
		t.Fatal("no synthetic code")
	}
	src, user := m.genToSrc(i)
	if user {
		t.Fatalf("synthetic token reported as user code")
	}
	if c := mapSrc[src]; c != '?' && c != ' ' {
		// якорь — позиция `?` (или начало оператора)
		line := m.src.position(src).Line
		if line < 6 || line > 14 {
			t.Errorf("synthetic code anchored at %q (line %d)", mapSrc[src:src+5], line)
		}
	}
}

func TestMapperUTF16(t *testing.T) {
	path := "/tmp/x/map.qgo"
	gen := genFor(t, path, mapSrc)
	m := newMapper(path, []byte(mapSrc), gen)
	// строка `n := ...("Привет")? // ...`: позиция после кириллицы в UTF-16
	line := 7
	lineText := strings.Split(mapSrc, "\n")[line]
	byteCol := strings.Index(lineText, `")?`) // перед закрывающей кавычкой
	utf16Col := len([]rune(lineText[:byteCol]))
	p := Position{Line: line, Character: utf16Col}
	if off := m.src.offset(p); off != m.src.ls[line]+byteCol {
		t.Fatalf("utf16 -> offset: got %d want %d", off, m.src.ls[line]+byteCol)
	}
	if back := m.src.position(m.src.ls[line] + byteCol); back != p {
		t.Fatalf("offset -> utf16: got %+v want %+v", back, p)
	}
	g, ok := m.srcPosToGen(p)
	if !ok {
		t.Fatal("not mapped")
	}
	s, ok := m.genPosToSrc(g)
	if !ok || s != p {
		t.Fatalf("round trip %+v -> %+v -> %+v", p, g, s)
	}
}

// Тип результата в сигнатуре `func g(p string)? Config` синтезируется в
// `(Config, error)` — он должен отображаться на `Config` исходника.
func TestMapperResultType(t *testing.T) {
	path := "/tmp/x/map.qgo"
	gen := genFor(t, path, mapSrc)
	m := newMapper(path, []byte(mapSrc), gen)
	off := strings.Index(mapSrc, "? Config {") + 2
	g, ok := m.srcToGen(off)
	if !ok || string(gen[g:g+6]) != "Config" {
		t.Fatalf("result type not mapped: ok=%v %q", ok, gen[g:g+6])
	}
}

func TestApplyChange(t *testing.T) {
	b := []byte("привет\nмир\n")
	b = applyChange(b, &Range{Start: Position{1, 0}, End: Position{1, 3}}, "world")
	if string(b) != "привет\nworld\n" {
		t.Fatalf("got %q", b)
	}
	b = applyChange(b, nil, "x")
	if string(b) != "x" {
		t.Fatalf("full replace: %q", b)
	}
}

func TestHasQgoTag(t *testing.T) {
	for src, want := range map[string]bool{
		"//go:build qgo\n\npackage p\n":          true,
		"//go:build linux && qgo\n\npackage p\n": true,
		"//go:build !qgo\n\npackage p\n":         false,
		"package p\n//go:build qgo\n":            false,
		"//go:build qgox\n\npackage p\n":         false,
	} {
		if got := hasQgoTag([]byte(src)); got != want {
			t.Errorf("hasQgoTag(%q) = %v", src, got)
		}
	}
}

func TestMergeTags(t *testing.T) {
	got := mergeTags([]any{"-tags=integration", "-v"})
	if got[0] != "-tags=qgo,integration" {
		t.Fatalf("got %v", got)
	}
	got = mergeTags(nil)
	if len(got) != 1 || got[0] != "-tags=qgo" {
		t.Fatalf("got %v", got)
	}
	got = mergeTags([]any{"-tags=qgo"})
	if len(got) != 1 {
		t.Fatalf("duplicated: %v", got)
	}
}
