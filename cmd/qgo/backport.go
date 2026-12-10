package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/arttttx/quillgo/transpile"
)

// backportCmd: qgo backport — .qgo в идиоматичный Go.
func backportCmd(args []string) int {
	fs := newFlagSet("backport")
	styleFlag := fs.String("style", "", "style: "+strings.Join(transpile.StyleNames(), ", ")+", or a JSON file (default: .qgo-style.json or elegant)")
	write := fs.Bool("w", false, "write foo.go next to foo.qgo instead of printing")
	force := fs.Bool("f", false, "with -w: overwrite existing .go files")
	remove := fs.Bool("rm", false, "with -w: remove .qgo files after writing")
	tags := fs.String("tags", "", "build tags")
	styles := fs.Bool("styles", false, "print built-in styles as JSON")
	fs.Parse(args)
	if *styles {
		for _, n := range transpile.StyleNames() {
			fmt.Printf("// %s\n%s\n", n, transpile.BuiltinStyles[n].JSON())
		}
		return exitOK
	}
	b, err := newBuilder(*tags, true)
	if err != nil {
		return failf("%v", err)
	}
	defer b.cleanup()
	b.skipBackportTargets = true
	t, err := b.resolve(argsOrDot(fs.Args()), qgoTargets)
	if err != nil {
		return failf("%v", err)
	}
	if !b.processAll(t.dirs) { // проверка и overlay зависимостей
		return exitFailure
	}
	var outs []output // запись — в конце: файлы, записанные посреди прогона, мешали бы зависимым пакетам
	code := exitOK
	for _, dir := range t.dirs {
		style, err := resolveStyle(*styleFlag, dir, b.moduleRoot(dir))
		if err != nil {
			fmt.Fprintln(os.Stderr, "qgo:", err)
			return exitUsage
		}
		groups, order, ok := b.gather(dir)
		if !ok {
			return exitFailure
		}
		fallback := dirHas(dir, ".go", isQgoFallback)
		for _, pkg := range order {
			g := groups[pkg]
			if len(g.qgo) == 0 {
				continue
			}
			imp, err := b.importer(dir, pkg, transpile.Imports(g.all()))
			if err != nil {
				return failf("%v", err)
			}
			res, diags := transpile.Backport(g.qgo, g.plain, imp, style)
			if len(diags) > 0 {
				printDiags(diags)
				code = exitFailure
				continue
			}
			names := make([]string, 0, len(res))
			for n := range res {
				if t.selected(n) {
					names = append(names, n)
				}
			}
			sort.Strings(names)
			for _, n := range names {
				data := res[n]
				if strings.HasSuffix(n, ".go") { // .go с тегом qgo: после backport это обычный Go
					if fallback {
						fmt.Fprintf(os.Stderr, "qgo: %s: kept //go:build qgo because the package has //go:build !qgo fallbacks; remove them and the tag manually\n", relPath(n))
					} else {
						data = dropQgoTag(data)
					}
				}
				outs = append(outs, output{src: n, dst: transpile.BackportName(n), data: data})
			}
		}
	}
	if code != exitOK {
		if *write {
			fmt.Fprintln(os.Stderr, "qgo: nothing written because of the errors above")
		}
		return code
	}
	return emitOutputs(outs, writeOptions{write: *write, force: *force, remove: *remove, inPlaceOK: true})
}

// dropQgoTag убирает строку `//go:build qgo` (ровно такую) из backport-результата.
func dropQgoTag(src []byte) []byte {
	lines := strings.SplitAfter(string(src), "\n")
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t == "//go:build qgo" {
			rest := lines[i+1:]
			if len(rest) > 0 && strings.TrimSpace(rest[0]) == "" {
				rest = rest[1:] // пустая строка после ограничения
			}
			return []byte(strings.Join(lines[:i], "") + strings.Join(rest, ""))
		}
		if strings.HasPrefix(t, "package ") {
			break
		}
	}
	return src
}

// resolveStyle: флаг, иначе .qgo-style.json от каталога пакета вверх до корня
// модуля, иначе elegant.
func resolveStyle(flagVal, dir, modRoot string) (transpile.Style, error) {
	if flagVal != "" {
		return transpile.LoadStyle(flagVal)
	}
	for d := dir; ; d = filepath.Dir(d) {
		if p := filepath.Join(d, ".qgo-style.json"); fileExists(p) {
			return transpile.LoadStyle(p)
		}
		if d == modRoot || filepath.Dir(d) == d {
			break
		}
	}
	return transpile.LoadStyle(transpile.DefaultStyle)
}
