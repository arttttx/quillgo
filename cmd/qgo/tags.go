package main

import (
	"bytes"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
)

var bom = []byte("\xef\xbb\xbf")

// buildExpr — выражение //go:build из заголовка файла (nil, если его нет).
func buildExpr(src []byte) constraint.Expr {
	src = bytes.TrimPrefix(src, bom)
	inBlock := false
	for _, line := range strings.Split(string(src), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case inBlock:
			if strings.Contains(line, "*/") {
				inBlock = false
			}
			continue
		case line == "":
			continue
		case strings.HasPrefix(line, "/*"):
			inBlock = !strings.Contains(line, "*/")
			continue
		case strings.HasPrefix(line, "//"):
			if constraint.IsGoBuild(line) {
				if x, err := constraint.Parse(line); err == nil {
					return x
				}
			}
			continue
		}
		return nil // первая строка кода (package): заголовок кончился
	}
	return nil
}

// qgoDependence: (включён с qgo, включён без qgo) при прочих включённых тегах.
func qgoDependence(src []byte) (with, without bool, ok bool) {
	x := buildExpr(src)
	if x == nil {
		return true, true, false
	}
	with = x.Eval(func(string) bool { return true })
	without = x.Eval(func(tag string) bool { return tag != "qgo" })
	return with, without, true
}

// hasQgoTag: файл собирается только с тегом qgo (//go:build qgo, qgo && linux, ...).
// Такие .go файлы могут содержать ?-синтаксис.
func hasQgoTag(src []byte) bool {
	with, without, ok := qgoDependence(src)
	return ok && with && !without
}

// isQgoFallback: файл собирается только без тега qgo (//go:build !qgo) —
// запасная реализация для обычного go build.
func isQgoFallback(src []byte) bool {
	with, without, ok := qgoDependence(src)
	return ok && !with && without
}

// dirHas: в каталоге есть файл с расширением ext, удовлетворяющий pred (nil — любой).
func dirHas(dir, ext string, pred func([]byte) bool) bool {
	m, _ := filepath.Glob(filepath.Join(dir, "*"+ext))
	for _, f := range m {
		if pred == nil {
			return true
		}
		if src, err := os.ReadFile(f); err == nil && pred(src) {
			return true
		}
	}
	return false
}

// hasQgo: каталог — qgo-пакет (есть .qgo или .go с тегом qgo).
func hasQgo(dir string) bool {
	return dirHas(dir, ".qgo", nil) || dirHas(dir, ".go", hasQgoTag)
}

// packageName — имя пакета (разбор останавливается после package, `?` не мешает).
func packageName(src []byte) string {
	f, err := parser.ParseFile(token.NewFileSet(), "", bytes.TrimPrefix(src, bom), parser.PackageClauseOnly)
	if err != nil || f == nil || f.Name == nil {
		return ""
	}
	return f.Name.Name
}
