package typecheck

import (
	"strings"
	"testing"

	"goal/internal/backend"
	"goal/internal/pipeline"
	"goal/internal/project"
)

// genericBox lowers to a blank generic function asserting `*Box[T]` implements Closer —
// generated code with no .goal anchor of its own.
const genericBox = `package p

type Closer interface {
	Close() error
}

type Box[T any] struct implements Closer {
	item T
}

func (b *Box[T]) Close() error {
	return nil
}
`

// lowerAndCheck lowers src as package p, lets plant rewrite the lowered Go (a stand-in
// for a lowering bug; nil plants nothing), and returns the go/types diagnostics.
func lowerAndCheck(t *testing.T, src string, plant func(out *pipeline.PackageOutput)) []Diagnostic {
	t.Helper()
	pkg := &project.Package{
		Dir:   t.TempDir(),
		Name:  "p",
		Files: []project.File{{Path: "x.goal", Name: "x.goal", Src: src}},
	}
	out, err := backend.TranspilePackage(pkg)
	if err != nil {
		t.Fatalf("transpile: %v", err)
	}
	if plant != nil {
		plant(&out)
	}
	p, err := loadLowered(pkg, out, nil)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return goTypeDiags(p)
}

// brokenPrelude adds a shared generated file that does not type-check.
func brokenPrelude(out *pipeline.PackageOutput) {
	out.Files = append(out.Files, pipeline.GoFile{Name: "goal_prelude.go", Go: "package p\n\nfunc goalBroken() int { return \"s\" }\n"})
}

// uninstantiatedAssertion re-plants the generic implements bug: the assertion names
// Box without type arguments.
func uninstantiatedAssertion(out *pipeline.PackageOutput) {
	for i, f := range out.Files {
		out.Files[i].Go = strings.Replace(f.Go, "(*Box[T])(nil)", "Box{}", 1)
	}
}

func lowering(diags []Diagnostic) []Diagnostic {
	var out []Diagnostic
	for _, d := range diags {
		if d.Code == "internal-lowering" {
			out = append(out, d)
		}
	}
	return out
}

// A fault in code the author never wrote is one [internal-lowering] Error, located at a
// .goal position and naming the generated position in its message.
func TestInternalLoweringReportsGeneratedFaults(t *testing.T) {
	cases := []struct {
		name     string
		plant    func(out *pipeline.PackageOutput)
		wantLine int
		wantGen  string
	}{
		// A shared file has no source file of its own: anchored at line 1 of the first.
		{"prelude", brokenPrelude, 1, "goal_prelude.go:3"},
		// A synthesized decl is anchored at the .goal line of the decl before it, the
		// struct whose implements clause it lowers.
		{"synthesized decl", uninstantiatedAssertion, 7, "x.go:"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := lowering(lowerAndCheck(t, genericBox, tc.plant))
			if len(got) != 1 {
				t.Fatalf("want one [internal-lowering], got %v", got)
			}
			d := got[0]
			if d.Pos.Filename != "x.goal" || d.Pos.Line != tc.wantLine {
				t.Errorf("located at %s:%d, want x.goal:%d", d.Pos.Filename, d.Pos.Line, tc.wantLine)
			}
			if !strings.Contains(d.Message, tc.wantGen) {
				t.Errorf("message does not name the generated position %q: %s", tc.wantGen, d.Message)
			}
			if d.Feature != "go-types" {
				t.Errorf("feature = %q, want go-types", d.Feature)
			}
		})
	}
}

// An error the author can fix never reads as a compiler bug: whether it lands in
// generated code (the source map cannot anchor what they wrote there) or explains the
// generated fault by cascading into it.
func TestInternalLoweringSparesAuthorErrors(t *testing.T) {
	cases := []struct {
		name  string
		src   string
		plant func(out *pipeline.PackageOutput)
	}{
		{"clean lowering", genericBox, nil},
		{"author type error masks a generated fault", genericBox + "\nfunc use() int {\n\treturn \"s\"\n}\n", brokenPrelude},
		{"failed import masks a generated fault", "package p\n\nimport _ \"example.invalid/nope\"\n", brokenPrelude},
		{"undefined interface in implements", "package p\n\ntype P struct implements Handler {\n\tid int\n}\n\nfunc (p P) Handle() {}\n", nil},
		{"false implements claim", "package p\n\ntype Closer interface {\n\tClose() error\n}\n\ntype S struct implements Closer {\n\tid int\n}\n", nil},
		{"author's blank decl", "package p\n\nvar _ = 1 + \"a\"\n", nil},
		{"author's duplicate import", "package p\n\nimport (\n\t\"crypto/rand\"\n\t\"math/rand\"\n)\n\nvar X = rand.Int\n", nil},
		{"method named after a generated codec", "package p\n\nenum Kind {\n\tA\n\tB\n}\n\nfunc (k Kind) MarshalText() ([]byte, error) {\n\treturn nil, nil\n}\n", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := lowering(lowerAndCheck(t, tc.src, tc.plant)); len(got) != 0 {
				t.Errorf("author error reported as a compiler bug: %v", got)
			}
		})
	}
}

// An enum payload field's type is the author's even though the lowering declares it in
// the variant's generated struct, so an error in it is their [go-type-error], located at
// the variant, and never a compiler bug.
func TestPayloadTypeErrorIsTheAuthors(t *testing.T) {
	cases := []struct{ name, payload string }{
		{"a function used as a type", "since e"},
		{"a non-generic type instantiated", "since K[int]"},
		{"an invalid map key", "m map[[]int]int"},
		{"an undefined type", "since Missing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := "package p\n\ntype K int\n\nfunc e() {}\n\nenum Status {\n\tPending\n\tActive { " + tc.payload + " }\n}\n"
			diags := lowerAndCheck(t, src, nil)
			if got := lowering(diags); len(got) != 0 {
				t.Fatalf("payload type error reported as a compiler bug: %v", got)
			}
			for _, d := range diags {
				if d.Code == "go-type-error" && d.Pos.Filename == "x.goal" && d.Pos.Line == 9 {
					return
				}
			}
			t.Errorf("no [go-type-error] at the variant x.goal:9; got %v", diags)
		})
	}
}

// The package clause of a goal file's generated Go is the author's own, so an error in it
// is their [go-type-error] at the .goal clause, not a compiler bug.
func TestPackageClauseErrorIsTheAuthors(t *testing.T) {
	diags := lowerAndCheck(t, "package _\n\nfunc f() {}\n", nil)
	if got := lowering(diags); len(got) != 0 {
		t.Fatalf("package clause error reported as a compiler bug: %v", got)
	}
	for _, d := range diags {
		if d.Code == "go-type-error" && d.Pos.Filename == "x.goal" && d.Pos.Line == 1 {
			return
		}
	}
	t.Errorf("no [go-type-error] at the clause x.goal:1; got %v", diags)
}

// //line anchors a const, var or type declaration only by a single name, so an error in
// a grouped or multi-name one sits in generated Go; it is still the author's
// [go-type-error], located at the spec it falls in.
func TestUnanchoredDeclarationErrorIsTheAuthors(t *testing.T) {
	cases := []struct {
		name string
		src  string
		line int
	}{
		{"grouped var", "package p\n\nvar (\n\ta int\n\tb int = \"s\"\n)\n", 5},
		{"multi-name var", "package p\n\nvar a, b int = 1, \"s\"\n", 3},
		{"const typed as itself", "package p\n\nconst (\n\tA A = 0\n\tB\n)\n", 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diags := lowerAndCheck(t, tc.src, nil)
			if got := lowering(diags); len(got) != 0 {
				t.Fatalf("declaration error reported as a compiler bug: %v", got)
			}
			for _, d := range diags {
				if d.Code == "go-type-error" && d.Pos.Filename == "x.goal" && d.Pos.Line == tc.line {
					return
				}
			}
			t.Errorf("no [go-type-error] at x.goal:%d; got %v", tc.line, diags)
		})
	}
}
