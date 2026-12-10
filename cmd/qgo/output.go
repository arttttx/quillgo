package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/arttttx/quillgo/transpile"
)

// output — результат преобразования одного файла (gen, backport, port).
type output struct {
	src, dst string
	data     []byte
}

// writeOptions — флаги -w/-f/-rm.
type writeOptions struct {
	write, force, remove bool
	// inPlaceOK: dst == src допустим без -f (backport .go с тегом qgo).
	inPlaceOK bool
	// afterWrite — сообщение после записи файла (например, подсказка про -rm).
	afterWrite func(o output)
}

// emitOutputs печатает результаты (без -w) или записывает их.
//
// Запись транзакционна насколько это возможно: сначала проверяются все
// конфликты, затем все данные пишутся во временные файлы рядом с целями,
// и только потом файлы атомарно переименовываются. Ошибка на любом шаге до
// переименования ничего не меняет на диске.
func emitOutputs(outs []output, opt writeOptions) int {
	if !opt.write {
		for _, o := range outs {
			if len(outs) > 1 {
				fmt.Printf("// ===== %s =====\n", relPath(o.dst))
			}
			os.Stdout.Write(o.data)
		}
		return exitOK
	}
	code := exitOK
	for _, o := range outs {
		inPlace := o.dst == o.src
		if fileExists(o.dst) && !opt.force && !(inPlace && opt.inPlaceOK) {
			fmt.Fprintf(os.Stderr, "qgo: %s already exists (use -f to overwrite)\n", relPath(o.dst))
			code = exitFailure
		}
	}
	if code != exitOK {
		return code
	}
	tmps := make([]string, len(outs))
	discard := func() {
		for _, t := range tmps {
			if t != "" {
				os.Remove(t)
			}
		}
	}
	for i, o := range outs {
		t, err := writeTemp(o.dst, o.data)
		if err != nil {
			discard()
			return failf("%v", err)
		}
		tmps[i] = t
	}
	for i, o := range outs {
		if err := os.Rename(tmps[i], o.dst); err != nil {
			tmps[i] = ""
			discard()
			return failf("%v", err)
		}
		tmps[i] = ""
		fmt.Println(relPath(o.dst))
		if opt.remove && o.dst != o.src {
			if err := os.Remove(o.src); err != nil {
				code = failf("%v", err)
			}
		} else if opt.afterWrite != nil {
			opt.afterWrite(o)
		}
	}
	return code
}

// writeTemp пишет data во временный файл в каталоге dst (для атомарной замены),
// сохраняя права существующего файла.
func writeTemp(dst string, data []byte) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".qgo-tmp-*")
	if err != nil {
		return "", err
	}
	mode := os.FileMode(0o644)
	if st, err := os.Stat(dst); err == nil {
		mode = st.Mode().Perm()
	}
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(f.Name(), mode)
	}
	if werr != nil {
		os.Remove(f.Name())
		return "", werr
	}
	return f.Name(), nil
}

// writeFileAtomic — замена одного файла через временный.
func writeFileAtomic(dst string, data []byte) error {
	t, err := writeTemp(dst, data)
	if err != nil {
		return err
	}
	if err := os.Rename(t, dst); err != nil {
		os.Remove(t)
		return err
	}
	return nil
}

// printDiags печатает диагностики с путями относительно рабочего каталога.
func printDiags(ds transpile.Diagnostics) {
	for _, d := range ds {
		d.Pos.Filename = relPath(d.Pos.Filename)
		fmt.Fprintln(os.Stderr, d)
	}
}

// relPath — путь относительно рабочего каталога в виде ./x (как у go),
// или исходный путь, если файл вне рабочего каталога.
func relPath(p string) string {
	if p == "" || !filepath.IsAbs(p) {
		return p
	}
	wd, err := os.Getwd()
	if err != nil {
		return p
	}
	r, err := filepath.Rel(wd, p)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return p
	}
	if r == "." {
		return r
	}
	return "." + string(filepath.Separator) + r
}

// selected: файл выбран (явно указанные файлы ограничивают вывод).
func (t targets) selected(name string) bool {
	return len(t.only) == 0 || t.only[name]
}
