package main

import (
	"io/fs"
	"path/filepath"
	"strings"
)

// targets — разрешённые аргументы команды: каталоги пакетов и явно указанные файлы.
type targets struct {
	dirs []string        // абсолютные пути, без повторов, в порядке аргументов
	only map[string]bool // явно указанные файлы (абсолютные пути); пусто — все
}

func (t *targets) addDir(d string) {
	for _, x := range t.dirs {
		if x == d {
			return
		}
	}
	t.dirs = append(t.dirs, d)
}

// targetKind — какие каталоги интересуют команду.
type targetKind int

const (
	qgoTargets targetKind = iota // каталоги qgo-пакетов (build, check, gen, backport, fmt)
	goTargets                    // каталоги с .go файлами (port)
)

func (k targetKind) wants(dir string) bool {
	if k == goTargets {
		return dirHas(dir, ".go", nil)
	}
	return hasQgo(dir)
}

// resolve раскрывает аргументы: файлы (.qgo/.go), каталоги, шаблоны с `...`
// и пути импорта известных модулей. Аргументы, которые не удалось сопоставить
// с локальным каталогом (внешние пакеты), пропускаются: их соберёт go.
func (b *builder) resolve(args []string, kind targetKind) (targets, error) {
	t := targets{only: map[string]bool{}}
	for _, arg := range args {
		if isFileArg(arg) {
			abs, err := filepath.Abs(arg)
			if err != nil {
				return t, err
			}
			t.only[abs] = true
			t.addDir(filepath.Dir(abs))
			continue
		}
		root, recursive := strings.CutSuffix(arg, "...")
		root = strings.TrimSuffix(root, "/")
		if root == "" {
			root = "."
		}
		if !isLocalPath(root) {
			if d := b.mods.dirOf(root); d != "" {
				root = d // путь импорта текущего модуля
			} else if !isDir(root) {
				continue
			}
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			return t, err
		}
		if !isDir(abs) {
			continue
		}
		if !recursive {
			if kind.wants(abs) {
				t.addDir(abs)
			}
			continue
		}
		if err := walkPackageDirs(abs, func(d string) {
			if kind.wants(d) {
				t.addDir(d)
			}
		}); err != nil {
			return t, err
		}
	}
	return t, nil
}

func isLocalPath(p string) bool {
	return p == "." || p == ".." || filepath.IsAbs(p) ||
		strings.HasPrefix(p, "./") || strings.HasPrefix(p, "../") ||
		strings.HasPrefix(p, `.\`) || strings.HasPrefix(p, `..\`)
}

// walkPackageDirs обходит каталоги как `go ./...`: пропускает vendor, testdata,
// каталоги на . и _, вложенные модули (свой go.mod).
func walkPackageDirs(root string, fn func(dir string)) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() && path != root {
				return filepath.SkipDir // недоступный каталог — как go: пропустить
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if path != root {
			n := d.Name()
			if n == "vendor" || n == "testdata" || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") {
				return filepath.SkipDir
			}
			if fileExists(filepath.Join(path, "go.mod")) {
				return filepath.SkipDir
			}
		}
		fn(path)
		return nil
	})
}
