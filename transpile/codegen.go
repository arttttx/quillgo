package transpile

import (
	"bytes"
	"fmt"
	"go/token"
	"strconv"
	"strings"
)

// ---------------------------------------------------------------- имена и раскладка

// pkgName — имя пакета в генерируемом коде: в режиме компиляции — алиасы
// транспайлера, в backport — имя из импортов файла (или стандартное).
func (s *state) pkgName(path string) string {
	switch path {
	case "errors":
		s.needErrors = true
	case "fmt":
		s.needFmt = true
	case "log":
		s.needLog = true
	}
	if s.bp == nil {
		if path == "errors" {
			return errorsPkg
		}
		return fmtPkg
	}
	name := path
	if n, ok := s.imported[path]; ok {
		name = n
	}
	// имя пакета перекрыто идентификатором функции (например, log := slog.New(...)):
	// импортируем пакет ещё раз под алиасом
	if f := s.top(); f != nil && f.declared[name] {
		alias := "std" + path
		for f.used[alias] {
			alias += "_"
		}
		if s.aliases == nil {
			s.aliases = map[string]string{}
		}
		s.aliases[path] = alias
		return alias
	}
	return name
}

func (s *state) errExpr(h handler, e string) string {
	switch h.kind {
	case "msg":
		fmtName := s.pkgName("fmt")
		if s.bp != nil {
			if msg, err := strconv.Unquote(h.text); err == nil && strings.HasPrefix(h.text, `"`) && !strings.Contains(msg, "%") {
				format := strings.Replace(s.bp.WrapFormat, "%s", msg, 1)
				return fmt.Sprintf("%s.Errorf(%s, %s)", fmtName, strconv.Quote(format), e)
			}
			return fmt.Sprintf("%s.Errorf(%s, %s, %s)", fmtName, strconv.Quote(s.bp.WrapFormat), h.text, e)
		}
		return fmt.Sprintf(`%s.Errorf("%%s: %%w", %s, %s)`, fmtName, h.text, e)
	case "wrap":
		fmtName := s.pkgName("fmt")
		format := `"%w: %w"`
		if s.bp != nil {
			format = strconv.Quote(s.bp.SentinelFormat)
		}
		return fmt.Sprintf(`%s.Errorf(%s, %s, %s)`, fmtName, format, h.text, e)
	}
	return e
}

var zeroBasic = map[string]string{
	"string": `""`, "bool": "false", "error": "nil", "any": "nil",
	"int": "0", "int8": "0", "int16": "0", "int32": "0", "int64": "0",
	"uint": "0", "uint8": "0", "uint16": "0", "uint32": "0", "uint64": "0", "uintptr": "0",
	"float32": "0", "float64": "0", "complex64": "0", "complex128": "0", "byte": "0", "rune": "0",
}

// zeroValue — выражение нулевого значения по тексту типа (без знания типов).
func zeroValue(t string) string {
	t = strings.TrimSpace(t)
	if z, ok := zeroBasic[t]; ok {
		return z
	}
	kw := func(w string) bool {
		return strings.HasPrefix(t, w) && (len(t) == len(w) || !isIdentByte(t[len(w)]))
	}
	if strings.HasPrefix(t, "*") || strings.HasPrefix(t, "[]") || strings.HasPrefix(t, "<-") ||
		kw("map") || kw("chan") || kw("func") || kw("interface") {
		return "nil"
	}
	return "*new(" + t + ")"
}

// zero — нулевое значение k-го результата функции. Если пакетный проход
// сообщил вид типа (Options.Funcs), выражение будет естественным: 0, "", nil, T{}.
func (s *state) zero(f *frame, k int) string {
	t := strings.TrimSpace(f.results[k])
	kind := ""
	if k < len(f.zeroKinds) {
		kind = f.zeroKinds[k]
	}
	switch kind {
	case "0", `""`, "false", "nil":
		return kind
	case "{}":
		return t + "{}"
	case "alias{}":
		return s.zeroAlias(t) + "{}"
	case "var":
		if s.bp != nil && s.bp.GenericZero == "var" {
			return s.zeroVar(f, t)
		}
		return "*new(" + t + ")"
	}
	return zeroValue(t)
}

// zeroAlias — псевдоним уровня пакета для типа результата, имя которого
// перекрыто внутри функции (см. shadowedResult). Объявляется в конце файла.
func (s *state) zeroAlias(t string) string {
	for _, a := range s.zeroAliases {
		if a[1] == t {
			return a[0]
		}
	}
	var name string
	if s.bp == nil {
		name = fmt.Sprintf("__qgoZT%d", len(s.zeroAliases))
	} else {
		// backport: читаемое имя, не занятое в файле
		used := map[string]bool{}
		for _, tk := range s.toks {
			if tk.tok == token.IDENT {
				used[tk.text] = true
			}
		}
		for _, a := range s.zeroAliases {
			used[a[0]] = true
		}
		for i := 0; ; i++ {
			name = "zeroValueType"
			if i > 0 {
				name += strconv.Itoa(i + 1)
			}
			if !used[name] {
				break
			}
		}
	}
	s.zeroAliases = append(s.zeroAliases, [2]string{name, t})
	s.changed = true
	return name
}

// zeroVar — имя переменной `var zero T` (объявляется в начале тела функции).
func (s *state) zeroVar(f *frame, t string) string {
	for _, zv := range f.zeroVars {
		if zv[1] == t {
			return zv[0]
		}
	}
	name := "zero"
	if len(f.zeroVars) > 0 {
		name = "zero" + strings.Map(func(r rune) rune {
			if isIdentByte(byte(r)) && r < 0x80 {
				return r
			}
			return -1
		}, t)
	}
	name = s.uniq(f, name)
	f.zeroVars = append(f.zeroVars, [2]string{name, t})
	return name
}

func isIdentByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
}

// onErr — код ветки ошибки: `? or` возвращает заданные значения, иначе нулевые.
func (s *state) onErr(f *frame, h handler, errExpr string) string {
	if h.or != "" && !f.panicMode {
		return "return " + h.or + ", " + errExpr
	}
	return s.propagate(f, errExpr)
}

func (s *state) propagate(f *frame, errExpr string) string {
	if f.panicMode {
		if s.bp != nil && s.bp.MainHandler == "log.Fatal" {
			return s.pkgName("log") + ".Fatal(" + errExpr + ")"
		}
		return "panic(" + errExpr + ")"
	}
	vals := make([]string, 0, len(f.results)+1)
	for k := range f.results {
		vals = append(vals, s.zero(f, k))
	}
	return "return " + strings.Join(append(vals, errExpr), ", ")
}

// uniq возвращает имя, не занятое в функции.
func (s *state) uniq(f *frame, base string) string {
	if f.used == nil {
		f.used = map[string]bool{}
	}
	name := base
	for n := 2; f.used[name] || goKeywords[name]; n++ {
		name = fmt.Sprintf("%s%d", base, n)
	}
	f.used[name] = true
	return name
}

// errName — имя переменной ошибки для `?`. scoped: переменная живёт только
// в if-init (тогда имя err безопасно всегда).
func (s *state) errName(f *frame, id int, scoped bool, opText string) string {
	if s.bp == nil {
		return fmt.Sprintf("__qgoErr%d", id)
	}
	if scoped || !f.errConflict {
		return s.bp.ErrName
	}
	// пользователь сам объявляет err в этой функции: не трогаем его переменную
	base := niceName(opText)
	if base == "v" {
		base = "call"
	}
	return s.uniq(f, base+"Err")
}

// valName — имя временной переменной для значения операнда.
func (s *state) valName(f *frame, id, k int, opText string) string {
	if s.bp == nil {
		if k < 0 {
			return fmt.Sprintf("__qgoV%d", id)
		}
		return fmt.Sprintf("__qgoV%d_%d", id, k)
	}
	return s.uniq(f, niceName(opText))
}

// declared: переменная name уже объявлена транспайлером в текущей функции
// (в текущем блоке или объемлющем).
func (s *state) declared(name string) bool {
	for k := len(s.braces) - 1; k >= 0; k-- {
		b := s.braces[k]
		if b.decl[name] {
			return true
		}
		if b.kind == kindFunc {
			break
		}
	}
	return false
}

// markDecl отмечает объявление name в ближайшем блоке операторов.
func (s *state) markDecl(name string) {
	for k := len(s.braces) - 1; k >= 0; k-- {
		b := &s.braces[k]
		if b.kind == kindLiteral || b.kind == kindType {
			continue
		}
		if b.decl == nil {
			b.decl = map[string]bool{}
		}
		b.decl[name] = true
		return
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func underscores(n int) string {
	return strings.Repeat("_, ", n)
}

// layout собирает код обработки ошибки.
//
//	pre    — операторы до if (присваивания), по одному на элемент
//	init   — init-часть if (`err := f()`) или ""
//	errVar — имя переменной ошибки
//	body   — тело if (onErr) или "" для match-блока (тело откроет вызывающий)
//	post   — оператор после if (`return v, nil`) или ""
//
// В режиме компиляции всё пишется в одну строку через `;` (строки исходника
// не сдвигаются), в backport — по строкам согласно стилю.
func (s *state) layout(pre []string, init, errVar, body, post, comment string, blankAfter bool) string {
	cond := errVar + " != nil"
	if init != "" {
		cond = init + "; " + cond
	}
	if s.bp == nil {
		var sb strings.Builder
		for _, p := range pre {
			sb.WriteString(p + "; ")
		}
		sb.WriteString("if " + cond + " {")
		if body != "" {
			sb.WriteString(" " + body + " }")
			if post != "" {
				sb.WriteString("; " + post)
			}
		}
		return sb.String()
	}
	lines := append([]string(nil), pre...)
	if len(pre) > 0 && !s.bp.AttachIf {
		lines = append(lines, "")
	}
	lines = append(lines, "if "+cond+" {")
	if comment != "" {
		lines[0] += " " + comment
	}
	if body != "" {
		lines = append(lines, body, "}")
		if post != "" {
			lines = append(lines, post)
		}
	}
	code := strings.Join(lines, "\n")
	if body != "" && blankAfter {
		code += "\n"
	}
	return code
}

// bpBlankBefore: в backport — пустая строка перед блоком (если он не первый в блоке).
func (s *state) bpBlankBefore() string {
	if s.bp == nil || !s.bp.BlankBefore || s.stmtStart == 0 {
		return ""
	}
	for k := s.stmtStart - 1; k >= 0; k-- {
		p := s.out[k]
		if p.comment || p.text == "" {
			continue
		}
		if p.text == "{" || p.text == ":" {
			return ""
		}
		return "\n"
	}
	return ""
}

// trailing возвращает однострочный комментарий сразу за обработчиком
// (на той же строке) — в backport он переносится на строку присваивания.
func (s *state) trailing(next int) (string, int) {
	if s.bp == nil || !s.is(next, token.COMMENT) {
		return "", next
	}
	t := s.toks[next]
	if !strings.HasPrefix(t.text, "//") || bytes.ContainsRune(s.src[s.toks[next-1].end:t.off], '\n') {
		return "", next
	}
	return t.text, next + 1
}

// moreCode: после оператора, заканчивающегося перед токеном k, в блоке есть ещё код.
func (s *state) moreCode(k int) bool {
	for ; k < len(s.toks); k++ {
		switch s.toks[k].tok {
		case token.SEMICOLON, token.COMMENT:
			continue
		case token.RBRACE, token.EOF, token.CASE, token.DEFAULT:
			return false
		}
		return true
	}
	return false
}
