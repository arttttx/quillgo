package main

import (
	"encoding/json"
	"fmt"
	"go/build"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/arttttx/quillgo/transpile"
)

// builder транспилирует qgo-пакеты в порядке зависимостей и ведёт overlay
// для go (сгенерированный код не пишется рядом с исходниками).
type builder struct {
	ctx   build.Context
	tags  string
	tests bool
	mods  modules

	tmp       string
	overlay   map[string]string // путь, который увидит go -> временный файл
	ovFile    string
	ovDirty   bool
	generated map[string][]byte // исходник (.qgo или .go с тегом) -> сгенерированный код
	sites     map[string]map[int]transpile.SiteInfo
	funcs     map[string]map[int]transpile.FuncInfo
	done      map[string]bool
	ok        map[string]bool
	override  map[string][]byte   // содержимое файлов вместо диска (буфер редактора)
	extDeps   map[string][]string // внешний пакет -> пакеты известных модулей среди его зависимостей
	xtests    []xtest             // внешние тест-пакеты, ждущие основных (processAll)

	// skipBackportTargets: foo.go рядом с foo.qgo — цель записи backport
	// (прошлый результат), а не часть пакета.
	skipBackportTargets bool
	// skipPortTargets: foo.qgo рядом с foo.go — цель записи port, исходник — foo.go.
	skipPortTargets bool

	cleanOnce sync.Once
}

func newBuilder(tags string, tests bool) (*builder, error) {
	tmp, err := os.MkdirTemp("", "qgo-")
	if err != nil {
		return nil, err
	}
	tags = withQgoTag(tags)
	ctx := build.Default
	ctx.BuildTags = splitTags(tags)
	b := &builder{
		ctx: ctx, tags: tags, tests: tests, tmp: tmp,
		overlay: map[string]string{}, generated: map[string][]byte{},
		sites: map[string]map[int]transpile.SiteInfo{}, funcs: map[string]map[int]transpile.FuncInfo{},
		done: map[string]bool{}, ok: map[string]bool{}, override: map[string][]byte{},
		extDeps: map[string][]string{},
	}
	if wd, err := os.Getwd(); err == nil {
		b.mods.addFor(wd)
	}
	onCleanup(b.cleanup)
	return b, nil
}

// cleanup удаляет временный каталог (идемпотентно; вызывается и по сигналу).
func (b *builder) cleanup() {
	b.cleanOnce.Do(func() { os.RemoveAll(b.tmp) })
}

func (b *builder) processAll(dirs []string) bool {
	ok := true
	for _, d := range dirs {
		if !b.process(d) {
			ok = false
		}
	}
	// внешние тест-пакеты — после всех основных: их зависимости могут
	// импортировать тестируемый пакет обратно (тестовые варианты go)
	for len(b.xtests) > 0 {
		x := b.xtests[0]
		b.xtests = b.xtests[1:]
		if !b.processGroup(x.dir, x.pkg, x.files) {
			ok = false
			b.ok[x.dir] = false
		}
	}
	return ok
}

// prepareDeps заранее транспилирует qgo-пакеты известных модулей, от которых
// зависит пакет, в том числе транзитивно через обычные Go-пакеты: иначе go list
// не найдёт для них export data.
func (b *builder) prepareDeps(imports []string, self string, seen map[string]bool) bool {
	ok := true
	var external []string
	for _, im := range imports {
		d := b.mods.dirOf(im)
		if d == "" {
			if isExternalPath(im) {
				external = append(external, im)
			}
			continue
		}
		if d == self || seen[d] {
			continue
		}
		seen[d] = true
		if hasQgo(d) {
			if !b.process(d) {
				ok = false
			}
			continue
		}
		var files []transpile.File
		m, _ := filepath.Glob(filepath.Join(d, "*.go"))
		for _, f := range m {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			if src, err := os.ReadFile(f); err == nil {
				files = append(files, transpile.File{Name: f, Src: src})
			}
		}
		if !b.prepareDeps(transpile.Imports(files), self, seen) {
			ok = false
		}
	}
	// внешний модуль может импортировать qgo-пакеты наших модулей
	if deps := b.externalDeps(self, external); len(deps) > 0 {
		if !b.prepareDeps(deps, self, seen) {
			ok = false
		}
	}
	return ok
}

// isExternalPath: путь импорта не из стандартной библиотеки.
func isExternalPath(p string) bool {
	first, _, _ := strings.Cut(p, "/")
	return strings.Contains(first, ".")
}

// externalDeps — пакеты известных модулей среди транзитивных зависимостей
// внешних пакетов pkgs (`go list` без компиляции; результат кэшируется).
func (b *builder) externalDeps(dir string, pkgs []string) []string {
	var todo []string
	for _, p := range pkgs {
		if _, ok := b.extDeps[p]; !ok {
			todo = append(todo, p)
			b.extDeps[p] = nil
		}
	}
	if len(todo) > 0 {
		args := []string{"list", "-e", "-f", "{{.ImportPath}} {{join .Deps \" \"}}"}
		if b.tags != "" {
			args = append(args, "-tags="+b.tags)
		}
		args = append(append(args, "--"), todo...)
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		if out, err := cmd.Output(); err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				f := strings.Fields(line)
				if len(f) == 0 {
					continue
				}
				var local []string
				for _, d := range f[1:] {
					if b.mods.dirOf(d) != "" {
						local = append(local, d)
					}
				}
				b.extDeps[f[0]] = local
			}
		}
	}
	seen := map[string]bool{}
	var res []string
	for _, p := range pkgs {
		for _, d := range b.extDeps[p] {
			if !seen[d] {
				seen[d] = true
				res = append(res, d)
			}
		}
	}
	return res
}

// importer — импортёр для пакета pkg каталога dir с текущим overlay.
// Внешнему тест-пакету (foo_test) нужен тестовый вариант foo: с export_test.go.
func (b *builder) importer(dir, pkg string, imports []string) (transpile.ImporterFunc, error) {
	if strings.HasSuffix(pkg, "_test") {
		return transpile.GoListTestImporter(dir, pkg, imports, b.overlayFile(), b.tags)
	}
	return transpile.GoListImporter(dir, imports, b.overlayFile(), b.tags)
}

// process транспилирует qgo-пакет каталога dir (один раз) и добавляет
// результат в overlay.
func (b *builder) process(dir string) bool {
	if b.done[dir] {
		return b.ok[dir]
	}
	// Пока каталог обрабатывается, он считается успешным: внешний тест-пакет
	// (foo_test) может импортировать пакеты, которые импортируют foo обратно,
	// а основной пакет к этому моменту уже в overlay. Настоящий цикл импорта
	// сообщит go.
	b.done[dir], b.ok[dir] = true, true
	ok := b.processDir(dir)
	b.ok[dir] = ok
	return ok
}

func (b *builder) processDir(dir string) bool {
	b.mods.addFor(dir)

	groups, order, ok := b.gather(dir)
	if !ok {
		return false
	}
	for _, pkg := range order {
		g := groups[pkg]
		if len(g.qgo) == 0 {
			continue
		}
		if strings.HasSuffix(pkg, "_test") {
			b.xtests = append(b.xtests, xtest{dir, pkg, g})
			continue
		}
		if !b.processGroup(dir, pkg, g) {
			ok = false
		}
	}
	return ok
}

// xtest — отложенный внешний тест-пакет каталога.
type xtest struct {
	dir, pkg string
	files    *pkgFiles
}

// processGroup транспилирует один пакет pkg каталога dir и добавляет
// результат в overlay.
func (b *builder) processGroup(dir, pkg string, g *pkgFiles) bool {
	imports := transpile.Imports(g.all())
	if !b.prepareDeps(imports, dir, map[string]bool{}) {
		return false
	}
	imp, err := b.importer(dir, pkg, imports)
	if err != nil {
		failf("%v", err)
		return false
	}
	res := transpile.Package(g.qgo, g.plain, imp)
	if len(res.Diags) > 0 {
		printDiags(res.Diags)
		return false
	}
	names := make([]string, 0, len(res.Generated))
	for name := range res.Generated {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		code := res.Generated[name]
		b.generated[name] = code
		b.sites[name] = res.Sites[name]
		b.funcs[name] = res.Funcs[name]
		target := overlayTarget(name)
		tmp := filepath.Join(b.tmp, fmt.Sprintf("%d_%s", len(b.overlay), filepath.Base(target)))
		if err := os.WriteFile(tmp, code, 0o644); err != nil {
			failf("%v", err)
			return false
		}
		b.overlay[target] = tmp
		b.ovDirty = true
	}
	return true
}

// processModules добавляет в overlay все qgo-пакеты модулей каталогов dirs:
// вложенный go (запущенный тестом через GOFLAGS) может собрать любой пакет
// модуля, например гостевую программу из testdata. Ошибки посторонних пакетов
// не мешают основной команде: их покажет вложенный go, если они ему нужны.
func (b *builder) processModules(dirs []string) {
	roots := map[string]bool{}
	for _, d := range dirs {
		if r := b.moduleRoot(d); r != "" && !roots[r] {
			roots[r] = true
			if t, err := b.resolve([]string{r + "/..."}, qgoTargets); err == nil {
				b.processAll(t.dirs)
			}
		}
	}
}

// pkgFiles — файлы одного пакета каталога.
type pkgFiles struct {
	qgo   []transpile.File // .qgo и .go с ?-синтаксисом под тегом qgo
	plain []transpile.File // обычные .go
}

func (g *pkgFiles) all() []transpile.File {
	return append(append([]transpile.File{}, g.qgo...), g.plain...)
}

// gather собирает файлы каталога по пакетам: основной (+ in-package тесты)
// и внешний _test. Порядок: основной раньше внешнего.
func (b *builder) gather(dir string) (map[string]*pkgFiles, []string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		failf("%v", err)
		return nil, nil, false
	}
	groups := map[string]*pkgFiles{}
	var order []string
	for _, e := range entries {
		n := e.Name()
		isQgo := strings.HasSuffix(n, ".qgo")
		if e.IsDir() || !(isQgo || strings.HasSuffix(n, ".go")) {
			continue
		}
		if strings.HasSuffix(strings.TrimSuffix(strings.TrimSuffix(n, ".qgo"), ".go"), "_test") && !b.tests {
			continue
		}
		path := filepath.Join(dir, n)
		if !transpile.MatchFile(&b.ctx, path) {
			continue
		}
		src, ok := b.override[path]
		if !ok {
			if src, err = os.ReadFile(path); err != nil {
				failf("%v", err)
				return nil, nil, false
			}
		}
		switch {
		case !isQgo && transpile.IsGenerated(src):
			continue // старый результат `qgo gen`; заменяется overlay
		case isQgo && b.skipPortTargets && fileExists(strings.TrimSuffix(path, ".qgo")+".go"):
			continue
		case !isQgo && b.skipBackportTargets && !hasQgoTag(src) && fileExists(strings.TrimSuffix(path, ".go")+".qgo"):
			continue
		}
		pkg := packageName(src)
		g := groups[pkg]
		if g == nil {
			g = &pkgFiles{}
			groups[pkg] = g
			order = append(order, pkg)
		}
		f := transpile.File{Name: path, Src: src}
		switch {
		case isQgo:
			g.qgo = append(g.qgo, f)
		case hasQgoTag(src) && hasQSyntax(path, src):
			g.qgo = append(g.qgo, f) // .go файл с ?-синтаксисом под тегом qgo
		default:
			g.plain = append(g.plain, f)
		}
	}
	sort.SliceStable(order, func(i, j int) bool { // основной пакет раньше внешнего _test
		return !strings.HasSuffix(order[i], "_test") && strings.HasSuffix(order[j], "_test")
	})
	return groups, order, true
}

// hasQSyntax: в файле есть ?-конструкции (или он не транслируется — пусть
// ошибку покажет транспайлер).
func hasQSyntax(path string, src []byte) bool {
	r, err := transpile.Source(src, transpile.Options{Filename: path})
	return err != nil || r.Changed
}

// overlayTarget: путь, под которым go увидит сгенерированный код.
// .qgo -> соседний .qgo.go; .go с ?-синтаксисом подменяется на месте.
func overlayTarget(name string) string {
	if strings.HasSuffix(name, ".go") {
		return name
	}
	return transpile.GeneratedName(name)
}

// overlayFile — путь к JSON overlay для go (пусто, если подменять нечего).
func (b *builder) overlayFile() string {
	if len(b.overlay) == 0 {
		return ""
	}
	if !b.ovDirty && b.ovFile != "" {
		return b.ovFile
	}
	data, err := json.Marshal(map[string]any{"Replace": b.overlay})
	if err != nil {
		return ""
	}
	f := filepath.Join(b.tmp, fmt.Sprintf("overlay%d.json", len(b.overlay)))
	if err := os.WriteFile(f, data, 0o644); err != nil {
		failf("%v", err)
		return ""
	}
	b.ovFile, b.ovDirty = f, false
	return f
}

// moduleRoot — корень модуля каталога dir ("" — неизвестен).
func (b *builder) moduleRoot(dir string) string {
	b.mods.addFor(dir)
	return b.mods.rootOf(dir)
}
