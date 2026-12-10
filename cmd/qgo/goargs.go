package main

import (
	"strings"
)

// valueFlags — флаги go, принимающие значение отдельным аргументом (`-o out`).
var valueFlags = map[string]bool{
	"o": true, "p": true, "C": true, "tags": true, "ldflags": true, "gcflags": true, "asmflags": true,
	"gccgoflags": true, "buildmode": true, "compiler": true, "installsuffix": true, "mod": true,
	"modfile": true, "overlay": true, "pkgdir": true, "toolexec": true, "exec": true, "pgo": true,
	"coverpkg": true, "covermode": true, "coverprofile": true, "cpuprofile": true, "memprofile": true,
	"blockprofile": true, "mutexprofile": true, "trace": true, "outputdir": true, "run": true,
	"bench": true, "benchtime": true, "count": true, "cpu": true, "parallel": true, "timeout": true,
	"skip": true, "list": true, "shuffle": true, "fuzz": true, "fuzztime": true, "fuzzminimizetime": true,
	"vettool": true, "vet": true, "f": true, "memprofilerate": true, "blockprofilerate": true,
	"mutexprofilefraction": true,
}

// goArgs — разобранная командная строка go-подкоманды.
type goArgs struct {
	flags   []string // флаги go (до пакетов), без -C
	pkgs    []string // пакеты (каталоги/шаблоны/файлы)
	rest    []string // аргументы программы (run), флаги теста и -args (test)
	tags    string
	tests   bool
	overlay string
	chdir   string // -C dir: выполняется самим qgo (go требует -C первым флагом)
}

func flagName(a string) (name, val string, hasVal bool) {
	name = strings.TrimLeft(a, "-")
	if k := strings.IndexByte(name, '='); k >= 0 {
		return name[:k], name[k+1:], true
	}
	return name, "", false
}

// isFileArg: аргумент `go run`/`go build` — файл, а не пакет.
func isFileArg(a string) bool {
	return strings.HasSuffix(a, ".go") || strings.HasSuffix(a, ".qgo")
}

func parseGoArgs(cmd string, args []string) goArgs {
	var g goArgs
	g.tests = cmd == "test" || cmd == "vet"
	flagsDone := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" && !flagsDone && len(g.pkgs) == 0 {
			flagsDone = true // конец флагов, как у пакета flag: дальше — позиционные
			continue
		}
		if !flagsDone && strings.HasPrefix(a, "-") && a != "-" {
			name, val, hasVal := flagName(a)
			if cmd == "run" && len(g.pkgs) > 0 { // флаги после пакета — аргументы программы
				g.rest = append(g.rest, args[i:]...)
				break
			}
			if cmd == "test" && name == "args" { // всё после -args — тестовому бинарнику
				g.rest = append(g.rest, args[i:]...)
				break
			}
			var taken []string
			taken = append(taken, a)
			if !hasVal && valueFlags[name] && i+1 < len(args) {
				i++
				val = args[i]
				taken = append(taken, val)
			}
			switch name {
			case "C":
				g.chdir = val
				continue
			case "tags":
				g.tags = val
			case "overlay":
				g.overlay = val
			}
			if len(g.pkgs) > 0 {
				g.rest = append(g.rest, taken...)
			} else {
				g.flags = append(g.flags, taken...)
			}
			continue
		}
		if cmd == "run" && len(g.pkgs) > 0 {
			// go run a.go b.go args: подряд идущие файлы — часть программы
			if isFileArg(g.pkgs[0]) && isFileArg(a) {
				g.pkgs = append(g.pkgs, a)
				continue
			}
			g.rest = append(g.rest, args[i:]...)
			break
		}
		g.pkgs = append(g.pkgs, a)
	}
	return g
}

// dropTags убирает -tags пользователя (qgo передаёт объединённый список).
func dropTags(flags []string) []string {
	var out []string
	for i := 0; i < len(flags); i++ {
		name, _, hasVal := flagName(flags[i])
		if name == "tags" {
			if !hasVal {
				i++
			}
			continue
		}
		out = append(out, flags[i])
	}
	return out
}

// withQgoTag добавляет тег сборки qgo: файлы с //go:build qgo собираются
// только через qgo, а с //go:build !qgo — только обычным go.
func withQgoTag(tags string) string {
	for _, t := range splitTags(tags) {
		if t == "qgo" {
			return tags
		}
	}
	if strings.TrimSpace(tags) == "" {
		return "qgo"
	}
	return "qgo," + tags
}

func splitTags(tags string) []string {
	return strings.FieldsFunc(tags, func(r rune) bool { return r == ',' || r == ' ' })
}
