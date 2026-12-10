package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/arttttx/quillgo/transpile"
)

// goCommand: build/run/test/vet/install/list — транспиляция qgo-пакетов и
// запуск go с -overlay.
func goCommand(cmd string, args []string) int {
	g := parseGoArgs(cmd, args)
	if g.overlay != "" {
		fmt.Fprintln(os.Stderr, "qgo: -overlay is managed by qgo and cannot be combined with it")
		return exitUsage
	}
	if g.chdir != "" {
		if err := os.Chdir(g.chdir); err != nil {
			return failf("-C: %v", err)
		}
	}
	b, err := newBuilder(g.tags, g.tests)
	if err != nil {
		return failf("%v", err)
	}
	defer b.cleanup()
	pkgs := g.pkgs
	if len(pkgs) == 0 {
		pkgs = []string{"."}
	}
	t, err := b.resolve(pkgs, qgoTargets)
	if err != nil {
		return failf("%v", err)
	}
	if !b.processAll(t.dirs) {
		return exitFailure
	}
	argv := []string{cmd}
	if ov := b.overlayFile(); ov != "" {
		argv = append(argv, "-overlay="+ov)
	}
	argv = append(argv, "-tags="+withQgoTag(g.tags))
	argv = append(argv, dropTags(g.flags)...)
	argv = append(argv, pkgsForGo(g.pkgs)...)
	argv = append(argv, g.rest...)
	var env []string
	if cmd == "test" || cmd == "run" {
		// все запрошенные пакеты, не только qgo: запускать go может и обычный тест
		if all, err := b.resolve(pkgs, goTargets); err == nil && importsExec(all.dirs) {
			b.processModules(all.dirs)
		}
		env = childGoFlags(os.Getenv("GOFLAGS"), b.overlayFile(), withQgoTag(g.tags))
	}
	return runToolEnv("go", argv, env)
}

// importsExec: какой-то из пакетов (с тестами) импортирует os/exec — значит,
// может сам запустить go (собрать гостевую программу из testdata и т.п.).
func importsExec(dirs []string) bool {
	for _, d := range dirs {
		var files []transpile.File
		for _, ext := range []string{"*.go", "*.qgo"} {
			m, _ := filepath.Glob(filepath.Join(d, ext))
			for _, f := range m {
				if src, err := os.ReadFile(f); err == nil {
					files = append(files, transpile.File{Name: f, Src: src})
				}
			}
		}
		if slices.Contains(transpile.Imports(files), "os/exec") {
			return true
		}
	}
	return false
}

// childGoFlags — окружение для тестов и программ, которые сами запускают go
// (`go build` гостевой программы, `go run` генератора): через GOFLAGS
// вложенный go получает тот же overlay и тег qgo и видит .qgo-пакеты.
// nil — ничего добавлять не нужно или нельзя (пробел в пути, свой overlay).
func childGoFlags(goflags, overlay, tags string) []string {
	if overlay == "" || strings.ContainsAny(overlay+tags, " \t") || strings.Contains(goflags, "-overlay") {
		return nil
	}
	flags := strings.TrimSpace(goflags + " -overlay=" + overlay)
	if !strings.Contains(goflags, "-tags") {
		flags += " -tags=" + tags
	}
	return []string{"GOFLAGS=" + flags}
}

// pkgsForGo приводит пакеты к виду, понятному go: каталог — с ./ (иначе go
// примет его за путь импорта), .qgo файл — путь к сгенерированному файлу из overlay.
func pkgsForGo(pkgs []string) []string {
	out := make([]string, 0, len(pkgs))
	for _, p := range pkgs {
		switch {
		case strings.HasSuffix(p, ".qgo"):
			p = transpile.GeneratedName(p)
			if !filepath.IsAbs(p) && !strings.HasPrefix(p, ".") {
				p = "." + string(filepath.Separator) + p
			}
		case !isLocalPath(p) && isDir(strings.TrimSuffix(strings.TrimSuffix(p, "..."), "/")) && strings.TrimSuffix(p, "...") != "":
			p = "./" + filepath.ToSlash(p)
		}
		out = append(out, p)
	}
	return out
}

// runTool запускает дочерний процесс с общими stdin/stdout/stderr и
// возвращает его код выхода.
func runTool(name string, args []string) int {
	return runToolEnv(name, args, nil)
}

// runToolEnv — runTool с дополнительными переменными окружения.
func runToolEnv(name string, args, env []string) int {
	c := exec.Command(name, args...)
	if len(env) > 0 {
		c.Env = append(os.Environ(), env...)
	}
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	childRunning.Store(true)
	err := c.Run()
	childRunning.Store(false)
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if code := ee.ExitCode(); code >= 0 {
				return code
			}
			return exitSignal // процесс убит сигналом
		}
		return failf("%v", err)
	}
	return exitOK
}
