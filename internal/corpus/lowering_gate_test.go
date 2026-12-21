package corpus

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	goalparser "goal/internal/parser"
	"goal/internal/project"
	"goal/internal/typecheck"
)

// TestCorpusHasNoInternalLowering is the translation-validation gate: every corpus input
// that lowers must lower to Go whose generated code type-checks, so the typed depth stage
// reports no [internal-lowering] for any case. A case that does not lower (a deliberate
// checker error the backend refuses) is skipped: Load reports that as a transpile
// failure, which is not what this gate judges.
func TestCorpusHasNoInternalLowering(t *testing.T) {
	m, err := Load(manifestPath)
	if err != nil {
		t.Fatalf("Load(%q): %v", manifestPath, err)
	}
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	shared := typecheck.NewImporters()
	lowered := 0
	for _, c := range m.Cases {
		pkg, err := casePackage(root, c)
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		diags, err := typecheck.GoTypesChecker{Shared: shared}.Check(pkg)
		if err != nil {
			continue
		}
		lowered++
		for _, d := range diags {
			if d.Code == "internal-lowering" {
				t.Errorf("%s: %s", c.ID, d)
			}
		}
	}
	// Most of the corpus lowers; a gate that lowered almost nothing would pass vacuously.
	if lowered < len(m.Cases)/2 {
		t.Fatalf("only %d of %d corpus cases lowered — the gate is not exercising the corpus", lowered, len(m.Cases))
	}
}

// casePackage reads a corpus case's goal source as the package the typed depth stage
// loads: its own directory, the name its package clause declares, and only the case's
// files (a corpus directory holds many unrelated single-file cases).
func casePackage(root string, c Case) (*project.Package, error) {
	paths := CaseInputs(c)
	pkg := &project.Package{Dir: filepath.Join(root, filepath.Dir(filepath.FromSlash(paths[0])))}
	for _, rel := range paths {
		full := filepath.Join(root, filepath.FromSlash(rel))
		src, err := os.ReadFile(full)
		if err != nil {
			return nil, err
		}
		pkg.Files = append(pkg.Files, project.File{Path: full, Name: filepath.Base(full), Src: string(src)})
	}
	f, err := goalparser.ParseFile(pkg.Files[0].Src)
	if err != nil || f.Name == nil {
		return nil, fmt.Errorf("read package clause of %s: %v", paths[0], err)
	}
	pkg.Name = f.Name.Name
	return pkg, nil
}
