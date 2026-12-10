package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseGoArgs(t *testing.T) {
	cases := []struct {
		cmd  string
		args []string
		want goArgs
	}{
		{"build", []string{"-o", "bin/x", "-tags", "a,b", "./cmd/..."},
			goArgs{flags: []string{"-o", "bin/x", "-tags", "a,b"}, pkgs: []string{"./cmd/..."}, tags: "a,b"}},
		{"build", []string{"-C", "sub", "-v", "."},
			goArgs{flags: []string{"-v"}, pkgs: []string{"."}, chdir: "sub"}},
		{"build", []string{"-C=sub", "."},
			goArgs{pkgs: []string{"."}, chdir: "sub"}},
		{"test", []string{"./a", "-run", "X", "-v"},
			goArgs{pkgs: []string{"./a"}, rest: []string{"-run", "X", "-v"}, tests: true}},
		{"test", []string{"-v", "./a", "-args", "-foo", "bar"},
			goArgs{flags: []string{"-v"}, pkgs: []string{"./a"}, rest: []string{"-args", "-foo", "bar"}, tests: true}},
		{"run", []string{"-race", ".", "x", "-y"},
			goArgs{flags: []string{"-race"}, pkgs: []string{"."}, rest: []string{"x", "-y"}}},
		{"run", []string{"main.qgo", "helper.go", "21"},
			goArgs{pkgs: []string{"main.qgo", "helper.go"}, rest: []string{"21"}}},
		{"run", []string{".", "a.go"}, // пакет, затем аргумент программы
			goArgs{pkgs: []string{"."}, rest: []string{"a.go"}}},
		{"build", []string{"-overlay", "o.json", "."},
			goArgs{flags: []string{"-overlay", "o.json"}, pkgs: []string{"."}, overlay: "o.json"}},
		{"build", []string{"--", "./x"},
			goArgs{pkgs: []string{"./x"}}},
	}
	for _, c := range cases {
		got := parseGoArgs(c.cmd, c.args)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("parseGoArgs(%s, %q):\n got %+v\nwant %+v", c.cmd, c.args, got, c.want)
		}
	}
}

func TestDropTagsAndWithQgoTag(t *testing.T) {
	got := dropTags([]string{"-v", "-tags", "a", "-tags=b", "--tags", "c", "-o", "x"})
	if want := []string{"-v", "-o", "x"}; !reflect.DeepEqual(got, want) {
		t.Errorf("dropTags = %q, want %q", got, want)
	}
	for in, want := range map[string]string{"": "qgo", "a,b": "qgo,a,b", "qgo": "qgo", "a qgo": "a qgo"} {
		if got := withQgoTag(in); got != want {
			t.Errorf("withQgoTag(%q) = %q, want %q", in, got, want)
		}
	}
}

// Регрессия: для devel-тулчейна go берёт ID инструмента из последнего поля
// buildID=; раньше хеш дописывался после него и ломал разбор.
func TestStampVersion(t *testing.T) {
	cases := map[string]string{
		"compile version go1.27.4":                             "compile version go1.27.4-qgo.H",
		"compile version go1.27.4 X:fieldtrack":                "compile version go1.27.4-qgo.H X:fieldtrack",
		"compile version devel go1.28-abc Tue buildID=abc/def": "compile version devel go1.28-abc Tue buildID=abc/def+qgo.H",
		"compile version devel go1.28-abc":                     "compile version devel go1.28-abc buildID=qgo.H",
		"weird":                                                "weird qgo=H",
	}
	for in, want := range cases {
		if got := stampVersion(in, "H"); got != want {
			t.Errorf("stampVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestQgoTags(t *testing.T) {
	cases := []struct {
		src            string
		tagged, fallbk bool
	}{
		{"//go:build qgo\n\npackage p\n", true, false},
		{"//go:build qgo && linux\n\npackage p\n", true, false},
		{"//go:build !qgo\n\npackage p\n", false, true},
		{"//go:build qgo || foo\n\npackage p\n", false, false}, // собирается и без qgo
		{"//go:build qgofoo\n\npackage p\n", false, false},
		{"// Copyright\n\n//go:build qgo\n\npackage p\n", true, false},
		{"/* header\n//go:build qgo\n*/\npackage p\n", false, false}, // внутри блочного комментария — не ограничение
		{"package p\n\n//go:build qgo\n", false, false},
		{"\xef\xbb\xbf//go:build qgo\n\npackage p\n", true, false},
	}
	for _, c := range cases {
		if got := hasQgoTag([]byte(c.src)); got != c.tagged {
			t.Errorf("hasQgoTag(%q) = %v", c.src, got)
		}
		if got := isQgoFallback([]byte(c.src)); got != c.fallbk {
			t.Errorf("isQgoFallback(%q) = %v", c.src, got)
		}
	}
}

// Регрессия: имя пакета бралось из первой строки, начинающейся с "package",
// даже внутри блочного комментария.
func TestPackageName(t *testing.T) {
	for src, want := range map[string]string{
		"/*\npackage docs\n*/\n\npackage real\n":        "real",
		"// package docs\npackage real // comment\n":    "real",
		"\xef\xbb\xbfpackage bom\nfunc f()? { g()? }\n": "bom",
		"package x_test\n":                              "x_test",
	} {
		if got := packageName([]byte(src)); got != want {
			t.Errorf("packageName(%q) = %q, want %q", src, got, want)
		}
	}
}

func TestRelPath(t *testing.T) {
	wd, _ := os.Getwd()
	sep := string(filepath.Separator)
	cases := map[string]string{
		filepath.Join(wd, "a", "b.qgo"):      "." + sep + filepath.Join("a", "b.qgo"),
		filepath.Join(wd, ".qgo-style.json"): "." + sep + ".qgo-style.json", // раньше без ./
		filepath.Join(wd, "..foo", "x"):      "." + sep + filepath.Join("..foo", "x"),
		wd:                                   ".",
		"relative/x":                         "relative/x",
		"":                                   "",
	}
	for in, want := range cases {
		if got := relPath(in); got != want {
			t.Errorf("relPath(%q) = %q, want %q", in, got, want)
		}
	}
	if outside := filepath.Dir(wd); relPath(outside) != outside {
		t.Errorf("relPath outside wd must stay absolute")
	}
}

func TestModulesWorkspace(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"go.work":      "go 1.22\n\nuse (\n\t./a\n\t./b\n)\n",
		"a/go.mod":     "module example.com/a\n\ngo 1.22\n",
		"a/x/x.go":     "package x\n",
		"b/go.mod":     "// comment\nmodule \"example.com/a/b\"\n\ngo 1.22\n",
		"b/y/y.go":     "package y\n",
		"plain/go.mod": "module plain\n",
		"plain/p/p.go": "package p\n",
	})
	t.Setenv("GOWORK", "")
	var ms modules
	ms.addFor(filepath.Join(root, "a", "x"))
	if got := ms.dirOf("example.com/a/x"); got != filepath.Join(root, "a", "x") {
		t.Errorf("dirOf(a/x) = %q", got)
	}
	// длинный путь модуля побеждает: example.com/a/b/y — из модуля b
	if got := ms.dirOf("example.com/a/b/y"); got != filepath.Join(root, "b", "y") {
		t.Errorf("dirOf(a/b/y) = %q", got)
	}
	if got := ms.dirOf("example.com/other"); got != "" {
		t.Errorf("dirOf(other) = %q", got)
	}
	t.Setenv("GOWORK", "off")
	var off modules
	off.addFor(filepath.Join(root, "a", "x"))
	if got := off.dirOf("example.com/a/b/y"); got != "" {
		t.Errorf("GOWORK=off must ignore go.work, got %q", got)
	}
}

func TestTidyStub(t *testing.T) {
	if got := tidyStubName("/x/a_test.qgo"); got != "zz_qgo_tidy_a_test.go" {
		t.Errorf("tidyStubName = %q", got)
	}
	stub := string(tidyStub([]byte("package p\n\nimport (\n\t\"C\"\n\tm \"math\"\n)\n\nfunc f()? { g()? }\n")))
	if !strings.Contains(stub, "\t_ \"math\"") || strings.Contains(stub, `"C"`) || !strings.Contains(stub, "//go:build qgo_tidy_stub") {
		t.Errorf("stub:\n%s", stub)
	}
	if tidyStub([]byte("package p\n")) != nil {
		t.Error("no imports -> no stub")
	}
}

// emitOutputs: при конфликте не пишется ни один файл; -rm удаляет исходники
// только после успешной записи; права существующего файла сохраняются.
func TestEmitOutputs(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.go"), filepath.Join(dir, "b.go")
	os.WriteFile(filepath.Join(dir, "a.qgo"), []byte("src a"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.qgo"), []byte("src b"), 0o644)
	os.WriteFile(b, []byte("existing"), 0o600)
	outs := []output{
		{src: filepath.Join(dir, "a.qgo"), dst: a, data: []byte("new a")},
		{src: filepath.Join(dir, "b.qgo"), dst: b, data: []byte("new b")},
	}
	if code := emitOutputs(outs, writeOptions{write: true, remove: true}); code == 0 {
		t.Fatal("conflict must fail")
	}
	if fileExists(a) {
		t.Fatal("nothing may be written when there is a conflict")
	}
	if code := emitOutputs(outs, writeOptions{write: true, force: true, remove: true}); code != 0 {
		t.Fatal("force write failed")
	}
	if got, _ := os.ReadFile(b); string(got) != "new b" {
		t.Fatalf("b = %q", got)
	}
	if st, _ := os.Stat(b); st.Mode().Perm() != 0o600 {
		t.Errorf("mode not preserved: %v", st.Mode())
	}
	if fileExists(filepath.Join(dir, "a.qgo")) {
		t.Error("-rm must remove sources")
	}
	m, _ := filepath.Glob(filepath.Join(dir, ".*qgo-tmp*"))
	if len(m) > 0 {
		t.Errorf("temp files left: %v", m)
	}
}
