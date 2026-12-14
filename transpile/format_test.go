package transpile

import (
	"bytes"
	"go/format"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// formattable — все валидные .qgo из тестовых данных и примеров.
func formattable(t *testing.T) []string {
	var files []string
	for _, pat := range []string{"testdata/run/*/*.qgo", "testdata/backport/*/*.qgo", "../examples/*/*.qgo", "testdata/errors/types/*.qgo", "testdata/errors/sites/*.qgo", "testdata/errors/handlers/*.qgo"} {
		m, _ := filepath.Glob(pat)
		files = append(files, m...)
	}
	if len(files) == 0 {
		t.Skip("no inputs")
	}
	return files
}

// TestFormatIdempotentAndSafe: Format успешен, идемпотентен, не меняет
// поток токенов (проверяется внутри Format) и не ломает транспиляцию.
func TestFormatIdempotentAndSafe(t *testing.T) {
	for _, f := range formattable(t) {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		once, err := Format(src)
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		twice, err := Format(once)
		if err != nil {
			t.Errorf("%s: second pass: %v", f, err)
			continue
		}
		if string(once) != string(twice) {
			t.Errorf("%s: not idempotent", f)
		}
		r1, err1 := Source(src, Options{Filename: f})
		r2, err2 := Source(once, Options{Filename: f})
		if (err1 == nil) != (err2 == nil) {
			t.Errorf("%s: formatting changed transpile result: %v vs %v", f, err1, err2)
			continue
		}
		if err1 == nil && len(r1.Sites) != len(r2.Sites) {
			t.Errorf("%s: ? count changed %d -> %d", f, len(r1.Sites), len(r2.Sites))
		}
	}
}

func TestFormatCanonical(t *testing.T) {
	in := "package p\nfunc   f(p string)?  []byte {\n  d:=os.ReadFile(p)?   \"read\"\n  u := db.Get(1)?{\n      sql.ErrNoRows:\n   return nil,ErrX\n  }\n  x := a()?.B()?\n  os.Remove(p)?   ErrRm   // c\n  return d\n}\n"
	want := "package p\n\nfunc f(p string)? []byte {\n\td := os.ReadFile(p)? \"read\"\n\tu := db.Get(1)? {\n\tsql.ErrNoRows:\n\t\treturn nil, ErrX\n\t}\n\tx := a()?.B()?\n\tos.Remove(p)? ErrRm // c\n\treturn d\n}\n"
	got, err := Format([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestFormatOr(t *testing.T) {
	in := "package p\nfunc f(s string)? (int,bool) {\n  n:=strconv.Atoi(s)?   \"msg\"   or   8080,false // c\n  m := g()? ErrX or User{\n      Name:\"g\",\n  }, true\n  return n,m\n}\nfunc h(s string)? int { return strconv.Atoi(s)?   or -1 }\n"
	want := "package p\n\nfunc f(s string)? (int, bool) {\n\tn := strconv.Atoi(s)? \"msg\" or 8080, false // c\n\tm := g()? ErrX or User{\n\t\tName: \"g\",\n\t}, true\n\treturn n, m\n}\nfunc h(s string)? int { return strconv.Atoi(s)? or -1 }\n"
	got, err := Format([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestFormatPlainGo(t *testing.T) {
	got, err := Format([]byte("package p\nfunc f( ) {x:=1;_=x}\n"))
	if err != nil || !strings.Contains(string(got), "x := 1") {
		t.Fatalf("plain Go must be gofmt'ed: %q %v", got, err)
	}
	if _, err := Format([]byte("package p\nfunc f() { x := }\n")); err == nil {
		t.Fatal("syntax error must be reported")
	}
}

func FuzzFormat(f *testing.F) {
	for _, p := range []string{"testdata/run/*/*.qgo", "testdata/backport/*/*.qgo"} {
		m, _ := filepath.Glob(p)
		for _, file := range m {
			if src, err := os.ReadFile(file); err == nil {
				f.Add(src)
			}
		}
	}
	f.Add([]byte("package p\nfunc f()? { g()? { E: } }\n"))
	f.Fuzz(func(t *testing.T, src []byte) {
		out, err := Format(src)
		if err != nil {
			return
		}
		again, err := Format(out)
		if err != nil {
			t.Fatalf("formatted output does not format again: %v\n%s", err, out)
		}
		if err := sameTokens(out, again); err != nil {
			t.Fatalf("second pass changed the code: %v", err)
		}
		// Сам gofmt не всегда идемпотентен (\f и doc-комментарии, метки
		// с пустым оператором...). Требуем побайтовую идемпотентность ровно там,
		// где её даёт gofmt на закодированной форме того же входа.
		toks, err := lex(bytes.TrimPrefix(src, bom))
		if err != nil {
			return
		}
		enc, err := encodeQ(bytes.TrimPrefix(src, bom), toks)
		if err != nil {
			return
		}
		g1, err1 := format.Source(enc)
		g2, err2 := format.Source(g1)
		if err1 != nil || err2 != nil || string(g1) != string(g2) {
			return
		}
		if string(again) != string(out) {
			t.Fatalf("not idempotent:\n%s\n---\n%s", out, again)
		}
	})
}
