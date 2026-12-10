package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/mod/modfile"
)

// module — модуль Go: путь из go.mod и его каталог.
type module struct {
	path, dir string
}

// findModule ищет go.mod от dir вверх по дереву.
func findModule(dir string) (module, bool) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return module{}, false
	}
	for {
		gomod := filepath.Join(dir, "go.mod")
		if data, err := os.ReadFile(gomod); err == nil {
			if p := modfile.ModulePath(data); p != "" {
				return module{path: p, dir: dir}, true
			}
			return module{}, false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return module{}, false
		}
		dir = parent
	}
}

// findWork возвращает модули рабочей области go.work (GOWORK или поиск вверх от dir).
func findWork(dir string) []module {
	work := os.Getenv("GOWORK")
	if work == "off" {
		return nil
	}
	if work == "" {
		d, err := filepath.Abs(dir)
		if err != nil {
			return nil
		}
		for {
			if p := filepath.Join(d, "go.work"); fileExists(p) {
				work = p
				break
			}
			parent := filepath.Dir(d)
			if parent == d {
				return nil
			}
			d = parent
		}
	}
	data, err := os.ReadFile(work)
	if err != nil {
		return nil
	}
	wf, err := modfile.ParseWork(work, data, nil)
	if err != nil {
		return nil
	}
	var mods []module
	for _, u := range wf.Use {
		d := u.Path
		if !filepath.IsAbs(d) {
			d = filepath.Join(filepath.Dir(work), d)
		}
		if m, ok := findModule(d); ok && m.dir == filepath.Clean(d) {
			mods = append(mods, m)
		}
	}
	return mods
}

// modules — известные модули: модуль каталога и модули go.work.
type modules struct {
	list []module
}

func (ms *modules) add(m module) {
	for _, x := range ms.list {
		if x.dir == m.dir {
			return
		}
	}
	ms.list = append(ms.list, m)
	// длинные пути раньше: example.com/a/b должен победить example.com/a
	sort.SliceStable(ms.list, func(i, j int) bool { return len(ms.list[i].path) > len(ms.list[j].path) })
}

// addFor добавляет модуль каталога dir и модули его рабочей области.
func (ms *modules) addFor(dir string) {
	if m, ok := findModule(dir); ok {
		ms.add(m)
	}
	for _, m := range findWork(dir) {
		ms.add(m)
	}
}

// dirOf: каталог пакета по пути импорта, если он принадлежит известному модулю.
func (ms *modules) dirOf(importPath string) string {
	for _, m := range ms.list {
		rel, ok := strings.CutPrefix(importPath, m.path)
		if !ok || (rel != "" && rel[0] != '/') {
			continue
		}
		d := filepath.Join(m.dir, filepath.FromSlash(rel))
		if isDir(d) {
			return d
		}
	}
	return ""
}

// rootOf — каталог модуля для dir ("" — вне модуля).
func (ms *modules) rootOf(dir string) string {
	for _, m := range ms.list {
		if dir == m.dir || strings.HasPrefix(dir, m.dir+string(filepath.Separator)) {
			return m.dir
		}
	}
	return ""
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
