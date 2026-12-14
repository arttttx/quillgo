package transpile

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"go/token"
	"regexp"
	"sort"
	"strings"
)

// Format форматирует исходник QuillGo (.qgo или .go с ?-синтаксисом) по правилам gofmt.
//
// Конструкции `?` временно кодируются валидным Go, который gofmt форматирует
// как обычный код, а после форматирования восстанавливаются:
//
//	expr?            -> __qgoQ(expr)
//	expr? "msg"      -> __qgoQm(expr, "msg")
//	expr? ErrX       -> __qgoQw(expr, ErrX)
//	expr? { L: ... } -> __qgoQ(expr); switch __qgoMatch { case __qgoL, L: ... }
//	expr? ... or a, b -> __qgoOr(<expr? ...>, a, b)
//	func f()? T      -> func f() /*?*/ T
//
// Результат сверяется с исходником по потоку токенов. При расхождении
// возвращается ошибка, а исходник не меняется.
//
// Канонический вид match-блока совпадает с gofmt-видом switch: метки стоят на
// уровне оператора, тела — с отступом.
func Format(src []byte) ([]byte, error) {
	src = bytes.TrimPrefix(src, bom)
	toks, err := lex(src)
	if err != nil {
		return nil, err
	}
	hasQ := false
	for _, t := range toks {
		if isQTok(t) {
			hasQ = true
			break
		}
	}
	if !hasQ {
		out, err := format.Source(src)
		if err != nil {
			return nil, err
		}
		// gofmt на некоторых фрагментах выдаёт код, который сам не разбирает
		if _, err := format.Source(out); err != nil {
			return nil, fmt.Errorf("qgo fmt: formatting would produce invalid code (%v); file left unchanged", err)
		}
		return out, nil
	}
	enc, err := encodeQ(src, toks)
	if err != nil {
		return nil, err
	}
	out, err := format.Source(enc)
	if err != nil {
		return nil, fmt.Errorf("qgo fmt: %w", err)
	}
	dec, err := decodeQ(out)
	if err != nil {
		return nil, err
	}
	if err := sameTokens(src, dec); err != nil {
		return nil, err
	}
	// результат должен снова разбираться (gofmt может испортить код, например
	// с символом \f внутри комментария)
	if toks2, err := lex(dec); err == nil {
		if enc2, err := encodeQ(dec, toks2); err == nil {
			if _, err := format.Source(enc2); err != nil {
				return nil, fmt.Errorf("qgo fmt: formatting would produce invalid code (%v); file left unchanged", err)
			}
		}
	}
	return dec, nil
}

func lex(src []byte) ([]tok, error) {
	s := &state{opts: Options{Filename: "input.qgo"}, fset: token.NewFileSet(), src: src, pkgIdx: -1}
	if err := s.scan(); err != nil {
		return nil, err
	}
	return s.toks, nil
}

func isQTok(t tok) bool { return t.tok == token.ILLEGAL && t.text == "?" }

type edit struct {
	off, end int // заменить src[off:end]
	text     string
}

// encodeQ кодирует ?-конструкции валидным Go.
func encodeQ(src []byte, all []tok) ([]byte, error) {
	// работаем по токенам без комментариев; авто-`;` (переводы строк) оставляем —
	// они разделяют метки и операторы в match-блоке
	var ts []tok
	for _, t := range all {
		if t.tok == token.COMMENT {
			continue
		}
		ts = append(ts, t)
	}
	match := func(i int) int { // парная закрывающая скобка
		d := 0
		for j := i; j < len(ts); j++ {
			switch ts[j].tok {
			case token.LPAREN, token.LBRACK, token.LBRACE:
				d++
			case token.RPAREN, token.RBRACK, token.RBRACE:
				d--
				if d == 0 {
					return j
				}
			}
		}
		return -1
	}
	back := func(k int) int { // парная открывающая скобка
		d := 0
		for j := k; j >= 0; j-- {
			switch ts[j].tok {
			case token.RPAREN, token.RBRACK, token.RBRACE:
				d++
			case token.LPAREN, token.LBRACK, token.LBRACE:
				d--
				if d == 0 {
					return j
				}
			}
		}
		return -1
	}
	is := func(i int, t token.Token) bool { return i >= 0 && i < len(ts) && ts[i].tok == t }

	// isSig: `(`...`)` перед `?` — параметры сигнатуры функции.
	isSig := func(close int) bool {
		open := back(close)
		if open < 0 {
			return false
		}
		p := open - 1
		if is(p, token.FUNC) { // func(...)? — литерал или тип
			return true
		}
		if is(p, token.RBRACK) { // func Name[T any](...)?
			if o := back(p); o > 0 {
				p = o - 1
			}
		}
		if is(p, token.IDENT) {
			if is(p-1, token.FUNC) { // func Name(...)?
				return true
			}
			if is(p-1, token.RPAREN) { // func (r T) Name(...)?
				if o := back(p - 1); o > 0 && is(o-1, token.FUNC) {
					return true
				}
			}
			// метод интерфейса: внутри interface { ... }
			d := 0
			for j := p - 1; j >= 0; j-- {
				switch ts[j].tok {
				case token.RBRACE:
					d++
				case token.LBRACE:
					if d == 0 {
						return is(j-1, token.INTERFACE)
					}
					d--
				}
			}
		}
		return false
	}

	// funcLit: `{` в open — тело функционального литерала `func(...) R {`;
	// возвращает индекс `func` или -1. Результат R пропускается целиком:
	// `error`, `*pkg.T`, `[]T`, `(int, error)`, `?`, `? T`, `interface{}`.
	funcLit := func(open int) int {
		for j := open - 1; j >= 0; j-- {
			switch t := ts[j]; {
			case t.tok == token.RPAREN:
				o := back(j)
				if o < 0 {
					return -1
				}
				if is(o-1, token.FUNC) {
					return o - 1
				}
				j = o
			case t.tok == token.RBRACK || t.tok == token.RBRACE:
				o := back(j)
				if o < 0 {
					return -1
				}
				j = o
			case t.tok == token.IDENT || t.tok == token.PERIOD || t.tok == token.MUL ||
				t.tok == token.MAP || t.tok == token.CHAN || t.tok == token.ARROW ||
				t.tok == token.INTERFACE || t.tok == token.STRUCT || isQTok(t):
			default:
				return -1
			}
		}
		return -1
	}

	// operandStart: начало первичного выражения, заканчивающегося в k.
	operandStart := func(k int) int {
		for k >= 0 {
			switch ts[k].tok {
			case token.RPAREN, token.RBRACK, token.RBRACE:
				open := back(k)
				if open < 0 {
					return -1
				}
				if ts[k].tok == token.RBRACE {
					if f := funcLit(open); f >= 0 {
						return f // func() error { ... }()?
					}
				}
				p := open - 1
				switch {
				case is(p, token.FUNC):
					return p
				case is(p, token.IDENT) || is(p, token.RPAREN) || is(p, token.RBRACK) || is(p, token.RBRACE):
					k = p
					continue
				case is(p, token.PERIOD) && ts[k].tok == token.RPAREN:
					k = p - 1
					continue
				case p >= 0 && isQTok(ts[p]): // f()?(x) / a()?[i]
					k = p - 1
					continue
				}
				return open
			case token.IDENT, token.INT, token.FLOAT, token.IMAG, token.CHAR, token.STRING:
				if is(k-1, token.PERIOD) {
					k -= 2
					if k >= 0 && isQTok(ts[k]) { // a()?.b — цепочка через `?`
						k--
					}
					continue
				}
				return k
			default:
				return -1
			}
		}
		return -1
	}

	// isOr: `or` со значениями после ? (см. parseHandler в question.go)
	isOr := func(k int) bool {
		if !is(k, token.IDENT) || ts[k].text != "or" || k+1 >= len(ts) {
			return false
		}
		switch ts[k+1].tok {
		case token.SEMICOLON, token.RBRACE, token.RPAREN, token.RBRACK, token.COMMA, token.EOF, token.COLON:
			return false
		}
		return true
	}
	var edits []edit
	// addOr: `or` в k — оборачивает весь ?-операнд с обработчиком и значения в __qgoOr(...)
	addOr := func(st, k int) {
		if !isOr(k) {
			return
		}
		d := 0
		e := k + 1
	scan:
		for ; e < len(ts); e++ {
			switch ts[e].tok {
			case token.LPAREN, token.LBRACK, token.LBRACE:
				d++
			case token.RPAREN, token.RBRACK:
				d--
			case token.RBRACE:
				if d == 0 {
					break scan
				}
				d--
			case token.SEMICOLON, token.EOF:
				if d == 0 {
					break scan
				}
			}
		}
		if e == k+1 {
			return
		}
		edits = append(edits, edit{ts[k].off, ts[k].end, ","}, edit{ts[e-1].end, ts[e-1].end, ")"}, edit{ts[st].off, ts[st].off, "__qgoOr("})
	}
	for i, t := range ts {
		if !isQTok(t) {
			continue
		}
		if i == 0 {
			return nil, errors.New("qgo fmt: unexpected ? at start of file")
		}
		if is(i-1, token.RPAREN) && isSig(i-1) {
			edits = append(edits, edit{t.off, t.end, " /*?*/ "})
			continue
		}
		st := operandStart(i - 1)
		if st < 0 {
			return nil, fmt.Errorf("qgo fmt: cannot determine the operand of ? at offset %d", t.off)
		}
		// обработчик
		j := i + 1
		switch {
		case isOr(j):
			edits = append(edits, edit{ts[st].off, ts[st].off, "__qgoQ("}, edit{t.off, t.end, ")"})
			addOr(st, j)
			continue
		case is(j, token.STRING):
			edits = append(edits, edit{ts[st].off, ts[st].off, "__qgoQm("}, edit{t.off, ts[j].off, ", "}, edit{ts[j].end, ts[j].end, ")"})
			addOr(st, j+1)
			continue
		case is(j, token.IDENT):
			k := j + 1
			for {
				if is(k, token.PERIOD) && is(k+1, token.IDENT) {
					k += 2
					continue
				}
				if is(k, token.LPAREN) {
					if c := match(k); c > 0 {
						k = c + 1
						continue
					}
				}
				break
			}
			edits = append(edits, edit{ts[st].off, ts[st].off, "__qgoQw("}, edit{t.off, ts[j].off, ", "}, edit{ts[k-1].end, ts[k-1].end, ")"})
			addOr(st, k)
			continue
		case is(j, token.LBRACE) && !inHeaderAt(ts, st) && isMatchBlock(ts, j, match):
			edits = append(edits, edit{ts[st].off, ts[st].off, "__qgoQ("}, edit{t.off, t.end, "); switch __qgoMatch"})
			// метки верхнего уровня блока
			end := match(j)
			stmtStart := true
			d := 0
			for k := j + 1; k < end; k++ {
				switch ts[k].tok {
				case token.LPAREN, token.LBRACK, token.LBRACE:
					d++
				case token.RPAREN, token.RBRACK, token.RBRACE:
					d--
				}
				if d != 0 {
					stmtStart = false
					continue
				}
				if stmtStart && ts[k].tok != token.CASE && ts[k].tok != token.DEFAULT && labelAhead(ts, k, end) {
					edits = append(edits, edit{ts[k].off, ts[k].off, "case __qgoL, "})
				}
				stmtStart = ts[k].tok == token.SEMICOLON || ts[k].tok == token.COLON
			}
			continue
		}
		edits = append(edits, edit{ts[st].off, ts[st].off, "__qgoQ("}, edit{t.off, t.end, ")"})
	}
	return applyEdits(src, edits), nil
}

// inHeaderAt: токен k находится в заголовке if/switch/for/select
// (тогда `{` после `?` — тело оператора, а не match-блок).
func inHeaderAt(ts []tok, k int) bool {
	d := 0
	for j := k - 1; j >= 0; j-- {
		switch ts[j].tok {
		case token.RPAREN, token.RBRACK, token.RBRACE:
			d++
		case token.LPAREN, token.LBRACK:
			d--
		case token.LBRACE:
			if d == 0 {
				return false
			}
			d--
		case token.SEMICOLON:
			if d == 0 && ts[j].text == "" { // перевод строки — конец предыдущего оператора
				return false
			}
		case token.COLON:
			if d == 0 {
				return false
			}
		case token.IF, token.SWITCH, token.FOR, token.SELECT:
			if d <= 0 {
				return true
			}
		}
	}
	return false
}

// isMatchBlock: `{` после `?` открывает блок сопоставления, а не тело if:
// внутри первым идёт метка `X:`, case/default или он пуст.
func isMatchBlock(ts []tok, j int, match func(int) int) bool {
	end := match(j)
	if end < 0 {
		return false
	}
	k := j + 1
	for k < end && ts[k].tok == token.SEMICOLON {
		k++
	}
	if k == end {
		return false
	}
	if ts[k].tok == token.CASE || ts[k].tok == token.DEFAULT {
		return true
	}
	return labelAhead(ts, k, end)
}

// labelAhead: с позиции k начинается метка `выражение:` (двоеточие на верхнем
// уровне раньше, чем конец оператора).
func labelAhead(ts []tok, k, end int) bool {
	d := 0
	for ; k < end; k++ {
		switch ts[k].tok {
		case token.LPAREN, token.LBRACK, token.LBRACE:
			d++
		case token.RPAREN, token.RBRACK, token.RBRACE:
			d--
		case token.COLON:
			if d == 0 {
				return true
			}
		case token.SEMICOLON, token.DEFINE, token.ASSIGN:
			if d == 0 {
				return false
			}
		}
	}
	return false
}

func applyEdits(src []byte, edits []edit) []byte {
	// при равных смещениях вставки, добавленные позже (внешние `?`), идут первыми
	idx := make([]int, len(edits))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		ea, eb := edits[idx[a]], edits[idx[b]]
		if ea.off != eb.off {
			return ea.off < eb.off
		}
		return idx[a] > idx[b]
	})
	sorted := make([]edit, len(edits))
	for i, k := range idx {
		sorted[i] = edits[k]
	}
	edits = sorted
	var out bytes.Buffer
	last := 0
	for _, e := range edits {
		if e.off < last {
			continue
		}
		out.Write(src[last:e.off])
		out.WriteString(e.text)
		last = e.end
	}
	out.Write(src[last:])
	return out.Bytes()
}

var (
	reMatchJoin = regexp.MustCompile(`\?\s*\n[ \t]*switch __qgoMatch \{`)
	reLabel     = regexp.MustCompile(`case __qgoL, `)
	reSig       = regexp.MustCompile(` ?/\*\?\*/`)
	reSigEOL    = regexp.MustCompile(` ?/\*\?\*/[ \t]*(\n|$)`)
)

// decodeQ восстанавливает ?-синтаксис в отформатированном коде.
func decodeQ(out []byte) ([]byte, error) {
	toks, err := lex(out)
	if err != nil {
		return nil, err
	}
	var edits []edit
	depthMatch := func(i int) int {
		d := 0
		for j := i; j < len(toks); j++ {
			switch toks[j].tok {
			case token.LPAREN, token.LBRACK, token.LBRACE:
				d++
			case token.RPAREN, token.RBRACK, token.RBRACE:
				d--
				if d == 0 {
					return j
				}
			}
		}
		return -1
	}
	for i, t := range toks {
		if t.tok != token.IDENT || !(strings.HasPrefix(t.text, "__qgoQ") || t.text == "__qgoOr") || i+1 >= len(toks) || toks[i+1].tok != token.LPAREN {
			continue
		}
		open := i + 1
		close := depthMatch(open)
		if close < 0 {
			return nil, errors.New("qgo fmt: internal error: unbalanced marker")
		}
		switch t.text {
		case "__qgoOr":
			// первая запятая верхнего уровня отделяет ?-выражение от значений
			comma, d := -1, 0
			for k := open + 1; k < close && comma < 0; k++ {
				switch toks[k].tok {
				case token.LPAREN, token.LBRACK, token.LBRACE:
					d++
				case token.RPAREN, token.RBRACK, token.RBRACE:
					d--
				case token.COMMA:
					if d == 0 {
						comma = k
					}
				}
			}
			if comma < 0 {
				return nil, errors.New("qgo fmt: internal error: or marker without values")
			}
			edits = append(edits, edit{t.off, toks[open].end, ""}, edit{toks[comma].off, toks[comma].end, " or"}, edit{toks[close].off, toks[close].end, ""})
		case "__qgoQ":
			edits = append(edits, edit{t.off, toks[open].end, ""}, edit{toks[close].off, toks[close].end, "?"})
		case "__qgoQm", "__qgoQw":
			// последняя запятая верхнего уровня отделяет обработчик
			comma, d := -1, 0
			for k := open + 1; k < close; k++ {
				switch toks[k].tok {
				case token.LPAREN, token.LBRACK, token.LBRACE:
					d++
				case token.RPAREN, token.RBRACK, token.RBRACE:
					d--
				case token.COMMA:
					if d == 0 {
						comma = k
					}
				}
			}
			if comma < 0 {
				return nil, errors.New("qgo fmt: internal error: handler marker without handler")
			}
			// gofmt мог перенести аргументы на новые строки: склеиваем `op? handler`
			handler := strings.TrimSpace(string(out[toks[comma].end:toks[close].off]))
			handler = strings.TrimSuffix(handler, ",")
			handler = strings.TrimSpace(handler)
			edits = append(edits, edit{t.off, toks[open].end, ""}, edit{toks[comma].off, toks[close].end, "? " + handler})
		}
	}
	res := applyEdits(out, edits)
	res = reMatchJoin.ReplaceAll(res, []byte("? {"))
	res = reLabel.ReplaceAll(res, nil)
	res = reSigEOL.ReplaceAll(res, []byte("?$1"))
	res = reSig.ReplaceAll(res, []byte("?"))
	// повторный gofmt-проход не нужен: правки не меняют отступы строк
	return res, nil
}

// sameTokens проверяет, что форматирование не изменило поток токенов.
func sameTokens(a, b []byte) error {
	ta, err := lex(a)
	if err != nil {
		return err
	}
	tb, err := lex(b)
	if err != nil {
		return fmt.Errorf("qgo fmt: internal error: result does not scan: %w", err)
	}
	sig := func(ts []tok) []string {
		var out, imports []string
		for k := 0; k < len(ts); k++ {
			t := ts[k]
			if t.tok == token.IMPORT { // gofmt сортирует импорты: сравниваем как множество
				end := k + 1
				if end < len(ts) && ts[end].tok == token.LPAREN {
					for end < len(ts) && ts[end].tok != token.RPAREN {
						end++
					}
				} else {
					for end < len(ts) && ts[end].tok != token.STRING {
						end++
					}
				}
				var spec []string
				for j := k + 1; j <= end && j < len(ts); j++ {
					switch ts[j].tok {
					case token.STRING:
						spec = append(spec, ts[j].text)
						imports = append(imports, strings.Join(spec, " "))
						spec = nil
					case token.IDENT, token.PERIOD:
						spec = append(spec, ts[j].text)
					}
				}
				k = end
				continue
			}
			if t.tok == token.COMMENT || t.tok == token.SEMICOLON || t.tok == token.EOF {
				continue
			}
			// gofmt нормализует запятые в конце списков
			if t.tok == token.COMMA {
				continue
			}
			out = append(out, t.text)
		}
		sort.Strings(imports)
		return append(out, imports...)
	}
	sa, sb := sig(ta), sig(tb)
	if strings.Join(sa, "\x00") != strings.Join(sb, "\x00") {
		for k := 0; k < len(sa) && k < len(sb); k++ {
			if sa[k] != sb[k] {
				return fmt.Errorf("qgo fmt: internal error: formatting changed the code near %q (please report); file left unchanged", sa[k])
			}
		}
		return errors.New("qgo fmt: internal error: formatting changed the code (please report); file left unchanged")
	}
	return nil
}
