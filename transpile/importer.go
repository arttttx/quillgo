package transpile

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"go/importer"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// exportLookup открывает export data пакетов по пути импорта.
type exportLookup map[string]string

func (m exportLookup) importer(fset *token.FileSet) types.Importer {
	return importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		f, ok := m[path]
		if !ok || f == "" {
			return nil, fmt.Errorf("package not found or does not build")
		}
		return os.Open(f)
	}).(types.ImporterFrom)
}

// GoListImporter строит импортёр через `go list -export -deps`.
// dir — каталог, в котором запускать go (контекст модуля); overlay и tags
// передаются go list как есть.
func GoListImporter(dir string, imports []string, overlay, tags string) (ImporterFunc, error) {
	list := cleanImports(imports)
	if len(list) == 0 {
		return exportLookup{}.importer, nil
	}
	m, _, err := goListExports(dir, overlay, tags, false, list)
	if err != nil {
		return nil, err
	}
	return m.importer, nil
}

// GoListTestImporter — импортёр для внешнего тест-пакета pkg (package foo_test)
// каталога dir с импортами imports. Тестируемый пакет и зависимости, которые
// его импортируют, берутся в тестовом варианте `foo [foo.test]`: в нём есть
// _test.go файлы самого пакета, в частности export_test.go, открывающий
// внутренности тестам.
//
// Если xtest написан на QuillGo, go list не видит его импортов и не строит
// для них тестовые варианты. Поэтому на время запроса в overlay добавляется
// заглушка `package foo_test` с пустыми импортами всех imports.
func GoListTestImporter(dir, pkg string, imports []string, overlay, tags string) (ImporterFunc, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	var stub strings.Builder
	fmt.Fprintf(&stub, "package %s\n\n", pkg)
	for _, p := range cleanImports(imports) {
		fmt.Fprintf(&stub, "import _ %q\n", p)
	}
	ov, cleanup, err := withOverlayFile(overlay, filepath.Join(abs, "zz_qgo_xtest_imports_test.go"), stub.String())
	if err != nil {
		return nil, err
	}
	defer cleanup()
	m, _, err := goListExports(dir, ov, tags, true, []string{"."})
	if err != nil {
		return nil, err
	}
	return m.importer, nil
}

// withOverlayFile — новый overlay JSON: overlay (может быть пустым) плюс файл
// path с содержимым content. cleanup удаляет временные файлы.
func withOverlayFile(overlay, path, content string) (string, func(), error) {
	replace := map[string]string{}
	if overlay != "" {
		data, err := os.ReadFile(overlay)
		if err != nil {
			return "", nil, err
		}
		var ov struct{ Replace map[string]string }
		if err := json.Unmarshal(data, &ov); err != nil {
			return "", nil, fmt.Errorf("overlay %s: %v", overlay, err)
		}
		for k, v := range ov.Replace {
			replace[k] = v
		}
	}
	tmp, err := os.MkdirTemp("", "qgo-ov-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { os.RemoveAll(tmp) }
	src := filepath.Join(tmp, filepath.Base(path))
	if err := os.WriteFile(src, []byte(content), 0o644); err != nil {
		cleanup()
		return "", nil, err
	}
	replace[path] = src
	data, err := json.Marshal(map[string]any{"Replace": replace})
	if err != nil {
		cleanup()
		return "", nil, err
	}
	ovFile := filepath.Join(tmp, "overlay.json")
	if err := os.WriteFile(ovFile, data, 0o644); err != nil {
		cleanup()
		return "", nil, err
	}
	return ovFile, cleanup, nil
}

// cleanImports — импорты без псевдопакетов C и unsafe, по порядку.
func cleanImports(imports []string) []string {
	var list []string
	for _, p := range imports {
		if p != "C" && p != "unsafe" {
			list = append(list, p)
		}
	}
	sort.Strings(list)
	return list
}

// goListExports запускает `go list -e -export -deps [-test]` и собирает пути
// к export data. Тестовые варианты ("p [q.test]") заменяют обычные; variant
// отмечает пути, взятые из тестового варианта.
func goListExports(dir, overlay, tags string, test bool, pkgs []string) (m exportLookup, variant map[string]bool, err error) {
	args := []string{"list", "-e", "-export", "-deps", "-json=ImportPath,Export"}
	if test {
		args = append(args, "-test")
	}
	if overlay != "" {
		args = append(args, "-overlay="+overlay)
	}
	if tags != "" {
		args = append(args, "-tags="+tags)
	}
	args = append(args, "--")
	args = append(args, pkgs...)
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, nil, fmt.Errorf("go list: %v\n%s", err, stderr.String())
	}
	m, variant = exportLookup{}, map[string]bool{}
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p struct {
			ImportPath, Export string
		}
		if err := dec.Decode(&p); err != nil {
			return nil, nil, err
		}
		path, isVariant := p.ImportPath, false
		if i := strings.Index(path, " ["); i >= 0 {
			path, isVariant = path[:i], true
		}
		switch {
		case isVariant:
			if p.Export != "" {
				m[path], variant[path] = p.Export, true
			}
		case !variant[path]:
			m[path] = p.Export
		}
	}
	return m, variant, nil
}

// ImportCfgImporter строит импортёр из -importcfg компилятора (режим toolexec).
func ImportCfgImporter(path string) (ImporterFunc, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	m := exportLookup{}
	remap := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		verb, rest, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		k, v, ok := strings.Cut(rest, "=")
		if !ok {
			continue
		}
		switch verb {
		case "packagefile":
			m[k] = v
		case "importmap":
			remap[k] = v
		}
	}
	for from, to := range remap {
		if file, ok := m[to]; ok {
			m[from] = file
		}
	}
	return m.importer, sc.Err()
}
