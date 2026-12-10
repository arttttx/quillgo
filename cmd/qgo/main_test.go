package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

var qgoBin string

// buildQgo собирает бинарник qgo один раз на запуск тестов.
func buildQgo(t *testing.T) string {
	t.Helper()
	if qgoBin != "" {
		return qgoBin
	}
	dir, err := os.MkdirTemp("", "qgo-bin-")
	if err != nil {
		t.Fatal(err)
	}
	name := "qgo"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(dir, name)
	out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput()
	if err != nil {
		t.Fatalf("build qgo: %v\n%s", err, out)
	}
	qgoBin = bin
	return bin
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

type result struct {
	stdout, stderr string
	code           int
}

func execIn(t *testing.T, dir, name string, args ...string) result {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=")
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("%s %v: %v", name, args, err)
	}
	return result{so.String(), se.String(), code}
}

func mustOK(t *testing.T, r result, what string) {
	t.Helper()
	if r.code != 0 {
		t.Fatalf("%s: exit %d\nstdout:\n%s\nstderr:\n%s", what, r.code, r.stdout, r.stderr)
	}
}

var project = map[string]string{
	"go.mod": "module example.com/proj\n\ngo 1.22\n",
	"lib/lib.qgo": `package lib

import (
	"errors"
	"strconv"
)

var ErrNegative = errors.New("negative")

// Parse разбирает неотрицательное число.
func Parse(s string)? int {
	n := strconv.Atoi(s)? "parse"
	if n < 0 {
		ErrNegative?
	}
	return n
}

func Double(s string)? int {
	return Parse(s)? * 2
}
`,
	"lib/lib_test.qgo": `package lib

import "testing"

func helper(s string)? int { return Parse(s)? }

func TestParseInternal(t *testing.T) {
	if n, err := helper("21"); err != nil || n != 21 {
		t.Fatalf("got %d %v", n, err)
	}
}
`,
	"lib/x_test.qgo": `package lib_test

import (
	"errors"
	"testing"

	"example.com/proj/lib"
)

func double(s string)? int { return lib.Double(s)? }

func TestDoubleExternal(t *testing.T) {
	if n, err := double("4"); err != nil || n != 8 {
		t.Fatalf("got %d %v", n, err)
	}
	if _, err := double("-1"); !errors.Is(err, lib.ErrNegative) {
		t.Fatalf("want ErrNegative, got %v", err)
	}
}
`,
	"app/main.qgo": `package main

import (
	"fmt"
	"os"

	"example.com/proj/lib"
)

func main()? {
	for _, a := range os.Args[1:] {
		fmt.Println(a, "->", lib.Double(a)?)
	}
}
`,
	"plain/plain.go": `package plain

import "example.com/proj/lib"

// Plain — обычный Go, импортирующий qgo-пакет.
func Plain() (int, error) { return lib.Double("5") }
`,
	"plain/plain_test.go": `package plain

import "testing"

func TestPlain(t *testing.T) {
	if n, err := Plain(); err != nil || n != 10 {
		t.Fatalf("got %d %v", n, err)
	}
}
`,
}

func TestCLI(t *testing.T) {
	if testing.Short() {
		t.Skip("slow: builds qgo and a project")
	}
	bin := buildQgo(t)
	root := t.TempDir()
	writeFiles(t, root, project)

	t.Run("build", func(t *testing.T) {
		mustOK(t, execIn(t, root, bin, "build", "./..."), "qgo build")
	})
	t.Run("vet", func(t *testing.T) {
		mustOK(t, execIn(t, root, bin, "vet", "./..."), "qgo vet")
	})
	t.Run("test", func(t *testing.T) {
		r := execIn(t, root, bin, "test", "./...")
		mustOK(t, r, "qgo test")
		for _, p := range []string{"example.com/proj/lib", "example.com/proj/plain"} {
			if !strings.Contains(r.stdout, "ok  \t"+p) {
				t.Errorf("package %s not tested:\n%s", p, r.stdout)
			}
		}
	})
	t.Run("run", func(t *testing.T) {
		r := execIn(t, root, bin, "run", "./app", "3", "10")
		mustOK(t, r, "qgo run")
		if r.stdout != "3 -> 6\n10 -> 20\n" {
			t.Errorf("stdout = %q", r.stdout)
		}
		r = execIn(t, root, bin, "run", "./app", "x")
		if r.code == 0 || !strings.Contains(r.stderr, `panic: parse: strconv.Atoi: parsing "x"`) {
			t.Errorf("expected panic, got exit %d:\n%s", r.code, r.stderr)
		}
		if !strings.Contains(r.stderr, "app/main.qgo:12") {
			t.Errorf("stack trace should point at app/main.qgo:12:\n%s", r.stderr)
		}
	})
	t.Run("no generated files on disk", func(t *testing.T) {
		m, _ := filepath.Glob(filepath.Join(root, "*", "*.qgo*.go"))
		if len(m) > 0 {
			t.Errorf("build commands must not write generated files: %v", m)
		}
	})
	t.Run("check ok", func(t *testing.T) {
		mustOK(t, execIn(t, root, bin, "check", "./..."), "qgo check")
	})
	t.Run("check broken", func(t *testing.T) {
		broken := t.TempDir()
		writeFiles(t, broken, map[string]string{
			"go.mod": "module example.com/broken\n\ngo 1.22\n",
			"bad/main.qgo": `package main

import "strconv"

func main()? {
	n := strconv.Atoi("1")?
	x := strconv.Itoa(n)?
	y := 1
}
`,
		})
		r := execIn(t, broken, bin, "check", "./...")
		if r.code != 1 {
			t.Fatalf("exit %d, want 1\n%s", r.code, r.stderr)
		}
		re := regexp.MustCompile(`(?m)^\./bad/main\.qgo:8:2: declared and not used: y$`)
		if !re.MatchString(r.stderr) {
			t.Errorf("missing native diagnostic:\n%s", r.stderr)
		}
		re = regexp.MustCompile(`(?m)^\./bad/main\.qgo:7:22: \? requires an error value, but strconv\.Itoa\(n\) has type string$`)
		if !re.MatchString(r.stderr) {
			t.Errorf("missing ? diagnostic:\n%s", r.stderr)
		}
		if strings.Contains(r.stderr, "__qgo") || strings.Contains(r.stderr, ".qgo.go") {
			t.Errorf("internal details leaked:\n%s", r.stderr)
		}
		r = execIn(t, broken, bin, "build", "./...")
		if r.code == 0 {
			t.Error("qgo build must fail on errors")
		}
	})
	t.Run("gen", func(t *testing.T) {
		gen := t.TempDir()
		writeFiles(t, gen, project)
		r := execIn(t, gen, bin, "gen", "./...")
		mustOK(t, r, "qgo gen")
		for _, f := range []string{"lib/lib.qgo.go", "lib/lib_qgo_test.go", "lib/x_qgo_test.go", "app/main.qgo.go"} {
			b, err := os.ReadFile(filepath.Join(gen, f))
			if err != nil {
				t.Errorf("missing %s: %v", f, err)
				continue
			}
			if !strings.HasPrefix(string(b), "// Code generated by qgo") {
				t.Errorf("%s: no generated header", f)
			}
		}
		// после gen проект собирается обычным go
		mustOK(t, execIn(t, gen, "go", "build", "./..."), "go build after gen")
		mustOK(t, execIn(t, gen, "go", "test", "./..."), "go test after gen")
		// повторный qgo build не путается со старыми сгенерированными файлами
		mustOK(t, execIn(t, gen, bin, "build", "./..."), "qgo build after gen")
	})
}

func TestToolexec(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	bin := buildQgo(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.mod": "module example.com/te\n\ngo 1.22\n",
		"main.go": `//go:build qgo

package main

import (
	"fmt"
	"os"
	"strconv"
)

func pair(s string) (int, int, error) {
	n, err := strconv.Atoi(s)
	return n, n * 2, err
}

func calc(s string)? int {
	pair(s)? // (int, int, error) как оператор: арность из типов
	a, b := pair(s)?
	return a + b
}

func main()? {
	arg := "7"
	if len(os.Args) > 1 {
		arg = os.Args[1]
	}
	fmt.Println(calc(arg)?)
}
`,
		"plain.go": "package main\n\n// plain.go без qgo: не должен мешать\nvar _ = 1\n",
	})
	out := filepath.Join(root, "te")
	r := execIn(t, root, "go", "build", "-tags", "qgo", "-toolexec", bin, "-o", out, ".")
	mustOK(t, r, "go build -toolexec")
	r = execIn(t, root, out)
	mustOK(t, r, "run toolexec binary")
	if r.stdout != "21\n" {
		t.Errorf("stdout = %q, want 21", r.stdout)
	}
	r = execIn(t, root, out, "zz")
	if r.code == 0 || !strings.Contains(r.stderr, "main.go:27") {
		t.Errorf("panic should point at main.go:27:\n%s", r.stderr)
	}

	t.Run("version", func(t *testing.T) {
		tool := strings.TrimSpace(execIn(t, root, "go", "env", "GOTOOLDIR").stdout)
		compile := filepath.Join(tool, "compile")
		r := execIn(t, root, bin, compile, "-V=full")
		mustOK(t, r, "compile -V=full")
		if !strings.Contains(r.stdout, "qgo") || !strings.HasPrefix(r.stdout, "compile version ") {
			t.Errorf("tool id should include qgo: %q", r.stdout)
		}
	})

	t.Run("type errors", func(t *testing.T) {
		bad := t.TempDir()
		writeFiles(t, bad, map[string]string{
			"go.mod":  "module example.com/bad\n\ngo 1.22\n",
			"main.go": "//go:build qgo\n\npackage main\n\nimport \"strconv\"\n\nfunc main()? {\n\tx := strconv.Itoa(1)?\n\t_ = x\n}\n",
		})
		r := execIn(t, bad, "go", "build", "-tags", "qgo", "-toolexec", bin, ".")
		if r.code == 0 {
			t.Fatal("build should fail")
		}
		if !strings.Contains(r.stderr, "main.go:8:22: ? requires an error value") {
			t.Errorf("want native diagnostic:\n%s", r.stderr)
		}
		if strings.Contains(r.stderr, "__qgo") {
			t.Errorf("internal names leaked:\n%s", r.stderr)
		}
	})
}

// TestTransitiveQgoDeps: qgo-пакет -> обычный Go-пакет -> qgo-пакет.
// Транзитивная qgo-зависимость должна транспилироваться заранее,
// иначе go list не находит её export data.
func TestTransitiveQgoDeps(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	bin := buildQgo(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.mod":     "module trans\n\ngo 1.22\n",
		"c/c.qgo":    "package c\n\nimport \"strconv\"\n\nfunc N(s string)? int { return strconv.Atoi(s)? }\n",
		"b/b.go":     "package b\n\nimport \"trans/c\"\n\nfunc Twice(s string) (int, error) {\n\tn, err := c.N(s)\n\treturn n * 2, err\n}\n",
		"a/main.qgo": "package main\n\nimport (\n\t\"fmt\"\n\t\"trans/b\"\n)\n\nfunc main()? { fmt.Println(b.Twice(\"21\")?) }\n",
	})
	r := execIn(t, root, bin, "run", "./a")
	mustOK(t, r, "qgo run ./a")
	if strings.TrimSpace(r.stdout) != "42" {
		t.Fatalf("got %q", r.stdout)
	}
	mustOK(t, execIn(t, root, bin, "check", "./a"), "qgo check ./a")
}

// TestCLIRegressions — исправленные баги CLI (найдены на examples/bookshelf).
func TestCLIRegressions(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	bin := buildQgo(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.mod":      "module reg\n\ngo 1.22\n",
		"c/c.qgo":     "package c\n\nimport \"strconv\"\n\nfunc N(s string)? int { return strconv.Atoi(s)? }\n",
		"c/plain.qgo": "package c\n\n// файл без ?\nfunc K() int { return 1 }\n",
		"c/tagged.go": "//go:build qgo\n\npackage c\n\nimport \"strconv\"\n\nfunc M(s string)? int { return strconv.Atoi(s)? }\n",
		"a/main.qgo":  "package main\n\nimport (\n\t\"fmt\"\n\t\"reg/c\"\n)\n\nfunc main()? { fmt.Println(c.N(\"1\")?, c.M(\"2\")?, c.K()) }\n",
		// вложенный модуль с ошибкой не должен попадать в ./...
		"nested/go.mod":  "module nested\n\ngo 1.22\n",
		"nested/x/x.qgo": "package x\n\nfunc f()? { undefinedThing()? }\n",
	})
	mustOK(t, execIn(t, root, bin, "check", "./..."), "check ./... skips nested modules")

	t.Run("file without ? keeps its name in errors", func(t *testing.T) {
		os.WriteFile(filepath.Join(root, "c/bad.qgo"), []byte("package c\n\nimport \"nonexistent/x\"\n"), 0o644)
		defer os.Remove(filepath.Join(root, "c/bad.qgo"))
		r := execIn(t, root, bin, "check", "./c")
		if r.code == 0 || !strings.Contains(r.stderr, "c/bad.qgo:3:8:") || strings.Contains(r.stderr, ".qgo.go") {
			t.Fatalf("got: %s", r.stderr)
		}
	})

	t.Run("fmt -l only lists", func(t *testing.T) {
		p := filepath.Join(root, "c/ugly.qgo")
		os.WriteFile(p, []byte("package c\nfunc   U()? int { return 1 }\n"), 0o644)
		defer os.Remove(p)
		r := execIn(t, root, bin, "fmt", "-l", "./c")
		if !strings.Contains(r.stdout, "ugly.qgo") {
			t.Fatalf("not listed: %+v", r)
		}
		if b, _ := os.ReadFile(p); !strings.Contains(string(b), "func   U") {
			t.Fatal("fmt -l rewrote the file")
		}
	})

	t.Run("mod tidy keeps .qgo-only deps", func(t *testing.T) {
		// golang.org/x/... недоступен офлайн; проверяем механизм заглушек на std
		r := execIn(t, root, bin, "mod", "tidy")
		mustOK(t, r, "qgo mod tidy")
		m, _ := filepath.Glob(filepath.Join(root, "*", "zz_qgo_tidy_*"))
		if len(m) > 0 {
			t.Fatalf("stubs left behind: %v", m)
		}
	})

	t.Run("backport -w -rm multi-package with tagged .go", func(t *testing.T) {
		mustOK(t, execIn(t, root, bin, "backport", "-w", "-rm", "./a", "./c"), "backport -w -rm")
		if m, _ := filepath.Glob(filepath.Join(root, "*", "*.qgo")); len(m) != 0 {
			t.Fatalf(".qgo files left: %v", m)
		}
		b, _ := os.ReadFile(filepath.Join(root, "c/tagged.go"))
		if strings.Contains(string(b), "//go:build qgo") || strings.Contains(string(b), "?") {
			t.Fatalf("tagged file not converted:\n%s", b)
		}
		r := execIn(t, root, "go", "run", "./a")
		mustOK(t, r, "plain go run after backport")
		if strings.TrimSpace(r.stdout) != "1 2 1" {
			t.Fatalf("got %q", r.stdout)
		}
	})
}

// TestPort: qgo port -w -rm переводит обычный Go-модуль; результат собирается
// и проходит тесты; повторный port ничего не меняет.
func TestPort(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	bin := buildQgo(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.mod":          "module portme\n\ngo 1.22\n",
		"lib/lib.go":      "package lib\n\nimport (\n\t\"fmt\"\n\t\"strconv\"\n)\n\nfunc Double(s string) (int, error) {\n\tn, err := strconv.Atoi(s)\n\tif err != nil {\n\t\treturn 0, fmt.Errorf(\"parse: %w\", err)\n\t}\n\treturn n * 2, nil\n}\n",
		"lib/lib_test.go": "package lib\n\nimport \"testing\"\n\nfunc TestDouble(t *testing.T) {\n\tn, err := Double(\"21\")\n\tif err != nil || n != 42 {\n\t\tt.Fatal(n, err)\n\t}\n\tif _, err := Double(\"x\"); err == nil || err.Error() != `parse: strconv.Atoi: parsing \"x\": invalid syntax` {\n\t\tt.Fatal(err)\n\t}\n}\n",
		"main.go":         "package main\n\nimport (\n\t\"fmt\"\n\t\"portme/lib\"\n)\n\nfunc main() {\n\tn, err := lib.Double(\"4\")\n\tif err != nil {\n\t\tpanic(err)\n\t}\n\tfmt.Println(n)\n}\n",
	})
	r := execIn(t, root, bin, "port", "-stats", "-w", "-rm", "./...")
	mustOK(t, r, "qgo port -w -rm ./...")
	if !strings.Contains(r.stderr, "2 of 2 error checks converted") {
		t.Errorf("stats: %s", r.stderr)
	}
	b, _ := os.ReadFile(filepath.Join(root, "lib/lib.qgo"))
	if !strings.Contains(string(b), `n := strconv.Atoi(s)? "parse"`) || strings.Contains(string(b), `"fmt"`) {
		t.Errorf("lib.qgo:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(root, "lib/lib.go")); err == nil {
		t.Error("lib.go must be removed with -rm")
	}
	m, _ := os.ReadFile(filepath.Join(root, "main.qgo"))
	if !strings.Contains(string(m), "func main()? {") {
		t.Errorf("main.qgo:\n%s", m)
	}
	mustOK(t, execIn(t, root, bin, "test", "./..."), "qgo test after port")
	r = execIn(t, root, bin, "run", ".")
	mustOK(t, r, "qgo run after port")
	if strings.TrimSpace(r.stdout) != "8" {
		t.Errorf("got %q", r.stdout)
	}
	// тестовый файл (t.Fatal, не проброс) остался обычным Go
	if _, err := os.Stat(filepath.Join(root, "lib/lib_test.go")); err != nil {
		t.Error("lib_test.go has nothing to convert and must stay .go")
	}
}

// TestPortRerun: повторный port при существующем foo.qgo (после «оставить foo.go»)
// сообщает «already exists», -f перезаписывает; -stats по файлу считает только его.
func TestPortRerun(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	bin := buildQgo(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.mod": "module rp\n\ngo 1.22\n",
		"a.go":   "package rp\n\nimport \"strconv\"\n\nfunc A(s string) (int, error) {\n\tn, err := strconv.Atoi(s)\n\tif err != nil {\n\t\treturn 0, err\n\t}\n\treturn n, nil\n}\n",
		"b.go":   "package rp\n\nfunc B() int { return 1 }\n",
	})
	mustOK(t, execIn(t, root, bin, "port", "-w", "a.go"), "first port (keep a.go)")
	r := execIn(t, root, bin, "port", "-w", "a.go")
	if r.code == 0 || !strings.Contains(r.stderr, "already exists") {
		t.Fatalf("re-port must report 'already exists', got %+v", r)
	}
	mustOK(t, execIn(t, root, bin, "port", "-w", "-f", "-rm", "a.go"), "re-port with -f")
	r = execIn(t, root, bin, "port", "-stats", "b.go")
	if !strings.Contains(r.stderr, "0 of 0 error checks") {
		t.Fatalf("stats for b.go must not include a.go: %s", r.stderr)
	}
}

// TestRefactorRegressions — баги CLI, найденные при рефакторинге.
func TestRefactorRegressions(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	bin := buildQgo(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.mod":          "module t\n\ngo 1.22\n",
		"app/main.qgo":    "package main\n\nimport (\n\t\"fmt\"\n\t\"os\"\n\t\"strconv\"\n)\n\nfunc main()? {\n\tn := strconv.Atoi(os.Args[1])?\n\tfmt.Println(n * helper())\n}\n",
		"app/helper.go":   "package main\n\nfunc helper() int { return 2 }\n",
		"lib/lib.go":      "package lib\n",
		"lib/lib_test.go": "package lib\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestArgs(t *testing.T) { t.Log(\"last:\", os.Args[len(os.Args)-1]) }\n",
		// строка "package docs" внутри блочного комментария
		"bc/bc.qgo": "/*\npackage docs\n*/\n\npackage bc\n\nimport \"strconv\"\n\nfunc N(s string)? int { return strconv.Atoi(s)? + M() }\n",
		"bc/m.go":   "package bc\n\nfunc M() int { return 1 }\n",
		"g/a.qgo":   "package g\n\nimport \"strconv\"\n\nfunc A(s string)? int { return strconv.Atoi(s)? }\n",
		"g/b.qgo":   "package g\n\nimport \"strconv\"\n\nfunc B(s string)? int { return strconv.Atoi(s)? }\n",
	})
	out := func(r result) string { return strings.TrimSpace(r.stdout) }

	t.Run("-C is executed by qgo", func(t *testing.T) {
		r := execIn(t, root, bin, "run", "-C", "app", ".", "21")
		mustOK(t, r, "qgo run -C app . 21")
		if out(r) != "42" {
			t.Fatalf("got %q", r.stdout)
		}
	})
	t.Run("run with .qgo and .go files", func(t *testing.T) {
		r := execIn(t, filepath.Join(root, "app"), bin, "run", "main.qgo", "helper.go", "21")
		mustOK(t, r, "qgo run main.qgo helper.go 21")
		if out(r) != "42" {
			t.Fatalf("got %q", r.stdout)
		}
	})
	t.Run("import path of the current module", func(t *testing.T) {
		r := execIn(t, root, bin, "run", "t/app", "5")
		mustOK(t, r, "qgo run t/app 5")
		if out(r) != "10" {
			t.Fatalf("got %q", r.stdout)
		}
	})
	t.Run("test -args goes to the test binary", func(t *testing.T) {
		r := execIn(t, root, bin, "test", "-v", "./lib", "-args", "extra")
		mustOK(t, r, "qgo test -v ./lib -args extra")
		if !strings.Contains(r.stdout, "last: extra") {
			t.Fatalf("got %s%s", r.stdout, r.stderr)
		}
	})
	t.Run("help exits 0", func(t *testing.T) {
		if r := execIn(t, root, bin, "help"); r.code != 0 || !strings.Contains(r.stdout, "usage: qgo") {
			t.Fatalf("%+v", r)
		}
		if r := execIn(t, root, bin, "nope"); r.code != 2 {
			t.Fatalf("unknown command must exit 2: %+v", r)
		}
	})
	t.Run("package clause inside a block comment", func(t *testing.T) {
		mustOK(t, execIn(t, root, bin, "check", "./bc"), "check ./bc")
	})
	t.Run("gen of one file writes only that file", func(t *testing.T) {
		r := execIn(t, root, bin, "gen", "g/a.qgo")
		mustOK(t, r, "gen g/a.qgo")
		if !fileExistsT(filepath.Join(root, "g", "a.qgo.go")) || fileExistsT(filepath.Join(root, "g", "b.qgo.go")) {
			t.Fatalf("gen wrote the wrong files: %s", r.stdout)
		}
		os.Remove(filepath.Join(root, "g", "a.qgo.go"))
	})
	t.Run("port -main validates its value", func(t *testing.T) {
		if r := execIn(t, root, bin, "port", "-main=exit", "./lib"); r.code != 2 {
			t.Fatalf("want usage error, got %+v", r)
		}
	})
	t.Run("no temp dirs left behind", func(t *testing.T) {
		tmp := t.TempDir()
		cmd := []string{"check", "./bc"}
		r := execInEnv(t, root, []string{"TMPDIR=" + tmp}, bin, cmd...)
		mustOK(t, r, "check with TMPDIR")
		if m, _ := filepath.Glob(filepath.Join(tmp, "qgo-*")); len(m) > 0 {
			t.Fatalf("temp dirs left: %v", m)
		}
	})
}

// TestWorkspaceDeps: qgo-пакет из другого модуля рабочей области go.work
// транспилируется заранее (раньше учитывался только главный модуль).
func TestWorkspaceDeps(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	bin := buildQgo(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.work":      "go 1.22\n\nuse (\n\t./app\n\t./lib\n)\n",
		"lib/go.mod":   "module example.com/lib\n\ngo 1.22\n",
		"lib/lib.qgo":  "package lib\n\nimport \"strconv\"\n\nfunc N(s string)? int { return strconv.Atoi(s)? }\n",
		"app/go.mod":   "module example.com/app\n\ngo 1.22\n\nrequire example.com/lib v0.0.0\n",
		"app/main.qgo": "package main\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/lib\"\n)\n\nfunc main()? { fmt.Println(lib.N(\"7\")?) }\n",
	})
	r := execInEnv(t, filepath.Join(root, "app"), []string{"GOWORK="}, bin, "run", ".")
	mustOK(t, r, "qgo run in a workspace")
	if strings.TrimSpace(r.stdout) != "7" {
		t.Fatalf("got %q", r.stdout)
	}
}

// TestModTidyStubsCleanup: заглушки удаляются и при ошибке go mod tidy.
func TestModTidyStubsCleanup(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	bin := buildQgo(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.mod": "module m\n\ngo 1.22\n\nrequire example.invalid/nope v1.0.0\n",
		"a.qgo":  "package m\n\nimport \"example.invalid/nope\"\n\nfunc f()? { nope.X()? }\n",
	})
	r := execInEnv(t, root, []string{"GOPROXY=off", "GOFLAGS=-mod=mod"}, bin, "mod", "tidy")
	if r.code == 0 {
		t.Log("go mod tidy unexpectedly succeeded")
	}
	if m, _ := filepath.Glob(filepath.Join(root, "zz_qgo_tidy_*")); len(m) > 0 {
		t.Fatalf("stubs left behind: %v", m)
	}
}

func fileExistsT(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func execInEnv(t *testing.T, dir string, env []string, name string, args ...string) result {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GOFLAGS="), env...)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("%s %v: %v", name, args, err)
	}
	return result{so.String(), se.String(), code}
}

// TestExportTestXTest: внешний тест-пакет (package foo_test) видит символы
// export_test.go — импортёр должен брать тестовый вариант foo. Проверяются port обычного Go и check/test для .qgo-xtest.
func TestExportTestXTest(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	bin := buildQgo(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.mod":              "module xt\n\ngo 1.22\n",
		"lib/lib.go":          "package lib\n\nimport \"strconv\"\n\nfunc parse(s string) (int, error) {\n\tn, err := strconv.Atoi(s)\n\tif err != nil {\n\t\treturn 0, err\n\t}\n\treturn n, nil\n}\n",
		"lib/export_test.go":  "package lib\n\nvar Parse = parse\n",
		"lib/lib_test.go":     "package lib_test\n\nimport (\n\t\"testing\"\n\n\t\"xt/lib\"\n)\n\nfunc twice(s string) (int, error) {\n\tn, err := lib.Parse(s)\n\tif err != nil {\n\t\treturn 0, err\n\t}\n\treturn 2 * n, nil\n}\n\nfunc TestParse(t *testing.T) {\n\tif n, err := twice(\"4\"); err != nil || n != 8 {\n\t\tt.Fatal(n, err)\n\t}\n}\n",
		"qlib/qlib.qgo":       "package qlib\n\nimport \"strconv\"\n\nfunc parse(s string)? int { return strconv.Atoi(s)? }\n",
		"qlib/export_test.go": "package qlib\n\nvar Parse = parse\n",
		"qlib/qlib_test.qgo":  "package qlib_test\n\nimport (\n\t\"testing\"\n\n\t\"xt/qlib\"\n)\n\nfunc twice(s string)? int { return 2 * qlib.Parse(s)? }\n\nfunc TestParse(t *testing.T) {\n\tif n, err := twice(\"4\"); err != nil || n != 8 {\n\t\tt.Fatal(n, err)\n\t}\n}\n",
	})
	r := execIn(t, root, bin, "port", "-stats", "./lib")
	mustOK(t, r, "qgo port ./lib")
	if !strings.Contains(r.stderr, "2 of 2 error checks converted") {
		t.Errorf("stats: %s", r.stderr)
	}
	mustOK(t, execIn(t, root, bin, "check", "./qlib"), "qgo check ./qlib")
	mustOK(t, execIn(t, root, bin, "test", "./..."), "qgo test ./...")
}

// TestExternalAndXTestOrder: порядок обработки зависимостей.
//   - внешний модуль (ext, подключён replace) импортирует qgo-пакет нашего
//     модуля: тот должен попасть в overlay раньше, чем go list соберёт ext;
//   - внешний тест lib_test импортирует h, h — корневой пакет, корень — lib:
//     xtest обрабатывается после всех основных пакетов, а импортёр берёт
//     тестовые варианты (h [lib.test]).
func TestExternalAndXTestOrder(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	bin := buildQgo(t)
	base := t.TempDir()
	root := filepath.Join(base, "x")
	writeFiles(t, base, map[string]string{
		"ext/go.mod":           "module ext\n\ngo 1.22\n\nrequire x v0.0.0\n",
		"ext/ext.go":           "package ext\n\nimport \"x/lib\"\n\nfunc Twice(s string) (int, error) {\n\tn, err := lib.Parse(s)\n\treturn 2 * n, err\n}\n",
		"x/go.mod":             "module x\n\ngo 1.22\n\nrequire example.com/ext v0.0.0\n\nreplace example.com/ext => ../ext\n",
		"x/root.qgo":           "package x\n\nimport \"x/lib\"\n\nfunc Root(s string)? int { return lib.Parse(s)? + 1 }\n",
		"x/app/main.qgo":       "package main\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/ext\"\n)\n\nfunc main()? {\n\tfmt.Println(ext.Twice(\"21\")?)\n}\n",
		"x/lib/lib.qgo":        "package lib\n\nimport \"strconv\"\n\nfunc Parse(s string)? int { return strconv.Atoi(s)? }\n\nfunc inner() int { return 7 }\n",
		"x/lib/export_test.go": "package lib\n\nvar Inner = inner\n",
		"x/lib/lib_test.qgo":   "package lib_test\n\nimport (\n\t\"testing\"\n\n\t\"x/h\"\n\t\"x/lib\"\n)\n\nfunc viaRoot(s string)? int { return h.Root(s)? + lib.Inner() }\n\nfunc TestViaRoot(t *testing.T) {\n\tif n, err := viaRoot(\"1\"); err != nil || n != 9 {\n\t\tt.Fatal(n, err)\n\t}\n}\n",
		"x/h/h.go":             "package h\n\nimport \"x\"\n\nfunc Root(s string) (int, error) { return x.Root(s) }\n",
	})
	r := execIn(t, root, bin, "run", "./app")
	mustOK(t, r, "qgo run ./app (qgo package via external module)")
	if strings.TrimSpace(r.stdout) != "42" {
		t.Errorf("got %q", r.stdout)
	}
	mustOK(t, execIn(t, root, bin, "vet", "./..."), "qgo vet ./...")
	mustOK(t, execIn(t, root, bin, "test", "./..."), "qgo test ./...")
}

// TestNestedGoSeesQgo: тест, который сам запускает go (например, собирает
// гостевую программу из testdata), видит .qgo-пакеты модуля через
// GOFLAGS=-overlay, даже если они не зависимости тестируемого пакета.
func TestNestedGoSeesQgo(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	bin := buildQgo(t)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.mod":                        "module nested\n\ngo 1.22\n",
		"lib/lib.qgo":                   "package lib\n\nimport \"strconv\"\n\nfunc Parse(s string)? int { return strconv.Atoi(s)? }\n",
		"runner/runner.go":              "package runner\n",
		"runner/testdata/guest/main.go": "package main\n\nimport (\n\t\"fmt\"\n\n\t\"nested/lib\"\n)\n\nfunc main() {\n\tn, err := lib.Parse(\"41\")\n\tfmt.Println(n+1, err)\n}\n",
		"runner/runner_test.go":         "package runner\n\nimport (\n\t\"os/exec\"\n\t\"strings\"\n\t\"testing\"\n)\n\nfunc TestGuest(t *testing.T) {\n\tout, err := exec.Command(\"go\", \"run\", \"./testdata/guest\").CombinedOutput()\n\tif err != nil || strings.TrimSpace(string(out)) != \"42 <nil>\" {\n\t\tt.Fatalf(\"%v\\n%s\", err, out)\n\t}\n}\n",
	})
	mustOK(t, execIn(t, root, bin, "test", "./runner"), "qgo test ./runner (nested go run)")
}
