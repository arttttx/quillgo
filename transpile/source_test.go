package transpile

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pretty(t *testing.T, src string) string {
	t.Helper()
	r, err := Source([]byte(src), Options{Pretty: true})
	if err != nil {
		t.Fatalf("transpile: %v\n%s", err, src)
	}
	return string(r.Code)
}

// TestShapes — точечные проверки формы сгенерированного кода (без типов).
func TestShapes(t *testing.T) {
	cases := []struct {
		name, src string
		want      []string
	}{
		{"signature single", "package p\nfunc f()? int { return 1 }",
			[]string{"func f() (int, error)", "return 1, nil"}},
		{"signature multi", "package p\nfunc f()? (string, *int) { return \"\", nil }",
			[]string{"func f() (string, *int, error)", `return "", nil, nil`}},
		{"signature none", "package p\nfunc f()? {}",
			[]string{"func f() error", "return nil"}},
		{"func type", "package p\ntype H func(int)? string",
			[]string{"type H func(int) (string, error)"}},
		{"func type no result", "package p\ntype H func(int)?",
			[]string{"type H func(int) error"}},
		{"interface method", "package p\ntype S interface {\n\tGet(id int)? string\n\tPut()?\n}",
			[]string{"Get(id int) (string, error)", "Put() error"}},
		{"main panics", "package main\nimport \"os\"\nfunc main()? { os.Remove(\"x\")? }",
			[]string{"func main() {", "panic(__qgoErr0)"}},
		{"method main not panic", "package p\nimport \"os\"\ntype T struct{}\nfunc (T) main()? { os.Remove(\"x\")? }",
			[]string{"func (T) main() error", "return __qgoErr0"}},
		{"zero values", "package p\ntype P struct{}\nfunc f()? (int, string, bool, *P, []int, map[int]int, P, error, any, chan int, func(), [2]int) {\n\tg()?\n\treturn 1, \"\", true, nil, nil, nil, P{}, nil, nil, nil, nil, [2]int{}\n}\nfunc g() error { return nil }",
			[]string{`return 0, "", false, nil, nil, nil, *new(P), nil, nil, nil, nil, *new([2]int), __qgoErr0`}},
		{"full tuple untouched", "package p\nimport \"errors\"\nfunc f()? int { return 0, errors.New(\"x\") }",
			[]string{`return 0, errors.New("x") }`}},
		{"bare return", "package p\nfunc f()? { return }",
			[]string{"return nil"}},
		{"message handler", "package p\nimport \"os\"\nfunc f()? { os.Remove(\"x\")? \"ctx\" }",
			[]string{`__qgoFmt.Errorf("%s: %w", "ctx", __qgoErr0)`, `__qgoFmt "fmt"`}},
		{"match", "package p\nimport \"os\"\nfunc f()? {\n\tos.Remove(\"x\")? {\n\t\tos.ErrNotExist:\n\t\t\treturn nil\n\t}\n}",
			[]string{"__qgoErrors.Is(err, os.ErrNotExist)", "default:", `__qgoErrors "errors"`}},
		{"literal brace in header", "package p\nfunc g() ([]int, error) { return nil, nil }\nfunc f()? {\n\tfor _, x := range []int{1, 2} {\n\t\t_ = x\n\t\tg()?\n\t}\n}",
			[]string{"for _, x := range []int{1, 2} {"}},
		{"explicit semicolon header", "package p\nfunc g() (int, error) { return 0, nil }\nfunc f(m map[int]int)? {\n\tif _, ok := m[1]; ok {\n\t\tg()?\n\t}\n}",
			[]string{"if _, ok := m[1]; ok {"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := pretty(t, c.src)
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("want %q in:\n%s", w, out)
				}
			}
		})
	}
}

// TestTrailingComments: синтетический код не должен попадать в строчный комментарий.
func TestTrailingComments(t *testing.T) {
	cases := map[string]string{
		"return with comment":           "package p\nfunc f()? int {\n\treturn 1 // one\n}\n",
		"implicit return after comment": "package p\nimport \"os\"\nfunc f()? {\n\tos.Remove(\"x\")? // last\n}\n",
		"bare return with comment":      "package p\nfunc f()? {\n\treturn // done\n}\n",
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			r, err := Source([]byte(src), Options{LineDirective: true})
			if err != nil {
				t.Fatal(err)
			}
			code := string(r.Code)
			for _, l := range strings.Split(code, "\n") {
				if i := strings.Index(l, "//"); i >= 0 && !strings.HasPrefix(strings.TrimSpace(l), "//") {
					if c := l[i:]; strings.Contains(c, "nil") || strings.Contains(c, "return") {
						t.Errorf("synthetic code swallowed by comment: %q", l)
					}
				}
			}
		})
	}
}

// TestNoInternalErrors: некорректный ввод даёт диагностику, а не панику
// и не "internal error" (сгенерированный код, который не парсится).
func TestNoInternalErrors(t *testing.T) {
	for _, src := range []string{
		"package p\nfunc f()? { return? }",
		"package p\nfunc f()? int { x return? }",
		"package p\nfunc f()? int { {0 return? } }",
		"package p\nfunc f()? { ? }",
		"package p\nfunc f()? { x := ? }",
		"package p\nfunc f()? { g(?) }",
		"package p\nfunc f()? { g()? { } }",
		"package p\nfunc f()? { g()? \"a\" \"b\" }",
	} {
		t.Run(src, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("panic: %v", r)
				}
			}()
			_, err := Source([]byte(src), Options{})
			if err != nil && strings.Contains(err.Error(), "internal error") {
				t.Errorf("internal error instead of a diagnostic: %v", err)
			}
		})
	}
}

func TestPlainGoUnchanged(t *testing.T) {
	src := "package p\n\n// what? f()?\nfunc f() (int, error) { s := \"?\"; _ = s; return 0, nil }\n"
	r, err := Source([]byte(src), Options{})
	if err != nil || r.Changed || string(r.Code) != src {
		t.Fatalf("plain Go must pass through: changed=%v err=%v", r != nil && r.Changed, err)
	}
}

func TestLinesPreserved(t *testing.T) {
	src := "package p\nimport \"os\"\nfunc f()? int {\n\tos.Remove(\"x\")?\n\tv := g(\n\t\t1,\n\t)?\n\tos.Remove(\"y\")? {\n\t\tos.ErrNotExist:\n\t}\n\treturn v\n}\nfunc g(int) (int, error) { return 0, nil }\n"
	r, err := Source([]byte(src), Options{Filename: "/x/a.qgo", LineDirective: true})
	if err != nil {
		t.Fatal(err)
	}
	code := string(r.Code)
	body := code[strings.Index(code, "//line"):]
	body = body[strings.Index(body, "\n")+1:]
	if got, want := strings.Count(body, "\n"), strings.Count(src, "\n"); got != want {
		t.Fatalf("line count changed: %d != %d\n%s", got, want, code)
	}
}

// TestPositionMapping: позиции пользовательских идентификаторов в
// сгенерированном коде (с учётом //line и /*line*/) совпадают с исходником.
func TestPositionMapping(t *testing.T) {
	src := `package p

import "os"

func g(a, b int) (int, error) { return a, nil }

func f(alpha, beta int)? int {
	x := g(alpha, beta)?
	if y := g(x, beta)? + g(alpha, x)?; y > 0 {
		return y
	}
	os.Remove("z")? "ctx"
	return g(x, alpha)?
}
`
	name := filepath.Join(t.TempDir(), "m.qgo")
	r, err := Source([]byte(src), Options{Filename: name, LineDirective: true})
	if err != nil {
		t.Fatal(err)
	}
	// ожидаемые позиции всех вхождений идентификаторов в исходнике
	want := map[string][]token.Position{}
	for li, l := range strings.Split(src, "\n") {
		for _, id := range []string{"alpha", "beta", "x", "y"} {
			for off := 0; ; {
				i := strings.Index(l[off:], id)
				if i < 0 {
					break
				}
				i += off
				before := i == 0 || !isIdentByte(l[i-1])
				after := i+len(id) >= len(l) || !isIdentByte(l[i+len(id)])
				if before && after {
					want[id] = append(want[id], token.Position{Line: li + 1, Column: i + 1})
				}
				off = i + len(id)
			}
		}
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name+".go", r.Code, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]token.Position{}
	ast.Inspect(f, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok {
			switch id.Name {
			case "alpha", "beta", "x", "y":
				p := fset.Position(id.Pos())
				if p.Filename != name {
					t.Errorf("%s at %s: filename %q, want %q", id.Name, p, p.Filename, name)
				}
				got[id.Name] = append(got[id.Name], token.Position{Line: p.Line, Column: p.Column})
			}
		}
		return true
	})
	for id, ws := range want {
		gs := map[token.Position]bool{}
		for _, g := range got[id] {
			gs[g] = true
		}
		for _, w := range ws {
			if !gs[w] {
				t.Errorf("%s: position %d:%d not mapped (got %v)", id, w.Line, w.Column, got[id])
			}
		}
	}
}

func TestGeneratedName(t *testing.T) {
	cases := map[string]string{
		"/a/main.qgo":            "/a/main.qgo.go",
		"/a/my_handler.qgo":      "/a/my_handler.qgo.go",
		"/a/foo_test.qgo":        "/a/foo_qgo_test.go",
		"/a/sys_linux.qgo":       "/a/sys_qgo_linux.go",
		"/a/sys_linux_amd64.qgo": "/a/sys_qgo_linux_amd64.go",
		"/a/x_windows_test.qgo":  "/a/x_qgo_windows_test.go",
		"/a/linux.qgo":           "/a/linux.qgo.go",
	}
	for in, want := range cases {
		if got := GeneratedName(in); got != want {
			t.Errorf("GeneratedName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMatchFile(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"plain.qgo":                        "package p\n",
		"ignored.qgo":                      "//go:build ignore\n\npackage p\n",
		"tagged.qgo":                       "//go:build mytag\n\npackage p\n",
		"x_plan9.qgo":                      "package p\n",
		"x_test.qgo":                       "package p\n",
		"y_" + build.Default.GOOS + ".qgo": "package p\n",
	}
	for n, c := range files {
		os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644)
	}
	ctx := build.Default
	want := map[string]bool{"plain.qgo": true, "ignored.qgo": false, "tagged.qgo": false,
		"x_plan9.qgo": build.Default.GOOS == "plan9", "x_test.qgo": true, "y_" + build.Default.GOOS + ".qgo": true}
	for n, w := range want {
		if got := MatchFile(&ctx, filepath.Join(dir, n)); got != w {
			t.Errorf("MatchFile(%s) = %v, want %v", n, got, w)
		}
	}
	ctx.BuildTags = []string{"mytag"}
	if !MatchFile(&ctx, filepath.Join(dir, "tagged.qgo")) {
		t.Error("tagged.qgo should match with -tags mytag")
	}
}

func TestImports(t *testing.T) {
	got := Imports([]File{{Name: "a.qgo", Src: []byte("package p\nimport (\n\t\"os\"\n\tx \"net/http\"\n)\nfunc f()? { os.Remove(\"\")? }\n")}})
	set := map[string]bool{}
	for _, p := range got {
		set[p] = true
	}
	for _, w := range []string{"errors", "fmt", "net/http", "os"} {
		if !set[w] {
			t.Errorf("Imports = %v, missing %s", got, w)
		}
	}
}

func TestIsGenerated(t *testing.T) {
	r, _ := Source([]byte("package p\nfunc f()? {}\n"), Options{})
	if !IsGenerated(r.Code) || IsGenerated([]byte("package p\n")) {
		t.Error("IsGenerated mismatch")
	}
}

// FuzzSource: транспайлер не паникует; без `?` вход не меняется;
// успешный результат всегда парсится.
func FuzzSource(f *testing.F) {
	seeds, _ := filepath.Glob("testdata/*/*/main.qgo")
	for _, s := range seeds {
		b, _ := os.ReadFile(s)
		f.Add(b)
	}
	f.Add([]byte("package p\nfunc f()? { g()? }"))
	f.Add([]byte("package p\nfunc f()? int { return g()?.h()?[i()?] }"))
	f.Add([]byte("package p\nfunc f()? { x := T{a: b()?, c: {d()?}} }"))
	f.Add([]byte("?"))
	f.Add([]byte("package p\nfunc f()? { ? }"))
	f.Fuzz(func(t *testing.T, src []byte) {
		r, err := Source(src, Options{Filename: "/f/x.qgo", LineDirective: true})
		if err != nil {
			return
		}
		if !strings.Contains(string(src), "?") && r.Changed {
			t.Fatalf("input without ? reported as changed")
		}
		if r.Changed {
			if _, err := parser.ParseFile(token.NewFileSet(), "x.go", r.Code, 0); err != nil {
				t.Fatalf("output does not parse: %v", err)
			}
		}
	})
}
