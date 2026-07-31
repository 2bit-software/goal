package corpus

// Feature-12 (derive-convert) sources each un-overridden target field from its
// same-named source field matched CASE-INSENSITIVELY (SYNTAX.md §derive,
// TRANSPILE.md step 2). The motivating case is a generated protobuf message whose
// fields are all exported (`Name`, `Count`) feeding an idiomatic goal struct whose
// fields are unexported (`name`, `count`). These handwritten Go tests (like
// foreignq_test.go) drive the real sema checker and the real backend so a
// regression to case-sensitive matching — which made `...derive` from any foreign
// Go/proto struct impossible — fails loudly.

import (
	"path/filepath"
	"strings"
	"testing"

	"goal/internal/backend"
	"goal/internal/project"
	"goal/internal/sema"
)

// extpkg.Outer has EXPORTED fields (ID, Count); the consumer's target Local has
// UNEXPORTED fields (id, count). A correct case-insensitive fold sources id<-ID and
// count<-Count. The import path resolves to the real fixture dir.
const foldImportPath = "goal/internal/corpus/testdata/extpkg"

const foldConsumerSrc = `package consumer

import ext "goal/internal/corpus/testdata/extpkg"

type Local struct {
	id    string
	count int
}

derive func toLocal(o *ext.Outer) Local
`

// hasUnsourcedField reports whether any diagnostic across the analyzed files
// carries the unsourced-field code.
func hasUnsourcedField(perFile [][]sema.Diagnostic) bool {
	for _, diags := range perFile {
		for _, d := range diags {
			if d.Code == "unsourced-field" {
				return true
			}
		}
	}
	return false
}

// TestDeriveFoldCheckerAcceptsCaseFoldedForeignFields: the checker must NOT flag a
// lowercase target field as unsourced when the foreign source has the same field
// exported — the fields are same-named case-insensitively per the feature-12 spec.
func TestDeriveFoldCheckerAcceptsCaseFoldedForeignFields(t *testing.T) {
	depDir, err := filepath.Abs(filepath.Join("testdata", "extpkg"))
	if err != nil {
		t.Fatal(err)
	}
	perFile, _, err := sema.AnalyzePackageInDirWith([]string{foldConsumerSrc}, filepath.Dir(depDir), resolverTo(foldImportPath, depDir))
	if err != nil {
		t.Fatalf("analyze: %v", err)
	}
	if hasUnsourcedField(perFile) {
		t.Fatalf("case-insensitive derive fold: target `id`/`count` should source from foreign `ID`/`Count`, but the checker reported unsourced-field: %+v", perFile)
	}
}

// TestDeriveFoldEmitsCaseFoldedAssignment: the backend must lower the derive to
// assignments that read the exported source fields into the unexported target
// fields (`out.id = o.ID`, `out.count = o.Count`). The package Dir is a real
// location inside the goal module so the default resolver finds the fixture.
func TestDeriveFoldEmitsCaseFoldedAssignment(t *testing.T) {
	dir, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	pkg := &project.Package{
		Dir:   dir,
		Name:  "consumer",
		Files: []project.File{{Name: "consumer.goal", Src: foldConsumerSrc}},
	}
	out, err := backend.TranspilePackage(pkg)
	if err != nil {
		t.Fatalf("TranspilePackage: %v", err)
	}
	var goSrc strings.Builder
	for _, f := range out.Files {
		goSrc.WriteString(f.Go)
		goSrc.WriteString("\n")
	}
	got := goSrc.String()
	for _, want := range []string{"out.id = o.ID", "out.count = o.Count"} {
		if !strings.Contains(got, want) {
			t.Errorf("emitted Go missing case-folded assignment %q; got:\n%s", want, got)
		}
	}
}
