package main

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

// modCmd: `qgo mod tidy` учитывает импорты .qgo файлов. go mod tidy не
// поддерживает -overlay, поэтому на время его работы рядом с каждым .qgo
// кладётся заглушка с теми же импортами под отдельным тегом (tidy учитывает
// все теги, сборка такие файлы не видит). Заглушки удаляются при любом
// выходе, в том числе по Ctrl+C. Остальные команды — как go mod.
func modCmd(args []string) int {
	if len(args) == 0 || args[0] != "tidy" {
		return runTool("go", append([]string{"mod"}, args...))
	}
	root := "."
	if wd, err := os.Getwd(); err == nil {
		if m, ok := findModule(wd); ok {
			root = m.dir
		}
	}
	var stubs []string
	removeStubs := func() {
		for _, f := range stubs {
			os.Remove(f)
		}
		stubs = nil
	}
	onCleanup(removeStubs)
	defer removeStubs()
	err := walkPackageDirs(root, func(dir string) {
		m, _ := filepath.Glob(filepath.Join(dir, "*.qgo"))
		for _, path := range m {
			src, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			stub := tidyStub(src)
			if stub == nil {
				continue
			}
			dst := filepath.Join(dir, tidyStubName(path))
			if fileExists(dst) {
				continue // не трогаем чужой файл с таким именем
			}
			if err := os.WriteFile(dst, stub, 0o644); err == nil {
				stubs = append(stubs, dst)
			}
		}
	})
	if err != nil {
		return failf("%v", err)
	}
	return runTool("go", append([]string{"mod"}, args...))
}

// tidyStubName: x.qgo -> zz_qgo_tidy_x.go, x_test.qgo -> zz_qgo_tidy_x_test.go.
func tidyStubName(path string) string {
	return "zz_qgo_tidy_" + strings.TrimSuffix(filepath.Base(path), ".qgo") + ".go"
}

// tidyStub — файл с импортами .qgo для go mod tidy (nil, если импортов нет).
func tidyStub(src []byte) []byte {
	af, err := parser.ParseFile(token.NewFileSet(), "x.qgo", bytes.TrimPrefix(src, bom), parser.ImportsOnly)
	if err != nil || af == nil {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "//go:build qgo_tidy_stub\n\n// Temporary file created by qgo mod tidy. Safe to delete.\n\npackage %s\n\nimport (\n", af.Name.Name)
	n := 0
	for _, im := range af.Imports {
		if im.Path.Value == `"C"` {
			continue
		}
		fmt.Fprintf(&b, "\t_ %s\n", im.Path.Value)
		n++
	}
	if n == 0 {
		return nil
	}
	b.WriteString(")\n")
	return []byte(b.String())
}
