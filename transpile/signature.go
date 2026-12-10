package transpile

import (
	"go/token"
	"strings"
)

// ---------------------------------------------------------------- сигнатуры

func (s *state) matchGroup(i int) int {
	d := 0
	for j := i; j < len(s.toks); j++ {
		switch s.toks[j].tok {
		case token.LPAREN, token.LBRACK, token.LBRACE:
			d++
		case token.RPAREN, token.RBRACK, token.RBRACE:
			d--
			if d == 0 {
				return j
			}
		case token.EOF:
			return j
		}
	}
	return len(s.toks) - 1
}

func (s *state) startsType(i int) bool {
	if i >= len(s.toks) {
		return false
	}
	switch s.toks[i].tok {
	case token.IDENT, token.MUL, token.LBRACK, token.MAP, token.CHAN,
		token.FUNC, token.STRUCT, token.INTERFACE, token.ARROW, token.LPAREN:
		return true
	}
	return false
}

// parseType возвращает индекс токена сразу после типа, начинающегося в i.
func (s *state) parseType(i int) int {
	if i >= len(s.toks) {
		return i
	}
	switch s.toks[i].tok {
	case token.IDENT:
		i++
		if s.is(i, token.PERIOD) && s.is(i+1, token.IDENT) {
			i += 2
		}
		if s.is(i, token.LBRACK) {
			i = s.matchGroup(i) + 1
		}
		return i
	case token.MUL:
		return s.parseType(i + 1)
	case token.LBRACK:
		return s.parseType(s.matchGroup(i) + 1)
	case token.MAP:
		return s.parseType(s.matchGroup(i+1) + 1)
	case token.CHAN:
		i++
		if s.is(i, token.ARROW) {
			i++
		}
		return s.parseType(i)
	case token.ARROW:
		return s.parseType(i + 2)
	case token.FUNC:
		k := s.matchGroup(i+1) + 1
		if s.isQ(k) {
			k++
		}
		if s.is(k, token.LPAREN) {
			return s.matchGroup(k) + 1
		}
		if s.startsType(k) {
			return s.parseType(k)
		}
		return k
	case token.STRUCT, token.INTERFACE:
		return s.matchGroup(i+1) + 1
	case token.LPAREN:
		return s.matchGroup(i) + 1
	}
	return i + 1
}

func (s *state) emitRange(a, b int) {
	for i := a; i < b; {
		if s.toks[i].tok == token.FUNC {
			i = s.funcHeader(i, true)
			continue
		}
		if s.toks[i].tok == token.IDENT && strings.HasPrefix(s.toks[i].text, "__qgo") {
			s.errorf(i, "identifier %s is reserved by qgo", s.toks[i].text)
		}
		s.emit(i)
		i++
	}
}

func (s *state) rangeText(a, b int) string {
	var sb strings.Builder
	for i := a; i < b; i++ {
		if i > a && s.toks[i].off > s.toks[i-1].end {
			sb.WriteString(string(s.src[s.toks[i-1].end:s.toks[i].off]))
		}
		sb.WriteString(s.toks[i].text)
	}
	return sb.String()
}

// parseResults разбирает список результатов, начинающийся в resStart:
// T, (A, B) или ничего. Возвращает типы и индекс после списка.
func (s *state) parseResults(resStart int, try bool) (types []string, resEnd int) {
	resEnd = resStart
	switch {
	case s.is(resStart, token.LPAREN):
		resEnd = s.matchGroup(resStart) + 1
		a, d := resStart+1, 0
		var ranges [][2]int
		for k := resStart + 1; k < resEnd-1; k++ {
			switch s.toks[k].tok {
			case token.LPAREN, token.LBRACK, token.LBRACE:
				d++
			case token.RPAREN, token.RBRACK, token.RBRACE:
				d--
			case token.COMMA:
				if d == 0 {
					ranges = append(ranges, [2]int{a, k})
					a = k + 1
				}
			}
		}
		if a < resEnd-1 {
			ranges = append(ranges, [2]int{a, resEnd - 1})
		}
		for _, r := range ranges {
			if try && r[1]-r[0] >= 2 && s.toks[r[0]].tok == token.IDENT &&
				!s.is(r[0]+1, token.PERIOD) && !s.is(r[0]+1, token.LBRACK) {
				s.errorf(r[0], "named results are not supported in ? functions (the error result is implicit)")
			}
			types = append(types, s.rangeText(r[0], r[1]))
		}
	case s.startsType(resStart):
		resEnd = s.parseType(resStart)
		types = []string{s.rangeText(resStart, resEnd)}
	}
	return types, resEnd
}

func resultList(types []string) string {
	switch len(types) {
	case 0:
		return "error"
	default:
		return "(" + strings.Join(append(append([]string{}, types...), "error"), ", ") + ")"
	}
}

// funcHeader обрабатывает `func ...` начиная с i. Если у функции есть тело,
// открывает его фрейм. Возвращает индекс следующего необработанного токена.
// typeOnly: мы внутри другой сигнатуры, значит это тип и тела быть не может.
func (s *state) funcHeader(i int, typeOnly bool) int {
	j := i + 1
	name := ""
	method := false
	var paramsEnd int

	switch {
	case s.is(j, token.LPAREN):
		g := s.matchGroup(j)
		if s.is(g+1, token.IDENT) && s.is(g+2, token.LPAREN) {
			method = true
			name = s.toks[g+1].text
			paramsEnd = s.matchGroup(g + 2)
		} else {
			paramsEnd = g
		}
	case s.is(j, token.IDENT):
		name = s.toks[j].text
		j++
		if s.is(j, token.LBRACK) {
			j = s.matchGroup(j) + 1
		}
		if !s.is(j, token.LPAREN) {
			s.emit(i)
			return i + 1
		}
		paramsEnd = s.matchGroup(j)
	default:
		s.emit(i)
		return i + 1
	}

	q := paramsEnd + 1
	try := s.isQ(q)
	resStart := q
	if try {
		resStart = q + 1
	}

	if !try {
		_, resEnd := s.parseResults(resStart, false)
		hasBody := !typeOnly && s.is(resEnd, token.LBRACE)
		s.emit(i)
		s.emitRange(i+1, resEnd)
		if hasBody {
			s.emit(resEnd)
			s.frames = append(s.frames, &frame{retDepth: -1, bodyDepth: s.depth + 1})
			s.openBrace(kindFunc)
			return resEnd + 1
		}
		return resEnd
	}

	s.changed = true
	types, resEnd := s.parseResults(resStart, true)
	hasBody := !typeOnly && s.is(resEnd, token.LBRACE)
	s.emit(i)
	s.emitRange(i+1, q)
	s.skip(q)
	if resEnd > resStart {
		s.skip(resEnd - 1)
	}

	panicMode := hasBody && !method && (name == "main" || name == "init") && len(types) == 0
	if !panicMode {
		s.emitSynth(" ", resultList(types), s.toks[q].off)
	}
	if !hasBody {
		return resEnd
	}
	s.emit(resEnd)
	f := &frame{try: true, panicMode: panicMode, results: types, retDepth: -1, bodyDepth: s.depth + 1,
		openIdx: len(s.out) - 1}
	if fi, ok := s.opts.Funcs[s.toks[resEnd].off]; ok {
		f.zeroKinds, f.terminating = fi.Zeros, fi.Terminating
	}
	if s.bp != nil {
		s.scanBody(f, resEnd, s.matchGroup(resEnd))
		// параметры тоже объявляют имена (func f(log *slog.Logger)?)
		for k := s.tokMatchBack(paramsEnd) + 1; k > 0 && k < paramsEnd; k++ {
			if s.toks[k].tok == token.IDENT && !s.is(k+1, token.PERIOD) && !s.is(k-1, token.PERIOD) {
				f.declared[s.toks[k].text] = true
			}
		}
	}
	s.frames = append(s.frames, f)
	s.openBrace(kindFunc)
	return resEnd + 1
}

// scanBody (backport) собирает идентификаторы тела функции, чтобы новые имена
// не конфликтовали с пользовательскими, и проверяет, объявляет ли пользователь err сам.
func (s *state) scanBody(f *frame, a, b int) {
	f.used = map[string]bool{}
	f.declared = map[string]bool{}
	for k := a; k < b; k++ {
		t := s.toks[k]
		if t.tok != token.IDENT {
			continue
		}
		f.used[t.text] = true
		if s.is(k+1, token.DEFINE) || s.is(k-1, token.VAR) || (s.is(k+1, token.COMMA) && s.defineAhead(k)) {
			f.declared[t.text] = true
		}
		if t.text == s.bp.ErrName {
			if s.is(k+1, token.DEFINE) || s.is(k+1, token.ASSIGN) || s.is(k-1, token.VAR) ||
				(s.is(k+1, token.COMMA) && (s.is(k+3, token.DEFINE) || s.is(k+3, token.ASSIGN))) ||
				(s.is(k-1, token.COMMA) && (s.is(k+1, token.DEFINE) || s.is(k+1, token.ASSIGN))) {
				f.errConflict = true
			}
		}
	}
	for _, r := range f.results {
		f.used[strings.TrimSpace(r)] = true
	}
}

// tokMatchBack: индекс открывающей скобки (по токенам) для закрывающей в k.
func (s *state) tokMatchBack(k int) int {
	d := 0
	for ; k >= 0; k-- {
		switch s.toks[k].tok {
		case token.RPAREN, token.RBRACK, token.RBRACE:
			d++
		case token.LPAREN, token.LBRACK, token.LBRACE:
			d--
		}
		if d == 0 {
			return k
		}
	}
	return -1
}

// defineAhead: от токена k до конца оператора есть `:=` (список a, b := ...).
func (s *state) defineAhead(k int) bool {
	for ; k < len(s.toks); k++ {
		switch s.toks[k].tok {
		case token.DEFINE:
			return true
		case token.IDENT, token.COMMA:
			continue
		}
		return false
	}
	return false
}

// interfaceMethod: `M(args)? T` внутри interface{...}.
func (s *state) interfaceMethod(i int) int {
	if !s.is(i-1, token.RPAREN) {
		s.errorf(i, "unexpected ? in type declaration")
		s.skip(i)
		return i + 1
	}
	s.changed = true
	types, resEnd := s.parseResults(i+1, true)
	s.skip(i)
	if resEnd > i+1 {
		s.skip(resEnd - 1)
	}
	s.emitSynth(" ", resultList(types), s.toks[i].off)
	return resEnd
}
