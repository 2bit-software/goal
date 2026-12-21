package corpus

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"goal/internal/parser"
)

// astParser wraps the AST front-end's parser.ParseFile as a [Parser].
var astParser = ParserFunc(func(src string) error {
	_, err := parser.ParseFile(src)
	return err
})

// TestParseGate is the US-024 gate: every unique .goal input referenced by the
// committed corpus manifest (file-mode inputs and every file of each
// package-mode case) MUST parse through the AST front-end with zero errors. The
// test fails loudly, listing every input that does not parse together with its
// error, so a parser regression names exactly which corpus inputs broke. It
// t.Fatalf's if the manifest yields no inputs, so an empty or mis-generated
// manifest cannot masquerade as green.
func TestParseGate(t *testing.T) {
	m, err := Load(manifestPath)
	if err != nil {
		t.Fatalf("Load(%q): %v", manifestPath, err)
	}

	// Collect the unique .goal inputs across all cases, deduped by path
	// (doctest cases share an Input with their transpile twin), sorted for a
	// deterministic, diffable failure listing.
	seen := map[string]bool{}
	var inputs []string
	for _, c := range m.Cases {
		for _, in := range CaseInputs(c) {
			if !seen[in] {
				seen[in] = true
				inputs = append(inputs, in)
			}
		}
	}
	sort.Strings(inputs)

	if len(inputs) == 0 {
		t.Fatalf("manifest %q contains no .goal inputs", manifestPath)
	}

	var failures []string
	for _, in := range inputs {
		src, err := os.ReadFile(filepath.Join(repoRoot, in))
		if err != nil {
			failures = append(failures, in+": read error: "+err.Error())
			continue
		}
		if err := astParser.Parse(string(src)); err != nil {
			failures = append(failures, in+": "+err.Error())
		}
	}

	if len(failures) > 0 {
		t.Errorf("%d of %d corpus inputs failed to parse:\n%s",
			len(failures), len(inputs), strings.Join(failures, "\n"))
	}
}

// An unqualified labeled-argument call is not variant construction — the enum must be
// named (docs/DECISIONS.md, "Construction syntax") — so it is a syntax error rather
// than a construction the backend cannot lower.
func TestParseRejectsUnqualifiedVariantConstruction(t *testing.T) {
	_, err := parser.ParseFile("package p\n\nfunc f() {\n\t_ = Active(since: 1)\n}\n")
	if err == nil || !strings.Contains(err.Error(), "must name its enum") {
		t.Fatalf("err = %v, want the unqualified construction rejected", err)
	}
	if _, err := parser.ParseFile("package p\n\nfunc f() {\n\t_ = Status.Active(since: 1)\n}\n"); err != nil {
		t.Fatalf("qualified construction rejected: %v", err)
	}
	if _, err := parser.ParseFile("package p\n\nfunc f() {\n\t_ = Status.Active(s, at: 1)\n}\n"); err == nil {
		t.Fatal("a construction mixing positional and labeled arguments parsed")
	}
}

// A type argument in type position must be a type, so `Result[0, 0]` is a syntax error
// rather than goal that lowers to Go that does not parse.
func TestParseRejectsNonTypeTypeArgument(t *testing.T) {
	if _, err := parser.ParseFile("package p\n\nfunc f() Result[0, 0] {\n}\n"); err == nil {
		t.Fatal("a non-type type argument parsed")
	}
	if _, err := parser.ParseFile("package p\n\nfunc f() Result[map[string][]byte, error] {\n}\n"); err != nil {
		t.Fatalf("a composite type argument was rejected: %v", err)
	}
}

// A parameter list names every parameter or none, as in Go, so a mixed list is a syntax
// error rather than goal that lowers to Go that does not parse.
func TestParseRejectsMixedParameterNaming(t *testing.T) {
	for _, src := range []string{
		"package p\n\nfunc f(a int, string) {}\n",
		"package p\n\nfunc f() (n int, error) {}\n",
	} {
		if _, err := parser.ParseFile(src); err == nil || !strings.Contains(err.Error(), "mixed named and unnamed") {
			t.Errorf("ParseFile(%q) err = %v, want mixed naming rejected", src, err)
		}
	}
	for _, src := range []string{
		"package p\n\nfunc f(a, b int, s string) (n int, err error) {}\n",
		"package p\n\nfunc f(int, string) (int, error) {}\n",
	} {
		if _, err := parser.ParseFile(src); err != nil {
			t.Errorf("ParseFile(%q) rejected a consistent list: %v", src, err)
		}
	}
}

// A composite-literal spread is `...defaults` or `...derive(src)`, so any other operand
// is a syntax error rather than goal the backend cannot lower.
func TestParseRejectsUnknownSpread(t *testing.T) {
	if _, err := parser.ParseFile("package p\n\nvar x = T{...(0)}\n"); err == nil {
		t.Fatal("a spread of neither defaults nor derive(…) parsed")
	}
	if _, err := parser.ParseFile("package p\n\nvar x = T{1, ...defaults}\n"); err == nil {
		t.Fatal("a spread beside a positional element parsed")
	}
	for _, src := range []string{
		"package p\n\nvar x = T{A: 1, ...defaults}\n",
		"package p\n\nfunc f(s S) T {\n\treturn T{...derive(s)}\n}\n",
	} {
		if _, err := parser.ParseFile(src); err != nil {
			t.Errorf("ParseFile(%q) rejected a valid spread: %v", src, err)
		}
	}
}

// An embedded struct field is a type name or a pointer to one, as in Go, so embedding
// any other type is a syntax error rather than goal that lowers to Go that does not parse.
func TestParseRejectsNonNameEmbeddedField(t *testing.T) {
	if _, err := parser.ParseFile("package p\n\ntype T struct {\n\t[0]int\n}\n"); err == nil {
		t.Fatal("an embedded array type parsed")
	}
	if _, err := parser.ParseFile("package p\n\ntype T struct {\n\t*io.Reader\n\tsync.Mutex\n\tName\n}\n"); err != nil {
		t.Fatalf("a valid embedded field was rejected: %v", err)
	}
}

// A var spec has a type or a value, and a const spec a value unless it repeats the one
// before it, as in Go — so `var A` is a syntax error rather than goal that lowers to Go
// that does not parse.
func TestParseRejectsValuelessDeclarations(t *testing.T) {
	for _, src := range []string{
		"package p\n\nvar A\n",
		"package p\n\nconst A\n",
		"package p\n\nconst (\n\tA = 1\n\tB int\n)\n",
	} {
		if _, err := parser.ParseFile(src); err == nil {
			t.Errorf("ParseFile(%q) accepted a valueless declaration", src)
		}
	}
	for _, src := range []string{
		"package p\n\nvar A int\n",
		"package p\n\nvar A = 1\n",
		"package p\n\nconst (\n\tA = iota\n\tB\n)\n",
	} {
		if _, err := parser.ParseFile(src); err != nil {
			t.Errorf("ParseFile(%q) rejected a valid declaration: %v", src, err)
		}
	}
}
