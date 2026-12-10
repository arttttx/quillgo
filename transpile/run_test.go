package transpile

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// writeModule создаёт временный модуль.
func writeModule(t *testing.T, name string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+name+"\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// transpileDir транспилирует все .qgo в каталоге пакета и пишет результат рядом.
func transpileDir(t *testing.T, modDir, pkgDir string) Diagnostics {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(pkgDir, "*.qgo"))
	var files []File
	for _, m := range matches {
		src, err := os.ReadFile(m)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, File{Name: m, Src: src})
	}
	imp, err := GoListImporter(modDir, Imports(files), "", "")
	if err != nil {
		t.Fatal(err)
	}
	res := Package(files, nil, imp)
	if len(res.Diags) > 0 {
		return res.Diags
	}
	for name, code := range res.Generated {
		if err := os.WriteFile(GeneratedName(name), code, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return nil
}

func toCRLF(b []byte) []byte {
	return bytes.ReplaceAll(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")), []byte("\n"), []byte("\r\n"))
}

// TestRunPrograms: поведенческие программы из testdata/run собираются и
// печатают DONE без FAIL. Варианты forms с CRLF и BOM должны вести себя так же.
func TestRunPrograms(t *testing.T) {
	if testing.Short() {
		t.Skip("slow: builds programs")
	}
	mod := writeModule(t, "qgorun")
	dirs, _ := filepath.Glob("testdata/run/*")
	var names []string
	for _, d := range dirs {
		name := filepath.Base(d)
		dst := filepath.Join(mod, name)
		os.MkdirAll(dst, 0o755)
		src, err := os.ReadFile(filepath.Join(d, "main.qgo"))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dst, "main.qgo"), src, 0o644)
		names = append(names, name)
		if name == "forms" {
			for variant, data := range map[string][]byte{
				"forms_crlf": toCRLF(src),
				"forms_bom":  append([]byte("\xef\xbb\xbf"), src...),
				"forms_both": append([]byte("\xef\xbb\xbf"), toCRLF(src)...),
			} {
				vd := filepath.Join(mod, variant)
				os.MkdirAll(vd, 0o755)
				os.WriteFile(filepath.Join(vd, "main.qgo"), data, 0o644)
				names = append(names, variant)
			}
		}
	}
	ok := map[string]bool{}
	for _, n := range names {
		if diags := transpileDir(t, mod, filepath.Join(mod, n)); len(diags) > 0 {
			t.Errorf("%s: transpile errors:\n%v", n, diags)
			continue
		}
		ok[n] = true
	}
	bin := filepath.Join(mod, "bin")
	cmd := exec.Command("go", "build", "-o", bin+string(filepath.Separator), "./...")
	cmd.Dir = mod
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	// сгенерированный код не добавляет предупреждений vet (например,
	// недостижимый неявный return после терминирующего оператора)
	vet := exec.Command("go", "vet", "./...")
	vet.Dir = mod
	if out, err := vet.CombinedOutput(); err != nil {
		t.Errorf("go vet: %v\n%s", err, out)
	}
	for _, n := range names {
		if !ok[n] {
			continue
		}
		t.Run(n, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			c := exec.Command(filepath.Join(bin, n))
			c.Stdout, c.Stderr = &stdout, &stderr
			err := c.Run()
			if n == "panicmain" {
				checkPanic(t, filepath.Join(mod, n, "main.qgo"), stdout.String(), stderr.String(), err)
				return
			}
			if err != nil {
				t.Fatalf("exit: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
			}
			out := stdout.String()
			if strings.Contains(out, "FAIL") || !strings.Contains(out, "DONE") {
				t.Errorf("program output:\n%s%s", out, stderr.String())
			}
		})
	}
}

func checkPanic(t *testing.T, srcPath, stdout, stderr string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected panic, program exited cleanly; stdout:\n%s", stdout)
	}
	if want := "before\nn = 1\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if !strings.Contains(stderr, "panic: boom from main") {
		t.Errorf("panic message missing:\n%s", stderr)
	}
	src, _ := os.ReadFile(srcPath)
	line := 0
	for i, l := range strings.Split(string(src), "\n") {
		if strings.Contains(l, "PANIC_LINE") {
			line = i + 1
		}
	}
	want := "main.qgo:" + strconv.Itoa(line)
	if !strings.Contains(stderr, want) {
		t.Errorf("stack trace should point to %s:\n%s", want, stderr)
	}
	if strings.Contains(stderr, ".qgo.go") {
		t.Errorf("stack trace mentions generated file:\n%s", stderr)
	}
}
