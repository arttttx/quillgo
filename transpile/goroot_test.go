package transpile

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGOROOTPassthrough: обычный Go (вся стандартная библиотека) должен
// проходить через транспайлер без изменений и без паник — это важно для
// режима toolexec, где через qgo идут все пакеты, включая stdlib.
func TestGOROOTPassthrough(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(strings.TrimSpace(string(out)), "src")
	n := 0
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() && (d.Name() == "testdata" || d.Name() == "vendor") {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		n++
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s: panic: %v", p, r)
				}
			}()
			res, err := Source(src, Options{Filename: p})
			if err != nil {
				t.Errorf("%s: %v", p, err)
				return
			}
			if res.Changed {
				t.Errorf("%s: plain Go reported as changed", p)
			}
			// побайтовая реконструкция: дописываем пробную ?-функцию — весь
			// исходник перед ней должен сохраниться байт в байт
			probe := append(append([]byte{}, src...), "\nfunc zzQgoProbe()? {}\n"...)
			pr, err := Source(probe, Options{Filename: p})
			if err != nil {
				t.Errorf("%s: probe: %v", p, err)
				return
			}
			body := string(pr.Code)
			if i := strings.Index(body, "\n\n"); i >= 0 {
				body = body[i+2:] // заголовок "// Code generated ..."
			}
			if !strings.HasPrefix(body, strings.TrimPrefix(string(src), "\xef\xbb\xbf")) {
				t.Errorf("%s: reconstruction differs", p)
			}
		}()
		return nil
	})
	t.Logf("checked %d files", n)
}
