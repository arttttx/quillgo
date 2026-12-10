package transpile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

// Style описывает, как `qgo backport` записывает обработку ошибок в обычном Go.
//
// Свой стиль задаётся JSON-файлом (.qgo-style.json в каталоге модуля или
// `qgo backport -style=path.json`). Поле extends указывает базовый стиль,
// остальные поля переопределяют только указанные значения:
//
//	{"extends": "elegant", "blankAfter": false, "errName": "e"}
type Style struct {
	Name    string `json:"name,omitempty"`
	Extends string `json:"extends,omitempty"`

	// ErrName — имя переменной ошибки.
	ErrName string `json:"errName"`
	// InlineIf: вызов, возвращающий только error, записывается как
	// `if err := f(); err != nil {`. Иначе `err := f()` и отдельный `if`.
	InlineIf bool `json:"inlineIf"`
	// AttachIf: строка со значением и ошибкой стоит вплотную к `if err != nil`.
	// false — между ними пустая строка.
	AttachIf bool `json:"attachIf"`
	// BlankBefore — пустая строка перед блоком обработки (если он не первый в блоке).
	BlankBefore bool `json:"blankBefore"`
	// BlankAfter — пустая строка после блока обработки (если за ним есть код).
	BlankAfter bool `json:"blankAfter"`
	// WrapFormat — формат для `f()? "msg"`; %s — сообщение, %w — ошибка.
	WrapFormat string `json:"wrapFormat"`
	// SentinelFormat — формат для `f()? ErrX`; первый %w — sentinel, второй — ошибка.
	SentinelFormat string `json:"sentinelFormat"`
	// ReturnDirect: `return f()?` записывается как `return f()`. Короче, но при
	// ошибке возвращаются значения вызываемой функции, а не нулевые.
	ReturnDirect bool `json:"returnDirect"`
	// GenericZero — нулевое значение параметра типа: "var" (var zero T) или "new" (*new(T)).
	GenericZero string `json:"genericZero"`
	// MainHandler — что делать с ошибкой в main()?: "panic" или "log.Fatal".
	MainHandler string `json:"mainHandler"`
}

// BuiltinStyles — встроенные стили backport.
var BuiltinStyles = map[string]Style{
	"elegant": {
		Name: "elegant", ErrName: "err", InlineIf: true, AttachIf: true,
		BlankBefore: false, BlankAfter: true,
		WrapFormat: "%s: %w", SentinelFormat: "%w: %w",
		GenericZero: "var", MainHandler: "panic",
	},
	"compact": {
		Name: "compact", ErrName: "err", InlineIf: true, AttachIf: true,
		WrapFormat: "%s: %w", SentinelFormat: "%w: %w",
		GenericZero: "var", MainHandler: "panic",
	},
	"classic": {
		Name: "classic", ErrName: "err", InlineIf: false, AttachIf: true,
		BlankBefore: true, BlankAfter: true,
		WrapFormat: "%s: %w", SentinelFormat: "%w: %w",
		GenericZero: "var", MainHandler: "log.Fatal",
	},
}

// DefaultStyle — стиль по умолчанию.
const DefaultStyle = "elegant"

// StyleNames — имена встроенных стилей.
func StyleNames() []string {
	var out []string
	for n := range BuiltinStyles {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// LoadStyle возвращает встроенный стиль по имени или загружает JSON-файл.
func LoadStyle(nameOrPath string) (Style, error) {
	if nameOrPath == "" {
		nameOrPath = DefaultStyle
	}
	if st, ok := BuiltinStyles[nameOrPath]; ok {
		return st, nil
	}
	data, err := os.ReadFile(nameOrPath)
	if err != nil {
		return Style{}, fmt.Errorf("unknown style %q (built-in: %s)", nameOrPath, strings.Join(StyleNames(), ", "))
	}
	return ParseStyle(data, filepath.Dir(nameOrPath))
}

// ParseStyle разбирает JSON стиля, применяя extends (по умолчанию elegant).
func ParseStyle(data []byte, dir string) (Style, error) {
	var head struct{ Extends string }
	if err := json.Unmarshal(data, &head); err != nil {
		return Style{}, fmt.Errorf("style: %w", err)
	}
	base := head.Extends
	if base == "" {
		base = DefaultStyle
	}
	if _, ok := BuiltinStyles[base]; !ok && dir != "" && !filepath.IsAbs(base) {
		base = filepath.Join(dir, base)
	}
	st, err := LoadStyle(base)
	if err != nil {
		return Style{}, err
	}
	st.Name = ""
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		return Style{}, fmt.Errorf("style: %w", err)
	}
	return st, st.validate()
}

func (st Style) validate() error {
	if !isIdent(st.ErrName) {
		return fmt.Errorf("style: errName %q is not a valid identifier", st.ErrName)
	}
	if strings.Count(st.WrapFormat, "%s") != 1 || strings.Count(st.WrapFormat, "%w") != 1 {
		return fmt.Errorf("style: wrapFormat must contain one %%s and one %%w, got %q", st.WrapFormat)
	}
	if strings.Count(st.SentinelFormat, "%w") != 2 {
		return fmt.Errorf("style: sentinelFormat must contain two %%w, got %q", st.SentinelFormat)
	}
	switch st.GenericZero {
	case "var", "new":
	default:
		return fmt.Errorf("style: genericZero must be \"var\" or \"new\", got %q", st.GenericZero)
	}
	switch st.MainHandler {
	case "panic", "log.Fatal":
	default:
		return fmt.Errorf("style: mainHandler must be \"panic\" or \"log.Fatal\", got %q", st.MainHandler)
	}
	return nil
}

// JSON — стиль в виде JSON (для `qgo backport -styles`).
func (st Style) JSON() string {
	b, _ := json.MarshalIndent(st, "", "  ")
	return string(b)
}

// ---------------------------------------------------------------- имена

var predeclared = map[string]bool{}

func init() {
	for _, n := range strings.Fields(`any bool byte comparable complex64 complex128 error float32 float64
int int8 int16 int32 int64 rune string uint uint8 uint16 uint32 uint64 uintptr
true false iota nil append cap clear close complex copy delete imag len make max min new panic print println real recover`) {
		predeclared[n] = true
	}
}

// niceName выводит имя переменной из операнда: strconv.Atoi(s) -> atoi,
// db.GetUser(id) -> user, NewClient() -> client, os.ReadFile(p) -> readFile.
func niceName(op string) string {
	call := op
	if i := strings.IndexByte(call, '('); i >= 0 {
		call = call[:i]
	}
	if i := strings.LastIndexByte(call, '.'); i >= 0 {
		call = call[i+1:]
	}
	if i := strings.IndexByte(call, '['); i >= 0 {
		call = call[:i]
	}
	if !isIdent(call) {
		return "v"
	}
	for _, p := range []string{"Get", "New", "Must", "Load", "Fetch", "Find", "Lookup"} {
		if rest, ok := strings.CutPrefix(call, p); ok && rest != "" && unicode.IsUpper(rune(rest[0])) {
			call = rest
			break
		}
	}
	r := []rune(call)
	// ID -> id, HTTPClient -> httpClient
	k := 0
	for k < len(r) && unicode.IsUpper(r[k]) {
		k++
	}
	switch {
	case k == len(r):
		k = len(r)
	case k > 1:
		k--
	}
	for i := 0; i < k; i++ {
		r[i] = unicode.ToLower(r[i])
	}
	name := string(r)
	if !isIdent(name) || predeclared[name] || name == "err" {
		return "v"
	}
	return name
}
