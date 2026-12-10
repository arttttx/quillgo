package transpile

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// EnsureGoInPath находит команду go и, если её нет в PATH, добавляет её
// каталог в PATH текущего процесса (и всех дочерних: go list, gopls).
//
// Редакторы, запущенные не из терминала (macOS: из Dock), передают
// расширениям урезанный PATH без /opt/homebrew/bin или /usr/local/go/bin.
// Без go не работают проверка типов, gopls и сборка.
func EnsureGoInPath() (string, bool) {
	if p, err := exec.LookPath("go"); err == nil {
		return p, true
	}
	exe := "go"
	if runtime.GOOS == "windows" {
		exe = "go.exe"
	}
	var candidates []string
	if r := os.Getenv("GOROOT"); r != "" {
		candidates = append(candidates, filepath.Join(r, "bin", exe))
	}
	// Go, которым собран qgo. `go env GOROOT` здесь недоступен (go не в PATH —
	// ровно тот случай, который мы чиним), поэтому остаётся корень сборки.
	//lint:ignore SA1019 намеренный последний вариант, когда go не найден в PATH
	candidates = append(candidates, filepath.Join(runtime.GOROOT(), "bin", exe))
	home, _ := os.UserHomeDir()
	candidates = append(candidates,
		"/opt/homebrew/bin/go", "/usr/local/go/bin/go", "/usr/local/bin/go", "/usr/bin/go",
		filepath.Join(home, "go", "bin", exe), filepath.Join(home, ".local", "go", "bin", exe),
	)
	if sdk, _ := filepath.Glob(filepath.Join(home, "sdk", "go*", "bin", exe)); len(sdk) > 0 {
		candidates = append(candidates, sdk[len(sdk)-1])
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			os.Setenv("PATH", filepath.Dir(c)+string(os.PathListSeparator)+os.Getenv("PATH"))
			return c, true
		}
	}
	return "", false
}
