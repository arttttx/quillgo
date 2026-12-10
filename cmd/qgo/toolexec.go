package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/arttttx/quillgo/transpile"
)

var (
	toolHashOnce sync.Once
	toolHashVal  string
)

// toolHash — короткий хеш исполняемого файла qgo (часть ID инструмента для
// кеша сборки: новая версия qgo не получит устаревшие объекты из кеша).
func toolHash() string {
	toolHashOnce.Do(func() {
		toolHashVal = "unknown"
		exe, err := os.Executable()
		if err != nil {
			return
		}
		f, err := os.Open(exe)
		if err != nil {
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return
		}
		toolHashVal = hex.EncodeToString(h.Sum(nil))[:12]
	})
	return toolHashVal
}

// toolexec: go build -toolexec=qgo вызывает `qgo /path/to/tool args...` для
// каждого инструмента. Перехватывается только compile.
func toolexec(tool string, args []string) int {
	isCompile := strings.TrimSuffix(filepath.Base(tool), ".exe") == "compile"
	if !isCompile {
		return runTool(tool, args)
	}
	if len(args) >= 1 && strings.HasPrefix(args[0], "-V") {
		return compileVersion(tool, args)
	}
	args, tmp, err := compileArgs(args)
	if tmp != "" {
		onCleanup(func() { os.RemoveAll(tmp) })
	}
	if err != nil {
		var ds transpile.Diagnostics
		if errors.As(err, &ds) {
			for _, d := range ds {
				fmt.Fprintln(os.Stderr, d)
			}
			return exitFailure
		}
		return failf("%v", err)
	}
	return runTool(tool, args)
}

// compileVersion подмешивает хеш qgo в версию компилятора: так кеш сборки
// Go учитывает версию транспайлера.
func compileVersion(tool string, args []string) int {
	out, err := exec.Command(tool, args...).Output()
	if err != nil {
		return runTool(tool, args)
	}
	fmt.Println(stampVersion(strings.TrimRight(string(out), "\r\n"), toolHash()))
	return exitOK
}

// stampVersion добавляет хеш qgo в вывод `compile -V=full`, сохраняя формат,
// который разбирает go: "compile version <ver> [... buildID=<id>]". Для
// релизов go берёт ID из поля версии, для devel — из последнего поля buildID=.
func stampVersion(line, hash string) string {
	f := strings.Fields(line)
	if len(f) < 3 || f[1] != "version" {
		return line + " qgo=" + hash
	}
	if f[2] == "devel" {
		if last := len(f) - 1; strings.HasPrefix(f[last], "buildID=") {
			f[last] += "+qgo." + hash
			return strings.Join(f, " ")
		}
		return line + " buildID=qgo." + hash
	}
	f[2] += "-qgo." + hash
	return strings.Join(f, " ")
}

// compileArgs подменяет .go файлы с ?-синтаксисом транслированными копиями.
// Возвращает аргументы и временный каталог (его нужно удалить).
func compileArgs(args []string) ([]string, string, error) {
	var qgo, plain []transpile.File
	idx := map[string]int{}
	importcfg := ""
	for i, a := range args {
		if a == "-importcfg" && i+1 < len(args) {
			importcfg = args[i+1]
		} else if v, ok := strings.CutPrefix(a, "-importcfg="); ok {
			importcfg = v
		}
		if strings.HasPrefix(a, "-") || !strings.HasSuffix(a, ".go") {
			continue
		}
		src, err := os.ReadFile(a)
		if err != nil {
			continue
		}
		abs, err := filepath.Abs(a)
		if err != nil {
			return nil, "", err
		}
		f := transpile.File{Name: abs, Src: src}
		// быстрый путь: без символа ? файл заведомо обычный Go (почти вся stdlib)
		if bytes.IndexByte(src, '?') < 0 {
			plain = append(plain, f)
			continue
		}
		if r, err := transpile.Source(src, transpile.Options{Filename: abs}); err != nil || r.Changed {
			qgo = append(qgo, f)
			idx[abs] = i
		} else {
			plain = append(plain, f)
		}
	}
	if len(qgo) == 0 {
		return args, "", nil
	}
	var imp transpile.ImporterFunc
	if importcfg != "" {
		var err error
		if imp, err = transpile.ImportCfgImporter(importcfg); err != nil {
			return nil, "", err
		}
	}
	res := transpile.Package(qgo, plain, imp)
	if len(res.Diags) > 0 {
		return nil, "", res.Diags
	}
	tmp, err := os.MkdirTemp("", "qgo-")
	if err != nil {
		return nil, "", err
	}
	out := append([]string(nil), args...)
	for name, code := range res.Generated {
		dst := filepath.Join(tmp, fmt.Sprintf("%d_%s", idx[name], filepath.Base(name)))
		if err := os.WriteFile(dst, code, 0o644); err != nil {
			return nil, tmp, err
		}
		out[idx[name]] = dst
	}
	return out, tmp, nil
}
