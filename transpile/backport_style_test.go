package transpile

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var updateGolden = flag.Bool("update", false, "rewrite backport golden files")

// TestBackportGolden: testdata/backport/<case>/input.qgo -> <style>.golden.go
// для каждого встроенного стиля. Backport сам проверяет результат go/types;
// здесь дополнительно фиксируется точный вид кода.
func TestBackportGolden(t *testing.T) {
	if testing.Short() {
		t.Skip("needs go list")
	}
	dirs, _ := filepath.Glob("testdata/backport/*")
	for _, dir := range dirs {
		in := filepath.Join(dir, "input.qgo")
		src, err := os.ReadFile(in)
		if err != nil {
			continue
		}
		abs, _ := filepath.Abs(in)
		files := []File{{Name: abs, Src: src}}
		imp, err := GoListImporter(".", Imports(files), "", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range StyleNames() {
			t.Run(filepath.Base(dir)+"/"+name, func(t *testing.T) {
				out, diags := Backport(files, nil, imp, BuiltinStyles[name])
				if len(diags) > 0 {
					t.Fatalf("diagnostics:\n%s", diags)
				}
				got := out[abs]
				if strings.Contains(string(got), "__qgo") || strings.Contains(string(got), "/*line") {
					t.Errorf("backport output leaks transpiler internals:\n%s", got)
				}
				golden := filepath.Join(dir, name+".golden.go")
				if *updateGolden {
					os.WriteFile(golden, got, 0o644)
					return
				}
				want, err := os.ReadFile(golden)
				if err != nil {
					t.Fatalf("%v (run with -update)", err)
				}
				if string(got) != string(want) {
					t.Errorf("output differs from %s (run with -update and review the diff)\n--- got:\n%s", golden, got)
				}
			})
		}
	}
}

// TestBackportGofmt: результат backport уже отформатирован.
func TestBackportGofmt(t *testing.T) {
	m, _ := filepath.Glob("testdata/backport/*/*.golden.go")
	for _, f := range m {
		out, err := exec.Command("gofmt", "-l", f).Output()
		if err != nil {
			t.Fatal(err)
		}
		if len(strings.TrimSpace(string(out))) > 0 {
			t.Errorf("%s is not gofmt-clean", f)
		}
	}
}

func TestParseStyle(t *testing.T) {
	st, err := ParseStyle([]byte(`{"extends":"compact","errName":"e","blankBefore":true}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if st.ErrName != "e" || !st.BlankBefore || st.BlankAfter || !st.InlineIf {
		t.Errorf("extends/override broken: %+v", st)
	}
	// значения по умолчанию — elegant
	st, err = ParseStyle([]byte(`{"inlineIf":false}`), "")
	if err != nil || st.InlineIf || !st.BlankAfter || st.ErrName != "err" {
		t.Errorf("default base must be elegant: %+v %v", st, err)
	}
	for _, bad := range []string{
		`{"errName":"1x"}`,
		`{"wrapFormat":"%s"}`,
		`{"sentinelFormat":"%w"}`,
		`{"genericZero":"zero"}`,
		`{"mainHandler":"exit"}`,
		`{"unknownField":true}`,
		`{"extends":"nope"}`,
		`not json`,
	} {
		if _, err := ParseStyle([]byte(bad), ""); err == nil {
			t.Errorf("expected error for %s", bad)
		}
	}
}

func TestNiceName(t *testing.T) {
	for in, want := range map[string]string{
		"strconv.Atoi(s)":           "atoi",
		"db.GetUser(id)":            "user",
		"NewClient()":               "client",
		"os.ReadFile(p)":            "readFile",
		"http.Get(u)":               "get",
		"loadID()":                  "loadID",
		"ID()":                      "id",
		"HTTPClient()":              "httpClient",
		"x.(func() (int, error))()": "v",
		"len(x)":                    "v",
		"Parse[int](s)":             "parse",
		"a.b.Err()":                 "v",
	} {
		if got := niceName(in); got != want {
			t.Errorf("niceName(%q) = %q, want %q", in, got, want)
		}
	}
}
