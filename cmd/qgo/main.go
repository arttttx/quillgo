// Команда qgo — компилятор QuillGo (оператор `?` для Go).
//
//	qgo build   [флаги go build] [пакеты]
//	qgo run     [флаги go run] пакет|файлы [аргументы]
//	qgo test    [флаги go test] [пакеты] [флаги теста]
//	qgo vet     [флаги go vet] [пакеты]
//	qgo install [флаги go install] [пакеты]
//	qgo check   [-tags t] [пакеты]          # только диагностика
//	qgo gen     [-pretty] [пакеты|файлы]    # записать .qgo.go на диск
//	qgo fmt / backport / port / mod tidy / lsp
//
// Пакеты — каталоги, шаблоны с `...` (./..., ./cmd/...) или пути импорта
// текущего модуля. Сгенерированный код не пишется рядом с исходниками: qgo
// передаёт его через `go -overlay`. Ошибки выводятся в позициях .qgo,
// сообщения — без внутренних имён.
//
// Режим «расширения компилятора»: ?-синтаксис прямо в .go файлах,
//
//	go build -toolexec=qgo ./...
package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/arttttx/quillgo/lsp"
	"github.com/arttttx/quillgo/transpile"
)

// Коды выхода.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
	exitSignal  = 130
)

func main() {
	os.Exit(realMain(os.Args[1:]))
}

func realMain(args []string) int {
	transpile.EnsureGoInPath()
	// go build -toolexec=qgo вызывает `qgo /path/to/tool args...`
	if len(args) > 0 && filepath.IsAbs(args[0]) {
		installSignalHandler()
		defer runCleanups()
		return toolexec(args[0], args[1:])
	}
	if len(args) == 0 {
		usage(os.Stderr)
		return exitUsage
	}
	cmd, args := args[0], args[1:]
	if cmd != "lsp" {
		installSignalHandler()
		defer runCleanups()
	}
	switch cmd {
	case "build", "install", "vet", "test", "run", "list":
		return goCommand(cmd, args)
	case "check":
		return checkCmd(args)
	case "gen":
		return genCmd(args)
	case "backport":
		return backportCmd(args)
	case "fmt":
		return fmtCmd(args)
	case "mod":
		return modCmd(args)
	case "port":
		return portCmd(args)
	case "lsp":
		if err := lsp.Run(os.Stdin, os.Stdout, args); err != nil {
			return failf("lsp: %v", err)
		}
		return exitOK
	case "version":
		fmt.Println("qgo", toolHash())
		return exitOK
	case "help", "-h", "-help", "--help":
		usage(os.Stdout)
		return exitOK
	}
	fmt.Fprintf(os.Stderr, "qgo: unknown command %q\n", cmd)
	usage(os.Stderr)
	return exitUsage
}

func usage(w *os.File) {
	fmt.Fprintln(w, `usage: qgo <command> [arguments]

  build, run, test, vet, install, list   as the go command, with .qgo support
  check [-tags t] [-stdin file] [pkgs]   report errors without building
  gen [-pretty] [-stdout] [pkgs|files]   write generated .go files next to sources
  fmt [-l] [-w] [-stdin] [paths]         format .qgo and qgo-tagged .go files (gofmt rules)
  backport [-style s] [-w] [pkgs]        convert .qgo to idiomatic Go (styles: elegant, compact, classic, or JSON)
  port [-w] [-rm] [-main=panic] [pkgs]   convert Go to QuillGo where provably equivalent
  mod tidy [flags]                       go mod tidy that sees imports of .qgo files (other mod commands pass through)
  lsp [-gopls path]                      language server for editors (proxies gopls)
  version

compiler-extension mode (? in .go files):  go build -tags qgo -toolexec=qgo ./...`)
}

// failf печатает "qgo: ..." и возвращает код ошибки.
func failf(format string, args ...any) int {
	fmt.Fprintf(os.Stderr, "qgo: "+format+"\n", args...)
	return exitFailure
}

// ---------------------------------------------------------------- сигналы

var (
	cleanupMu    sync.Mutex
	cleanups     []func()
	childRunning atomic.Bool
	sigOnce      sync.Once
)

// onCleanup регистрирует действие, выполняемое при выходе (в том числе по Ctrl+C):
// удаление временных каталогов, заглушек mod tidy.
func onCleanup(f func()) {
	cleanupMu.Lock()
	defer cleanupMu.Unlock()
	cleanups = append(cleanups, f)
}

func runCleanups() {
	cleanupMu.Lock()
	fs := cleanups
	cleanups = nil
	cleanupMu.Unlock()
	for i := len(fs) - 1; i >= 0; i-- {
		fs[i]()
	}
}

// installSignalHandler: пока работает дочерний процесс (go, компилятор),
// сигнал получает и он — ждём его завершения и убираем за собой обычным
// путём. Если сигнал пришёл во время собственной работы qgo — убираем и выходим.
func installSignalHandler() {
	sigOnce.Do(func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
		go func() {
			for range ch {
				if childRunning.Load() {
					continue
				}
				runCleanups()
				os.Exit(exitSignal)
			}
		}()
	})
}
