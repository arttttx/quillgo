package transpile

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

type annotation struct {
	line, col int
	re        *regexp.Regexp
	matched   bool
}

var (
	annRe    = regexp.MustCompile(`// ERROR(?::(\d+))?((?:\s+"(?:[^"\\]|\\.)*")+)`)
	quotedRe = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
)

func parseAnnotations(t *testing.T, src string) []*annotation {
	var anns []*annotation
	for i, l := range strings.Split(src, "\n") {
		m := annRe.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		col := 0
		if m[1] != "" {
			col, _ = strconv.Atoi(m[1])
		}
		for _, q := range quotedRe.FindAllString(m[2], -1) {
			s := strings.ReplaceAll(q[1:len(q)-1], `\"`, `"`)
			anns = append(anns, &annotation{line: i + 1, col: col, re: regexp.MustCompile(s)})
		}
	}
	return anns
}

// TestErrors: errorcheck по testdata/errors. Каждая диагностика должна быть
// ожидаемой, каждая аннотация — найденной, внутренних имён в сообщениях быть не должно.
func TestErrors(t *testing.T) {
	if testing.Short() {
		t.Skip("slow: go list")
	}
	mod := writeModule(t, "qgoerrs")
	dirs, _ := filepath.Glob("testdata/errors/*")
	for _, d := range dirs {
		name := filepath.Base(d)
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(filepath.Join(d, "main.qgo"))
			if err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(mod, name)
			os.MkdirAll(dst, 0o755)
			path := filepath.Join(dst, "main.qgo")
			os.WriteFile(path, src, 0o644)
			diags := transpileDir(t, mod, dst)
			anns := parseAnnotations(t, string(src))
			if len(anns) == 0 {
				t.Fatal("no annotations")
			}
			for _, dg := range diags {
				if strings.Contains(dg.Msg, "__qgo") && !strings.Contains(dg.Msg, "is reserved by qgo") {
					t.Errorf("internal name leaked: %s", dg)
				}
				if dg.Pos.Filename != path {
					t.Errorf("diagnostic in wrong file %q: %s", dg.Pos.Filename, dg)
					continue
				}
				found := false
				for _, a := range anns {
					if !a.matched && a.line == dg.Pos.Line && (a.col == 0 || a.col == dg.Pos.Column) && a.re.MatchString(dg.Msg) {
						a.matched, found = true, true
						break
					}
				}
				if !found {
					t.Errorf("unexpected diagnostic: %d:%d: %s", dg.Pos.Line, dg.Pos.Column, dg.Msg)
				}
			}
			for _, a := range anns {
				if !a.matched {
					col := ""
					if a.col > 0 {
						col = ":" + strconv.Itoa(a.col)
					}
					t.Errorf("line %d%s: expected error matching %q not reported", a.line, col, a.re)
				}
			}
		})
	}
}
