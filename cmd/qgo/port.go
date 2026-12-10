package main

import (
	"fmt"
	"os"
	"sort"

	"github.com/arttttx/quillgo/transpile"
)

// portCmd: qgo port — Go в QuillGo там, где это доказуемо эквивалентно.
func portCmd(args []string) int {
	fs := newFlagSet("port")
	write := fs.Bool("w", false, "write foo.qgo next to foo.go instead of printing")
	force := fs.Bool("f", false, "with -w: overwrite existing .qgo files")
	remove := fs.Bool("rm", false, "with -w: remove the .go files that were converted")
	mainMode := fs.String("main", "", `"panic": also convert log.Fatal(err) in main/init (changes exit behaviour to panic)`)
	tags := fs.String("tags", "", "build tags")
	stats := fs.Bool("stats", false, "print what was converted and why the rest was kept")
	fs.Parse(args)
	if *mainMode != "" && *mainMode != "panic" {
		fmt.Fprintf(os.Stderr, "qgo: -main: unknown mode %q (want \"panic\")\n", *mainMode)
		return exitUsage
	}
	opts := transpile.PortOptions{MainPanic: *mainMode == "panic"}
	b, err := newBuilder(*tags, true)
	if err != nil {
		return failf("%v", err)
	}
	defer b.cleanup()
	b.skipPortTargets = true
	t, err := b.resolve(argsOrDot(fs.Args()), goTargets)
	if err != nil {
		return failf("%v", err)
	}
	// существующие qgo-пакеты нужны для проверки типов зависимостей
	var qgoDirs []string
	for _, d := range t.dirs {
		if hasQgo(d) {
			qgoDirs = append(qgoDirs, d)
		}
	}
	if !b.processAll(qgoDirs) {
		return exitFailure
	}
	var outs []output
	var total transpile.PortStats
	code := exitOK
	for _, dir := range t.dirs {
		groups, order, ok := b.gather(dir)
		if !ok {
			return exitFailure
		}
		for _, pkg := range order {
			g := groups[pkg]
			if len(g.plain) == 0 {
				continue
			}
			imports := transpile.Imports(g.all())
			if !b.prepareDeps(imports, dir, map[string]bool{}) {
				return exitFailure
			}
			imp, err := b.importer(dir, pkg, imports)
			if err != nil {
				return failf("%v", err)
			}
			res, st, diags := transpile.Port(g.plain, g.qgo, imp, opts)
			if len(diags) > 0 {
				printDiags(diags)
				code = exitFailure
				continue
			}
			for file, fst := range st.ByFile {
				if t.selected(file) { // статистика — только по указанным файлам
					addStats(&total, fst)
				}
			}
			var names []string
			for n := range res {
				if t.selected(n) {
					names = append(names, n)
				}
			}
			sort.Strings(names)
			for _, n := range names {
				outs = append(outs, output{src: n, dst: transpile.PortName(n), data: res[n]})
			}
		}
	}
	if *stats {
		printPortStats(total)
	}
	if code != exitOK {
		if *write {
			fmt.Fprintln(os.Stderr, "qgo: nothing written because of the errors above")
		}
		return code
	}
	return emitOutputs(outs, writeOptions{
		write: *write, force: *force, remove: *remove,
		afterWrite: func(o output) {
			// исходный .go и новый .qgo объявляют одно и то же — оставить оба нельзя
			fmt.Fprintf(os.Stderr, "qgo: note: remove %s (or use -rm); it now duplicates %s\n", relPath(o.src), relPath(o.dst))
		},
	})
}

func addStats(total *transpile.PortStats, st transpile.PortStats) {
	total.Candidates += st.Candidates
	total.Converted += st.Converted
	total.Signatures += st.Signatures
	for k, v := range st.Skipped {
		if v <= 0 {
			continue
		}
		if total.Skipped == nil {
			total.Skipped = map[string]int{}
		}
		total.Skipped[k] += v
	}
}

func printPortStats(st transpile.PortStats) {
	fmt.Fprintf(os.Stderr, "qgo port: %d of %d error checks converted to ?, %d functions became ? functions\n", st.Converted, st.Candidates, st.Signatures)
	reasons := make([]string, 0, len(st.Skipped))
	for k := range st.Skipped {
		reasons = append(reasons, k)
	}
	sort.Strings(reasons)
	for _, k := range reasons {
		fmt.Fprintf(os.Stderr, "  kept as Go (%s): %d\n", k, st.Skipped[k])
	}
}
