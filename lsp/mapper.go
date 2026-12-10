package lsp

import (
	"bytes"
	"go/scanner"
	"go/token"
	"path/filepath"
	"sort"
)

var bom = []byte("\xef\xbb\xbf")

// gtok — токен сгенерированного кода и его место в исходнике.
type gtok struct {
	genOff, genEnd int
	srcOff         int  // -1: не отображается в исходник (заголовок и т.п.)
	user           bool // токен — копия пользовательского токена (текст совпадает)
	text           string
}

// mapper отображает смещения между исходником (.qgo или .go с тегом qgo)
// и сгенерированным Go. Основа — директивы //line и /*line*/ в сгенерированном
// коде: go/scanner применяет их сам. Токен считается пользовательским, если
// текст исходника в отображённой позиции совпадает с текстом токена.
// Синтетические копии пользовательских идентификаторов (например, типы
// результатов в `(T, error)`) сопоставляются с одноимёнными токенами той же
// строки исходника по порядку.
type mapper struct {
	src, gen *text
	toks     []gtok // по genOff
	bySrc    []int  // индексы пользовательских токенов по srcOff
}

func newMapper(srcPath string, src, gen []byte) *mapper {
	m := &mapper{src: newText(src), gen: newText(gen)}
	shift := 0
	if bytes.HasPrefix(src, bom) {
		shift = len(bom)
	}
	stripped := newText(src[shift:])
	srcPath = filepath.Clean(srcPath)

	fset := token.NewFileSet()
	f := fset.AddFile("gen.go", -1, len(gen))
	var sc scanner.Scanner
	sc.Init(f, gen, func(token.Position, string) {}, scanner.ScanComments)
	for {
		pos, t, lit := sc.Scan()
		if t == token.EOF {
			break
		}
		if t == token.SEMICOLON && lit == "\n" {
			continue
		}
		txt := lit
		if txt == "" {
			txt = t.String()
		}
		off := f.Offset(pos)
		g := gtok{genOff: off, genEnd: off + len(txt), srcOff: -1, text: txt}
		if p := fset.PositionFor(pos, true); filepath.Clean(p.Filename) == srcPath && p.Line > 0 {
			col := p.Column
			if col < 1 {
				// после //line без колонки колонки «неизвестны», но такие
				// строки совпадают с исходником байт в байт
				col = fset.PositionFor(pos, false).Column
			}
			so := stripped.lineCol(p.Line, col) + shift
			g.srcOff = so
			if so >= 0 && so+len(txt) <= len(src) && string(src[so:so+len(txt)]) == txt {
				g.user = true
			}
		}
		m.toks = append(m.toks, g)
	}

	// синтетические копии идентификаторов: сопоставление по строке исходника
	claimed := map[int]bool{}
	for _, g := range m.toks {
		if g.user {
			claimed[g.srcOff] = true
		}
	}
	type stok struct {
		off  int
		text string
	}
	srcIdents := map[int][]stok{} // строка (1-based) -> идентификаторы
	sfset := token.NewFileSet()
	sf := sfset.AddFile("src", -1, len(src)-shift)
	var ss scanner.Scanner
	ss.Init(sf, src[shift:], func(token.Position, string) {}, 0)
	for {
		pos, t, lit := ss.Scan()
		if t == token.EOF {
			break
		}
		if t == token.IDENT {
			p := sf.Position(pos)
			srcIdents[p.Line] = append(srcIdents[p.Line], stok{sf.Offset(pos) + shift, lit})
		}
	}
	for i := range m.toks {
		g := &m.toks[i]
		if g.user || g.srcOff < 0 || !isIdentText(g.text) {
			continue
		}
		line := m.src.position(g.srcOff).Line + 1 // BOM не добавляет строк
		for _, c := range srcIdents[line] {
			if c.text == g.text && !claimed[c.off] {
				claimed[c.off] = true
				g.srcOff, g.user = c.off, true
				break
			}
		}
	}

	for i, g := range m.toks {
		if g.user {
			m.bySrc = append(m.bySrc, i)
		}
	}
	sort.SliceStable(m.bySrc, func(a, b int) bool { return m.toks[m.bySrc[a]].srcOff < m.toks[m.bySrc[b]].srcOff })
	return m
}

func isIdentText(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= 0x80 || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// genToSrc: смещение в сгенерированном коде -> смещение в исходнике.
// user=false — позиция в синтетическом коде (возвращается его якорь, обычно `?`).
func (m *mapper) genToSrc(off int) (int, bool) {
	i := sort.Search(len(m.toks), func(k int) bool { return m.toks[k].genOff > off }) - 1
	if i < 0 {
		return 0, false
	}
	// пропускаем токены без отображения (заголовок)
	for i >= 0 && m.toks[i].srcOff < 0 {
		i--
	}
	if i < 0 {
		return 0, false
	}
	t := m.toks[i]
	// на границе: конец пользовательского токена важнее начала синтетического
	if !t.user && t.genOff == off && i > 0 && m.toks[i-1].user && m.toks[i-1].genEnd == off {
		p := m.toks[i-1]
		return p.srcOff + len(p.text), true
	}
	if !t.user {
		return t.srcOff, false
	}
	if off <= t.genEnd {
		return t.srcOff + (off - t.genOff), true
	}
	return t.srcOff + len(t.text), true // промежуток: конец предыдущего токена
}

// srcToGen: смещение в исходнике -> смещение в сгенерированном коде.
// ok=false, если позиция не внутри и не на границе пользовательского токена.
func (m *mapper) srcToGen(off int) (int, bool) {
	k := sort.Search(len(m.bySrc), func(j int) bool { return m.toks[m.bySrc[j]].srcOff > off }) - 1
	if k < 0 {
		if len(m.bySrc) > 0 {
			return m.toks[m.bySrc[0]].genOff, false
		}
		return 0, false
	}
	t := m.toks[m.bySrc[k]]
	if off <= t.srcOff+len(t.text) {
		return t.genOff + (off - t.srcOff), true
	}
	return t.genEnd, false
}

// srcPosToGen / genRangeToSrc — то же в LSP-позициях.
func (m *mapper) srcPosToGen(p Position) (Position, bool) {
	g, ok := m.srcToGen(m.src.offset(p))
	return m.gen.position(g), ok
}

func (m *mapper) genPosToSrc(p Position) (Position, bool) {
	s, ok := m.genToSrc(m.gen.offset(p))
	return m.src.position(s), ok
}

func (m *mapper) genRangeToSrc(r Range) (Range, bool) {
	s, ok1 := m.genPosToSrc(r.Start)
	e, ok2 := m.genPosToSrc(r.End)
	if !ok1 || e.Line < s.Line || (e.Line == s.Line && e.Character < s.Character) {
		e = s
	}
	return Range{Start: s, End: e}, ok1 && ok2
}
