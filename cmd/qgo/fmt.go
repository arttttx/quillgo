package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/arttttx/quillgo/transpile"
)

// fmtCmd: qgo fmt — gofmt для .qgo и .go с тегом qgo. Как go fmt, по
// умолчанию переписывает файлы; с -l только перечисляет (как gofmt -l),
// если -w не указан явно.
func fmtCmd(args []string) int {
	fs := newFlagSet("fmt")
	list := fs.Bool("l", false, "list files whose formatting differs")
	write := fs.Bool("w", true, "write result to the source file (default; with -l only when given explicitly)")
	stdin := fs.Bool("stdin", false, "format stdin to stdout (for editors)")
	fs.Parse(args)
	if *list && !flagSet(fs, "w") {
		*write = false
	}
	if *stdin {
		src, err := io.ReadAll(os.Stdin)
		if err != nil {
			return failf("%v", err)
		}
		out, err := transpile.Format(src)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return exitFailure
		}
		os.Stdout.Write(out)
		return exitOK
	}
	files, err := fmtFiles(fs.Args())
	if err != nil {
		return failf("%v", err)
	}
	code := exitOK
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			code = failf("%v", err)
			continue
		}
		out, err := transpile.Format(src)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", relPath(f), err)
			code = exitFailure
			continue
		}
		if bytes.Equal(out, src) {
			continue
		}
		if *list {
			fmt.Println(relPath(f))
		}
		if *write {
			if err := writeFileAtomic(f, out); err != nil {
				code = failf("%v", err)
			}
		}
	}
	return code
}

// fmtFiles: явно указанные файлы и .qgo / .go с тегом qgo из каталогов и шаблонов
// (по умолчанию ./...).
func fmtFiles(args []string) ([]string, error) {
	if len(args) == 0 {
		args = []string{"./..."}
	}
	var files []string
	var patterns []string
	for _, a := range args {
		if isFileArg(a) {
			abs, err := filepath.Abs(a)
			if err != nil {
				return nil, err
			}
			files = append(files, abs)
		} else {
			patterns = append(patterns, a)
		}
	}
	if len(patterns) > 0 {
		b := &builder{}
		if wd, err := os.Getwd(); err == nil {
			b.mods.addFor(wd)
		}
		t, err := b.resolve(patterns, qgoTargets)
		if err != nil {
			return nil, err
		}
		for _, d := range t.dirs {
			m, _ := filepath.Glob(filepath.Join(d, "*.qgo"))
			files = append(files, m...)
			g, _ := filepath.Glob(filepath.Join(d, "*.go"))
			for _, f := range g {
				if src, err := os.ReadFile(f); err == nil && hasQgoTag(src) {
					files = append(files, f)
				}
			}
		}
	}
	sort.Strings(files)
	return files, nil
}

// flagSet: флаг указан в командной строке явно.
func flagSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}
