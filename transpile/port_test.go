package transpile

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func portFile(t *testing.T, path string, opts PortOptions) (string, PortStats) {
	t.Helper()
	abs, _ := filepath.Abs(path)
	src, err := os.ReadFile(abs)
	if err != nil {
		t.Fatal(err)
	}
	files := []File{{Name: abs, Src: src}}
	imp, err := GoListImporter(filepath.Dir(abs), Imports(files), "", "")
	if err != nil {
		t.Fatal(err)
	}
	out, st, diags := Port(files, nil, imp, opts)
	if len(diags) > 0 {
		t.Fatalf("diagnostics:\n%v", diags)
	}
	code, ok := out[abs]
	if !ok {
		return string(src), st
	}
	return string(code), st
}

// TestPortGolden: testdata/port/<case>/input.go -> want.qgo.
func TestPortGolden(t *testing.T) {
	if testing.Short() {
		t.Skip("needs go list")
	}
	dirs, _ := filepath.Glob("testdata/port/*")
	for _, dir := range dirs {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			got, st := portFile(t, filepath.Join(dir, "input.go"), PortOptions{})
			t.Logf("stats: %+v", st)
			golden := filepath.Join(dir, "want.qgo")
			if *updateGolden {
				os.WriteFile(golden, []byte(got), 0o644)
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%v (run with -update)", err)
			}
			if got != string(want) {
				t.Errorf("differs from %s (run with -update and review):\n%s", golden, got)
			}
		})
	}
}

func TestPortNegativesKeepGo(t *testing.T) {
	if testing.Short() {
		t.Skip("needs go list")
	}
	got, st := portFile(t, "testdata/port/negatives/input.go", PortOptions{})
	if st.Converted != 0 {
		t.Errorf("nothing in negatives may be converted, got %d:\n%s", st.Converted, got)
	}
	for _, must := range []string{"(f *os.File, err error)", "if err != nil {\n\t\tn, err = strconv.Atoi", "errors.Join(err", `log.Println("missing")`, "func value() error"} {
		if !strings.Contains(got, must) {
			t.Errorf("expected %q to stay as Go:\n%s", must, got)
		}
	}
}

func TestPortMainPanic(t *testing.T) {
	if testing.Short() {
		t.Skip("needs go list")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module m\n\ngo 1.22\n"), 0o644)
	p := filepath.Join(dir, "main.go")
	os.WriteFile(p, []byte("package main\n\nimport (\n\t\"fmt\"\n\t\"log\"\n\t\"os\"\n)\n\nfunc main() {\n\tb, err := os.ReadFile(\"x\")\n\tif err != nil {\n\t\tlog.Fatal(err)\n\t}\n\tfmt.Println(len(b))\n}\n"), 0o644)
	got, _ := portFile(t, p, PortOptions{})
	if strings.Contains(got, "main()?") {
		t.Fatalf("log.Fatal must not be converted without -main=panic:\n%s", got)
	}
	got, _ = portFile(t, p, PortOptions{MainPanic: true})
	if !strings.Contains(got, "func main()? {") || !strings.Contains(got, `b := os.ReadFile("x")?`) || strings.Contains(got, `"log"`) {
		t.Fatalf("with MainPanic:\n%s", got)
	}
}

var ifErrRe = regexp.MustCompile(`if [^{\n]*\w*[eE]rr\w* != nil`)

// TestPortRoundTrip: поведенческие программы -> backport (каждый стиль) ->
// port -> собираются и ведут себя так же; port возвращает почти все проверки в `?`.
func TestPortRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("slow: builds programs")
	}
	mod := writeModule(t, "goezport")
	dirs, _ := filepath.Glob("testdata/run/*")
	var names []string
	for _, d := range dirs {
		name := filepath.Base(d)
		if name == "panicmain" {
			continue
		}
		srcPath, _ := filepath.Abs(filepath.Join(d, "main.qgo"))
		src, err := os.ReadFile(srcPath)
		if err != nil {
			t.Fatal(err)
		}
		files := []File{{Name: srcPath, Src: src}}
		imp, err := GoListImporter(".", Imports(files), "", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, style := range StyleNames() {
			bp, diags := Backport(files, nil, imp, BuiltinStyles[style])
			if len(diags) > 0 {
				t.Fatalf("%s/%s backport: %v", name, style, diags)
			}
			dst := filepath.Join(mod, name+"_"+style)
			os.MkdirAll(dst, 0o755)
			goPath := filepath.Join(dst, "main.go")
			os.WriteFile(goPath, bp[srcPath], 0o644)
			before := len(ifErrRe.FindAll(bp[srcPath], -1))

			gfiles := []File{{Name: goPath, Src: bp[srcPath]}}
			gimp, err := GoListImporter(dst, Imports(gfiles), "", "")
			if err != nil {
				t.Fatal(err)
			}
			out, st, diags := Port(gfiles, nil, gimp, PortOptions{})
			if len(diags) > 0 {
				t.Fatalf("%s/%s port: %v", name, style, diags)
			}
			code, ok := out[goPath]
			if !ok {
				code = bp[srcPath]
			}
			after := len(ifErrRe.FindAll(code, -1))
			t.Logf("%-10s %-8s if-err %3d -> %3d (converted %d/%d, skipped %v)", name, style, before, after, st.Converted, st.Candidates, st.Skipped)
			os.Remove(goPath)
			qf := File{Name: filepath.Join(dst, "main.qgo"), Src: code}
			os.WriteFile(qf.Name, code, 0o644)
			if d := transpileDir(t, mod, dst); len(d) > 0 {
				t.Fatalf("%s/%s ported code does not compile:\n%v\n%s", name, style, d, code)
			}
			names = append(names, name+"_"+style)
		}
	}
	bin := filepath.Join(mod, "bin")
	cmd := exec.Command("go", "build", "-o", bin+string(filepath.Separator), "./...")
	cmd.Dir = mod
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	for _, n := range names {
		var stdout, stderr bytes.Buffer
		c := exec.Command(filepath.Join(bin, n))
		c.Stdout, c.Stderr = &stdout, &stderr
		if err := c.Run(); err != nil || strings.Contains(stdout.String(), "FAIL") || !strings.Contains(stdout.String(), "DONE") {
			t.Errorf("%s: %v\n%s%s", n, err, stdout.String(), stderr.String())
		}
	}
}

// TestPortSoundness: случаи, которые раньше переводились с изменением
// поведения или роняли перевод всего пакета.
func TestPortSoundness(t *testing.T) {
	if testing.Short() {
		t.Skip("needs go list")
	}
	got, _ := portFile(t, "testdata/port/soundness/input.go", PortOptions{})
	for _, must := range []string{
		"strconv.Atoi(s)? or []int{}", // пустой срез — не nil: голый `?` вернул бы nil
		"strconv.Atoi(s)? or 0",       // any(0) != nil
		"func deleg(s string) (int, error) {",
		"return strconv.Atoi(s)", // делегирование остаётся Go
		"(<-ch)?",                // ? относится ко всему выражению
		"return n /* значение */, nil",
	} {
		if !strings.Contains(got, must) {
			t.Errorf("missing %q in:\n%s", must, got)
		}
	}
	// частичный результат в изменённой переменной (поле, индекс, ++, &, метод)
	// возвращается через `? or res`, а не заменяется нулём голым `?`
	if n := strings.Count(got, "? or res"); n != 5 {
		t.Errorf("want 5 `? or res`, got %d in:\n%s", n, got)
	}
}
