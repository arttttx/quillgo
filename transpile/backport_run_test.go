package transpile

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestBackportEquivalence: каждая поведенческая программа из testdata/run,
// переведённая backport в каждом встроенном стиле, собирается обычным go,
// проходит go vet и ведёт себя так же (DONE без FAIL).
func TestBackportEquivalence(t *testing.T) {
	if testing.Short() {
		t.Skip("slow: builds programs")
	}
	mod := writeModule(t, "qgobp")
	dirs, _ := filepath.Glob("testdata/run/*")
	type prog struct{ name, style string }
	var progs []prog
	for _, d := range dirs {
		name := filepath.Base(d)
		if name == "panicmain" {
			continue // проверяется отдельно: стили по-разному обрабатывают ошибку в main
		}
		srcPath := filepath.Join(d, "main.qgo")
		src, err := os.ReadFile(srcPath)
		if err != nil {
			t.Fatal(err)
		}
		abs, _ := filepath.Abs(srcPath)
		files := []File{{Name: abs, Src: src}}
		imp, err := GoListImporter(".", Imports(files), "", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, style := range StyleNames() {
			out, diags := Backport(files, nil, imp, BuiltinStyles[style])
			if len(diags) > 0 {
				t.Errorf("%s/%s: backport diagnostics:\n%v", name, style, diags)
				continue
			}
			dst := filepath.Join(mod, name+"_"+style)
			os.MkdirAll(dst, 0o755)
			os.WriteFile(filepath.Join(dst, "main.go"), out[abs], 0o644)
			progs = append(progs, prog{name, style})
		}
	}
	bin := filepath.Join(mod, "bin")
	for _, args := range [][]string{{"vet", "./..."}, {"build", "-o", bin + string(filepath.Separator), "./..."}} {
		cmd := exec.Command("go", args...)
		cmd.Dir = mod
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s: %v\n%s", args[0], err, out)
		}
	}
	for _, p := range progs {
		t.Run(p.name+"/"+p.style, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			c := exec.Command(filepath.Join(bin, p.name+"_"+p.style))
			c.Stdout, c.Stderr = &stdout, &stderr
			if err := c.Run(); err != nil {
				t.Fatalf("exit: %v\n%s%s", err, stdout.String(), stderr.String())
			}
			if out := stdout.String(); strings.Contains(out, "FAIL") || !strings.Contains(out, "DONE") {
				t.Errorf("output:\n%s%s", out, stderr.String())
			}
		})
	}
}
