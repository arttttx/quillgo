package main

import (
	"flag"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/arttttx/quillgo/transpile"
)

// newFlagSet — набор флагов подкоманды; ошибка разбора — код 2, -h — код 0.
func newFlagSet(name string) *flag.FlagSet {
	return flag.NewFlagSet("qgo "+name, flag.ExitOnError)
}

// argsOrDot — аргументы, по умолчанию текущий каталог.
func argsOrDot(args []string) []string {
	if len(args) == 0 {
		return []string{"."}
	}
	return args
}

// checkCmd: qgo check — только диагностика.
func checkCmd(args []string) int {
	fs := newFlagSet("check")
	tags := fs.String("tags", "", "build tags")
	tests := fs.Bool("test", true, "include _test.qgo files")
	stdinFile := fs.String("stdin", "", "read the content of this file from stdin (unsaved editor buffer)")
	fs.Parse(args)
	b, err := newBuilder(*tags, *tests)
	if err != nil {
		return failf("%v", err)
	}
	defer b.cleanup()
	pkgs := fs.Args()
	if *stdinFile != "" {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return failf("%v", err)
		}
		abs, err := filepath.Abs(*stdinFile)
		if err != nil {
			return failf("%v", err)
		}
		b.override[abs] = data
		if len(pkgs) == 0 {
			pkgs = []string{filepath.Dir(abs)}
		}
	}
	t, err := b.resolve(argsOrDot(pkgs), qgoTargets)
	if err != nil {
		return failf("%v", err)
	}
	if !b.processAll(t.dirs) {
		return exitFailure
	}
	return exitOK
}

// genCmd: qgo gen — записать (или напечатать) сгенерированный Go.
func genCmd(args []string) int {
	fs := newFlagSet("gen")
	pretty := fs.Bool("pretty", false, "format output with gofmt (no position directives; for reading)")
	tags := fs.String("tags", "", "build tags")
	stdout := fs.Bool("stdout", false, "print generated code instead of writing files")
	fs.Parse(args)
	b, err := newBuilder(*tags, true)
	if err != nil {
		return failf("%v", err)
	}
	defer b.cleanup()
	t, err := b.resolve(argsOrDot(fs.Args()), qgoTargets)
	if err != nil {
		return failf("%v", err)
	}
	if !b.processAll(t.dirs) {
		return exitFailure
	}
	var names []string
	for name := range b.generated {
		// .go с //go:build qgo — исходник: его не перезаписываем
		if strings.HasSuffix(name, ".qgo") && t.selected(name) && inDirs(name, t.dirs) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var outs []output
	for _, name := range names {
		code := b.generated[name]
		if *pretty {
			src, err := os.ReadFile(name)
			if err != nil {
				return failf("%v", err)
			}
			r, err := transpile.Source(src, transpile.Options{Filename: name, Pretty: true, Sites: b.sites[name], Funcs: b.funcs[name]})
			if err != nil {
				return failf("%v", err)
			}
			code = r.Code
		}
		outs = append(outs, output{src: name, dst: transpile.GeneratedName(name), data: code})
	}
	if *stdout {
		for _, o := range outs {
			os.Stdout.Write(o.data)
		}
		return exitOK
	}
	// gen перезаписывает свои же сгенерированные файлы без -f
	return emitOutputs(outs, writeOptions{write: true, force: true})
}

// inDirs: файл лежит в одном из каталогов (зависимости, обработанные попутно,
// не записываются).
func inDirs(name string, dirs []string) bool {
	d := filepath.Dir(name)
	for _, x := range dirs {
		if x == d {
			return true
		}
	}
	return false
}
