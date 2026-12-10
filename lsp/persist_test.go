package lsp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDiagnosticsPersist: ошибка типов (declared and not used) не должна
// пропадать со временем: после поздних публикаций gopls, сохранения файла и
// фонового сканирования рабочей области.
func TestDiagnosticsPersist(t *testing.T) {
	if testing.Short() {
		t.Skip("needs gopls")
	}
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module persist\n\ngo 1.22\n",
		"main.qgo": `package main

import (
	"fmt"
	"strconv"
)

func parse(s string)? int {
	unused := 42
	n := strconv.Atoi(s)?
	return n
}

func main()? {
	fmt.Println(parse("1")?)
}
`,
		"lib/lib.qgo": "package lib\n\nimport \"strconv\"\n\nfunc N(s string)? int { return strconv.Atoi(s)? }\n",
	}
	for name, src := range files {
		p := filepath.Join(root, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(src), 0o644)
	}
	cl := startClient(t, root)
	if _, err := cl.request("initialize", map[string]any{"rootUri": pathToURI(root), "capabilities": map[string]any{},
		"workspaceFolders": []any{map[string]any{"uri": pathToURI(root), "name": "p"}}}); err != nil {
		t.Fatal(err)
	}
	cl.c.notify("initialized", map[string]any{})
	uri := cl.open(filepath.Join(root, "main.qgo"), "qgo")
	has := func(ds []map[string]any) bool {
		for _, d := range ds {
			if m, _ := d["message"].(string); strings.Contains(m, "declared and not used: unused") {
				return true
			}
		}
		return false
	}
	cl.waitDiags(uri, has)
	cl.c.notify("textDocument/didSave", map[string]any{"textDocument": map[string]any{"uri": uri}})
	for i := 0; i < 8; i++ {
		time.Sleep(time.Second)
		cl.mu.Lock()
		d := cl.diags[uri]
		cl.mu.Unlock()
		if !has(d) {
			t.Fatalf("diagnostic disappeared after %ds: %v", i+1, d)
		}
	}
}

// TestDiagnosticsPersistWhileTyping: посимвольный ввод (с промежуточными
// невалидными состояниями) — итоговая ошибка должна остаться.
func TestDiagnosticsPersistWhileTyping(t *testing.T) {
	if testing.Short() {
		t.Skip("needs gopls")
	}
	root := t.TempDir()
	base := "package main\n\nimport (\n\t\"fmt\"\n\t\"strconv\"\n)\n\nfunc parse(s string)? int {\n\tn := strconv.Atoi(s)?\n\treturn n\n}\n\nfunc main()? {\n\tfmt.Println(parse(\"1\")?)\n}\n"
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module typing\n\ngo 1.22\n"), 0o644)
	path := filepath.Join(root, "main.qgo")
	os.WriteFile(path, []byte(base), 0o644)
	cl := startClient(t, root)
	if _, err := cl.request("initialize", map[string]any{"rootUri": pathToURI(root), "capabilities": map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	cl.c.notify("initialized", map[string]any{})
	uri := cl.open(path, "qgo")
	cl.waitDiags(uri, func(ds []map[string]any) bool { return len(ds) == 0 })

	insert := "\tunused := strconv.Itoa(1)\n"
	at := strings.Index(base, "\tn := ")
	for k := 1; k <= len(insert); k++ {
		text := base[:at] + insert[:k] + base[at:]
		cl.c.notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": k + 1},
			"contentChanges": []any{map[string]any{"text": text}},
		})
		time.Sleep(40 * time.Millisecond)
	}
	has := func(ds []map[string]any) bool {
		for _, d := range ds {
			if m, _ := d["message"].(string); strings.Contains(m, "declared and not used: unused") {
				return true
			}
		}
		return false
	}
	cl.waitDiags(uri, has)
	for i := 0; i < 8; i++ {
		time.Sleep(time.Second)
		cl.mu.Lock()
		d := cl.diags[uri]
		cl.mu.Unlock()
		if !has(d) {
			t.Fatalf("diagnostic disappeared after %ds: %v", i+1, d)
		}
	}
}

// TestDiagnosticsWithoutGoInPATH: VS Code, запущенный из Dock (macOS),
// передаёт расширениям PATH без каталога с go. Сервер должен сам найти go,
// и ошибки не должны пропадать.
func TestDiagnosticsWithoutGoInPATH(t *testing.T) {
	if testing.Short() || os.Getenv("QGO_TEST_SERVER_PATH") != "" {
		t.Skip()
	}
	t.Setenv("QGO_TEST_SERVER_PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	TestDiagnosticsPersist(t)
}

// TestNoGoplsCommands: команды gopls (gopls.add_dependency и т.д.) не должны
// доходить до клиента — иначе официальное расширение Go падает с
// "command 'gopls.add_dependency' already exists".
func TestNoGoplsCommands(t *testing.T) {
	if testing.Short() {
		t.Skip("needs gopls")
	}
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "go.mod"), []byte("module c\n\ngo 1.22\n"), 0o644)
	cl := startClient(t, root)
	res, rerr := cl.request("initialize", map[string]any{"rootUri": pathToURI(root), "capabilities": map[string]any{
		"workspace": map[string]any{"executeCommand": map[string]any{"dynamicRegistration": true}}}})
	if rerr != nil {
		t.Fatal(rerr)
	}
	if strings.Contains(string(res), "executeCommandProvider") || strings.Contains(string(res), "gopls.add_dependency") {
		t.Fatalf("initialize result exposes gopls commands: %s", res)
	}
}
