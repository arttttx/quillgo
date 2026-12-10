package lsp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/build"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/arttttx/quillgo/transpile"
)

// debounce — задержка перегенерации после правки.
const debounce = 150 * time.Millisecond

// doc — документ QuillGo (.qgo или .go с //go:build qgo).
type doc struct {
	path   string
	uri    string // URI для редактора (как он его прислал)
	tagged bool   // .go с тегом qgo: gopls видит сгенерированный код под тем же путём
	open   bool   // открыт в редакторе
	text   []byte

	genURI     string // URI, под которым документ знает gopls
	gen        []byte
	genVersion int
	genOpen    bool
	m          *mapper
	stale      bool // gen построен не по текущему тексту

	qgoDiags   []transpile.Diagnostic
	goplsDiags []map[string]any // уже в координатах исходника

	goodText []byte // текст последней успешной проверки типов
	sites    map[int]transpile.SiteInfo
	funcs    map[int]transpile.FuncInfo
}

type dirState struct {
	timer  *time.Timer
	impKey string
	imp    transpile.ImporterFunc
	deps   map[string]bool // локальные qgo-каталоги, от которых зависит
}

// ---------------------------------------------------------------- классификация файлов

func isQgoFile(path string, content []byte) bool {
	if strings.HasSuffix(path, ".qgo") {
		return true
	}
	return strings.HasSuffix(path, ".go") && hasQgoTag(content)
}

// hasQgoTag: в //go:build файла есть тег qgo (не !qgo).
func hasQgoTag(src []byte) bool {
	for _, line := range strings.Split(string(src), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "package ") {
			return false
		}
		if c, ok := strings.CutPrefix(line, "//go:build "); ok {
			for _, f := range strings.FieldsFunc(c, func(r rune) bool {
				return !(r == '_' || r == '!' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
			}) {
				if f == "qgo" {
					return true
				}
			}
		}
	}
	return false
}

func hasQgoDir(dir string) bool {
	if m, _ := filepath.Glob(filepath.Join(dir, "*.qgo")); len(m) > 0 {
		return true
	}
	m, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	for _, f := range m {
		if b, err := os.ReadFile(f); err == nil && hasQgoTag(b) {
			return true
		}
	}
	return false
}

func pkgName(src []byte) string {
	for _, line := range strings.Split(string(bytes.TrimPrefix(src, bom)), "\n") {
		if f := strings.Fields(line); len(f) >= 2 && f[0] == "package" {
			return strings.TrimSuffix(f[1], ";")
		}
	}
	return ""
}

var buildCtx = func() build.Context {
	c := build.Default
	c.BuildTags = append(c.BuildTags, "qgo")
	return c
}()

// qgoDepDirs возвращает каталоги qgo-пакетов модуля, от которых зависит
// пакет, в том числе транзитивно через обычные Go-пакеты модуля.
func qgoDepDirs(imports []string, modPath, modDir, self string) []string {
	if modPath == "" {
		return nil
	}
	var out []string
	seen := map[string]bool{self: true}
	var walk func([]string)
	walk = func(imps []string) {
		for _, im := range imps {
			rel, ok := strings.CutPrefix(im, modPath)
			if !ok || (rel != "" && rel[0] != '/') {
				continue
			}
			dep := filepath.Join(modDir, filepath.FromSlash(rel))
			if seen[dep] {
				continue
			}
			seen[dep] = true
			if hasQgoDir(dep) {
				out = append(out, dep)
				continue
			}
			var files []transpile.File
			m, _ := filepath.Glob(filepath.Join(dep, "*.go"))
			for _, f := range m {
				if strings.HasSuffix(f, "_test.go") {
					continue
				}
				if src, err := os.ReadFile(f); err == nil {
					files = append(files, transpile.File{Name: f, Src: src})
				}
			}
			walk(transpile.Imports(files))
		}
	}
	walk(imports)
	return out
}

// module возвращает путь и каталог модуля, содержащего dir.
func (s *Server) module(dir string) (string, string) {
	for d := dir; ; d = filepath.Dir(d) {
		if v, ok := s.mods[d]; ok {
			return v[0], v[1]
		}
		if b, err := os.ReadFile(filepath.Join(d, "go.mod")); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if f := strings.Fields(line); len(f) >= 2 && f[0] == "module" {
					p := strings.Trim(f[1], `"`)
					s.mods[d] = [2]string{p, d}
					return p, d
				}
			}
			return "", ""
		}
		if filepath.Dir(d) == d {
			return "", ""
		}
	}
}

// ---------------------------------------------------------------- документы

func (s *Server) ensureDoc(path string) *doc {
	if d := s.docs[path]; d != nil {
		return d
	}
	d := &doc{path: path, uri: pathToURI(path)}
	if b, err := os.ReadFile(path); err == nil {
		d.text = b
	}
	genPath := transpile.GeneratedName(path)
	if strings.HasSuffix(path, ".go") {
		d.tagged, genPath = true, path
	}
	d.genURI = pathToURI(genPath)
	s.docs[path] = d
	s.byGen[genPath] = d
	return d
}

// dropDoc убирает документ, файл которого исчез с диска: закрывает его
// сгенерированный код в gopls и в overlay (иначе остались бы фантомные объявления).
func (s *Server) dropDoc(d *doc) {
	if d.genOpen && s.gopls != nil {
		s.gopls.notify("textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": d.genURI}})
	}
	genPath := uriToPath(d.genURI)
	if tmp, ok := s.overlay[genPath]; ok {
		os.Remove(tmp)
		delete(s.overlay, genPath)
		s.ovVer++
		s.ovFile = ""
	}
	delete(s.docs, d.path)
	delete(s.byGen, genPath)
	if s.lastCmp == d {
		s.lastCmp = nil
	}
	s.client.notify("textDocument/publishDiagnostics", map[string]any{"uri": d.uri, "diagnostics": []any{}})
}

// schedule откладывает перегенерацию каталога. Под s.mu.
func (s *Server) schedule(dir string) {
	ds := s.dirState(dir)
	if ds.timer != nil {
		ds.timer.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(debounce, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if ds.timer != t || s.exiting.Load() {
			return // таймер переназначен, выполнен flush'ем или сервер выходит
		}
		ds.timer = nil
		s.regenDir(dir, map[string]bool{})
	})
	ds.timer = t
}

// flush выполняет отложенную перегенерацию сразу (перед запросом). Под s.mu.
func (s *Server) flush(dir string) {
	ds := s.dirState(dir)
	if ds.timer != nil {
		ds.timer.Stop()
		ds.timer = nil
		s.regenDir(dir, map[string]bool{})
	}
}

func (s *Server) dirState(dir string) *dirState {
	ds := s.dirs[dir]
	if ds == nil {
		ds = &dirState{deps: map[string]bool{}}
		s.dirs[dir] = ds
	}
	return ds
}

func (s *Server) dirKnown(dir string) bool {
	for p := range s.docs {
		if filepath.Dir(p) == dir {
			return true
		}
	}
	return false
}

// pkgFiles — файлы пакета каталога: qgo-документы и обычный Go.
type pkgFiles struct{ qgo, plain []transpile.File }

// collect читает файлы каталога по пакетам (основной раньше внешнего _test).
// Открытые документы берутся из редактора, остальные — с диска.
func (s *Server) collect(dir string) (map[string]*pkgFiles, []string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, false
	}
	groups := map[string]*pkgFiles{}
	var order []string
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !(strings.HasSuffix(n, ".qgo") || strings.HasSuffix(n, ".go")) {
			continue
		}
		path := filepath.Join(dir, n)
		var src []byte
		d := s.docs[path]
		if d != nil && d.open {
			src = d.text
		} else {
			b, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			src = b
			if d != nil {
				d.text = b
			}
		}
		qgo := isQgoFile(path, src)
		if strings.HasSuffix(n, ".go") && transpile.IsGenerated(src) {
			continue // результат `qgo gen`: gopls увидит наш overlay под тем же именем
		}
		if !qgo && !transpile.MatchFile(&buildCtx, path) {
			continue
		}
		pkg := pkgName(src)
		g := groups[pkg]
		if g == nil {
			g = &pkgFiles{}
			groups[pkg] = g
			order = append(order, pkg)
		}
		f := transpile.File{Name: path, Src: src}
		if qgo {
			s.ensureDoc(path).text = src
			g.qgo = append(g.qgo, f)
		} else {
			g.plain = append(g.plain, f)
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		return !strings.HasSuffix(order[i], "_test") && strings.HasSuffix(order[j], "_test")
	})
	return groups, order, true
}

// regenDir транспилирует qgo-пакеты каталога (сначала локальные
// qgo-зависимости) и обновляет документы в gopls. Под s.mu.
func (s *Server) regenDir(dir string, visiting map[string]bool) {
	if visiting[dir] {
		return
	}
	visiting[dir] = true
	ds := s.dirState(dir)

	// документы, файлы которых исчезли (удалены или переименованы)
	for _, d := range s.docs {
		if filepath.Dir(d.path) == dir && !d.open {
			if _, err := os.Stat(d.path); err != nil {
				s.dropDoc(d)
			}
		}
	}
	groups, order, ok := s.collect(dir)
	if !ok {
		return
	}
	modPath, modDir := s.module(dir)
	changedAny := false
	for _, pkg := range order {
		if s.regenPackage(dir, ds, groups[pkg], pkg, modPath, modDir, visiting) {
			changedAny = true
		}
	}
	for _, d := range s.docs {
		if filepath.Dir(d.path) == dir {
			s.publish(d)
		}
	}
	if changedAny {
		// зависимые каталоги: их проверка типов могла измениться
		for other, ods := range s.dirs {
			if other != dir && ods.deps[dir] && !visiting[other] {
				s.schedule(other)
			}
		}
	}
}

// regenPackage транспилирует один пакет каталога. Возвращает, изменился ли
// сгенерированный код хотя бы одного документа.
func (s *Server) regenPackage(dir string, ds *dirState, g *pkgFiles, pkg, modPath, modDir string, visiting map[string]bool) bool {
	if len(g.qgo) == 0 {
		return false
	}
	all := append(append([]transpile.File{}, g.qgo...), g.plain...)
	imports := transpile.Imports(all)
	hasLocal := false
	for _, dep := range qgoDepDirs(imports, modPath, modDir, dir) {
		hasLocal = true
		ds.deps[dep] = true
		if _, known := s.dirs[dep]; !known || !s.dirKnown(dep) {
			s.regenDir(dep, visiting)
		}
	}
	key := strings.Join(imports, ",") + "|" + pkg
	xtest := strings.HasSuffix(pkg, "_test") // тестовый вариант пакета зависит от overlay
	if hasLocal || xtest {
		key += "#" + strconv.Itoa(s.ovVer)
	}
	if ds.imp == nil || ds.impKey != key {
		var imp transpile.ImporterFunc
		var err error
		if xtest {
			imp, err = transpile.GoListTestImporter(dir, pkg, imports, s.overlayFile(), "qgo")
		} else {
			imp, err = transpile.GoListImporter(dir, imports, s.overlayFile(), "qgo")
		}
		if err != nil {
			s.logger.Printf("importer: %v", err)
			s.warnOnce("importer", fmt.Sprintf("QuillGo: type checking is unavailable (%v). Diagnostics may be incomplete.", firstLine(err.Error())))
			imp = nil
		}
		ds.imp, ds.impKey = imp, key
	}
	typed := ds.imp != nil
	res := &transpile.PackageResult{}
	if typed {
		res = transpile.Package(g.qgo, g.plain, ds.imp)
	}
	changed := false
	for _, f := range g.qgo {
		d := s.docs[f.Name]
		if !typed && bytes.Equal(d.goodText, f.Src) {
			continue // проверка типов недоступна: не стираем уже показанные ошибки
		}
		if typed {
			d.qgoDiags = nil
		}
		for _, dg := range res.Diags {
			if dg.Pos.Filename == f.Name && !strings.Contains(dg.Msg, "internal error: generated code does not parse") {
				d.qgoDiags = append(d.qgoDiags, dg)
			}
		}
		code, ok := res.Generated[f.Name]
		if ok && len(res.Diags) == 0 {
			d.goodText = append([]byte(nil), f.Src...)
			d.sites, d.funcs = res.Sites[f.Name], res.Funcs[f.Name]
		}
		if !ok {
			// ошибки в файле: сгенерированный код всё равно нужен gopls
			// (подсказки при наборе), поэтому — нестрогая транспиляция
			opts := transpile.Options{Filename: f.Name}
			if bytes.Equal(d.goodText, f.Src) {
				opts.Sites, opts.Funcs = d.sites, d.funcs
			}
			lenient, err := transpile.SourceLenient(f.Src, opts)
			if lenient == nil {
				d.stale = true
				s.logger.Printf("lenient %s: %v", f.Name, err)
				continue
			}
			code = lenient
			if err != nil && len(d.qgoDiags) == 0 {
				d.qgoDiags = append(d.qgoDiags, toDiagList(f.Name, err)...)
			}
		}
		d.stale = false
		if s.updateGen(d, f.Src, code) {
			changed = true
		}
	}
	return changed
}

// updateGen обновляет сгенерированный код документа в gopls и overlay для go list.
func (s *Server) updateGen(d *doc, src, code []byte) bool {
	d.m = newMapper(d.path, src, code)
	if bytes.Equal(d.gen, code) && d.genOpen {
		return false
	}
	d.gen = code
	d.genVersion++
	d.goplsDiags = nil // относились к прежнему коду; gopls пришлёт новые
	if s.gopls != nil {
		if !d.genOpen {
			s.gopls.notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{
				"uri": d.genURI, "languageId": "go", "version": d.genVersion, "text": string(code)}})
			d.genOpen = true
		} else {
			s.gopls.notify("textDocument/didChange", map[string]any{
				"textDocument":   map[string]any{"uri": d.genURI, "version": d.genVersion},
				"contentChanges": []any{map[string]any{"text": string(code)}},
			})
		}
	}
	target := uriToPath(d.genURI)
	tmp, ok := s.overlay[target]
	if !ok {
		tmp = filepath.Join(s.tmp, fmt.Sprintf("%x_%s", len(s.overlay), filepath.Base(target)))
	}
	if os.WriteFile(tmp, code, 0o644) == nil {
		s.overlay[target] = tmp
		s.ovVer++
		s.ovFile = ""
	}
	return true
}

func (s *Server) overlayFile() string {
	if len(s.overlay) == 0 {
		return ""
	}
	if s.ovFile != "" {
		return s.ovFile
	}
	data, _ := json.Marshal(map[string]any{"Replace": s.overlay})
	p := filepath.Join(s.tmp, fmt.Sprintf("overlay%d.json", s.ovVer))
	if os.WriteFile(p, data, 0o644) != nil {
		return ""
	}
	s.ovFile = p
	return p
}

// scanWorkspace открывает в gopls все qgo-пакеты рабочей области, чтобы
// обычный Go мог их импортировать, а переходы вели в .qgo.
func (s *Server) scanWorkspace() {
	if s.rootPath == "" {
		return
	}
	var dirs []string
	filepath.WalkDir(s.rootPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		n := d.Name()
		if path != s.rootPath && (n == "vendor" || n == "testdata" || n == "node_modules" || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_")) {
			return filepath.SkipDir
		}
		if len(dirs) < 500 && hasQgoDir(path) {
			dirs = append(dirs, path)
		}
		return nil
	})
	for _, dir := range dirs {
		if s.exiting.Load() {
			return
		}
		s.mu.Lock()
		if !s.dirKnown(dir) {
			s.regenDir(dir, map[string]bool{})
		}
		s.mu.Unlock()
	}
}
