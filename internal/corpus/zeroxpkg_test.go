package corpus

// Gaps 1 and 2 of docs/checker-hardening.md: the zero-value rule must see a named type
// declared in another file of the package, and a struct or named type of another
// goal-authored package, by its qualified name. Like staledep_test.go this drives
// sema.AnalyzePackageInDirWith with a fake DirResolver, over a .goal-only dependency,
// so no generated Go and no Go toolchain resolution is involved.

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"goal/internal/sema"
)

const (
	zeroDepPath   = "goal/internal/corpus/testdata/zeroxpkg/dep"
	zeroGoDepPath = "goal/internal/corpus/testdata/zeroxpkg/godep"
)

// zeroResolver maps the two zeroxpkg dependency import paths to their fixture dirs.
func zeroResolver(t *testing.T) sema.DirResolver {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("testdata", "zeroxpkg"))
	if err != nil {
		t.Fatal(err)
	}
	return func(p, _ string) (string, error) {
		switch p {
		case zeroDepPath:
			return filepath.Join(root, "dep"), nil
		case zeroGoDepPath:
			return filepath.Join(root, "godep"), nil
		}
		return "", fmt.Errorf("unexpected import %q", p)
	}
}

// analyzeZero runs the checker over srcs and returns every finding, rendered as
// "code: message", across all files.
func analyzeZero(t *testing.T, srcs ...string) []string {
	t.Helper()
	perFile, _, err := sema.AnalyzePackageInDirWith(srcs, t.TempDir(), zeroResolver(t))
	if err != nil {
		t.Fatalf("analyze: %v", err)
	}
	var out []string
	for _, diags := range perFile {
		for _, d := range diags {
			out = append(out, d.Code+": "+d.Message)
		}
	}
	return out
}

// hasFinding reports whether any finding has the code and contains every fragment.
func hasFinding(findings []string, code string, fragments ...string) bool {
	for _, f := range findings {
		if !strings.HasPrefix(f, code+": ") {
			continue
		}
		all := true
		for _, frag := range fragments {
			all = all && strings.Contains(f, frag)
		}
		if all {
			return true
		}
	}
	return false
}

func TestCrossPackageGoalStructLiteral(t *testing.T) {
	const imp = "import \"" + zeroDepPath + "\"\n\n"
	cases := []struct {
		name, body string
		want       []string // fragments of the one finding expected, or nil for clean
		code       string
	}{
		{"omits an exported map", "func f() dep.Def { return dep.Def{Name: \"x\"} }", []string{"`dep.Def{…}`", "`Resources`"}, "unsafe-zero"},
		{"sets every exported unsafe field", "func f() dep.Def { return dep.Def{Name: \"x\", Resources: map[string]string{}} }", nil, ""},
		{"defaults an exported map", "func f() dep.Def { return dep.Def{Name: \"x\", ...defaults} }", []string{"`Resources`"}, "unsafe-default"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := analyzeZero(t, "package consumer\n\n"+imp+tc.body+"\n")
			if tc.want == nil {
				if len(got) != 0 {
					t.Errorf("want no findings, got %q", got)
				}
				return
			}
			if !hasFinding(got, tc.code, tc.want...) {
				t.Errorf("want a [%s] finding with %q, got %q", tc.code, tc.want, got)
			}
			if hasFinding(got, tc.code, "`hidden`") {
				t.Errorf("an unexported field of another package was reported: %q", got)
			}
		})
	}
}

func TestPlainGoStructLiteralNotJudged(t *testing.T) {
	got := analyzeZero(t, "package consumer\n\nimport \""+zeroGoDepPath+"\"\n\nfunc f() godep.Server { return godep.Server{Addr: \":80\"} }\n")
	if len(got) != 0 {
		t.Errorf("a plain-Go struct literal was judged: %q", got)
	}
}

// TestForeignFieldTypesKeepTheirQualifier is probe A.9: a local struct's fields of
// another package's enum and interface are unsafe, and a field of its struct `Cfg`
// stays safe even beside a local interface named `Cfg`.
func TestForeignFieldTypesKeepTheirQualifier(t *testing.T) {
	const src = `package consumer

import "` + zeroDepPath + `"

type Cfg interface { M() }

type local struct {
    k dep.Kind
    r dep.Reader
    c dep.Cfg
    i dep.Index
    n int
}

func mk() local { return local{n: 1} }
`
	got := analyzeZero(t, src)
	for _, field := range []string{"`k`", "`r`", "`i`"} {
		if !hasFinding(got, "unsafe-zero", field) {
			t.Errorf("want [unsafe-zero] for field %s, got %q", field, got)
		}
	}
	if hasFinding(got, "unsafe-zero", "`c`") {
		t.Errorf("field c of struct type dep.Cfg was flagged: %q", got)
	}
}

// TestImportAliasPerFile pins that two files importing one package under different
// names each resolve their own qualifier.
func TestImportAliasPerFile(t *testing.T) {
	a := "package consumer\n\nimport \"" + zeroDepPath + "\"\n\nfunc f() dep.Def { return dep.Def{Name: \"x\"} }\n"
	b := "package consumer\n\nimport d \"" + zeroDepPath + "\"\n\nfunc g() d.Def { return d.Def{Name: \"y\"} }\n"
	got := analyzeZero(t, a, b)
	if !hasFinding(got, "unsafe-zero", "`dep.Def{…}`") || !hasFinding(got, "unsafe-zero", "`d.Def{…}`") {
		t.Errorf("want [unsafe-zero] under both aliases, got %q", got)
	}
}

// TestSiblingFileNamedTypes is gap 2: each unsafe kind of named type, declared in
// another file of the package, is reported when omitted and clean when set.
func TestSiblingFileNamedTypes(t *testing.T) {
	const types = `package h

type Reader interface { Read() string }

enum Mode {
    On
    Off
}

type Index map[string]int

type Hook func()

type Ptr = *int
`
	const holder = `package h

type holder struct {
    remote Reader
    mode   Mode
    idx    Index
    hook   Hook
    p      Ptr
    n      int
}

func omits() holder {
    return holder{n: 1}
}
`
	got := analyzeZero(t, types, holder)
	for _, field := range []string{"`remote`", "`mode`", "`idx`", "`hook`", "`p`"} {
		if !hasFinding(got, "unsafe-zero", field) {
			t.Errorf("want [unsafe-zero] for sibling-typed field %s, got %q", field, got)
		}
	}

	const full = `package h

func sets(r Reader, h Hook, p Ptr) holder {
    return holder{remote: r, mode: Mode.On, idx: Index{}, hook: h, p: p, n: 1}
}
`
	got = analyzeZero(t, types, strings.Replace(holder, "func omits() holder {\n    return holder{n: 1}\n}\n", "", 1), full)
	if len(got) != 0 {
		t.Errorf("a literal setting every field was reported: %q", got)
	}
}

// TestZeroEnumReadInClosureOnce pins that a variable declared inside a function literal
// is judged once, not again as the enclosing function's.
func TestZeroEnumReadInClosureOnce(t *testing.T) {
	const src = `package h

enum Kind {
    A
    B
}

func label(k Kind) string {
    return match k {
        Kind.A => "a"
        Kind.B => "b"
    }
}

func inClosure() func() string {
    return func() string {
        var k Kind
        return label(k)
    }
}
`
	got := analyzeZero(t, src)
	n := 0
	for _, f := range got {
		if strings.HasPrefix(f, "unsafe-zero: `k` of type `Kind`") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("want one finding for k, got %d: %q", n, got)
	}
}
