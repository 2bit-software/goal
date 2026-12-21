package corpus

import (
	"fmt"
	"go/build"
	"go/format"
	goparser "go/parser"
	gotoken "go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"

	goalast "goal/internal/ast"
	"goal/internal/backend"
	"goal/internal/goalfmt"
	"goal/internal/lexer"
	goalparser "goal/internal/parser"
	"goal/internal/project"
	"goal/internal/sema"
	"goal/internal/token"
	"goal/internal/typecheck"
)

// FuzzPipeline drives goal source through every compiler stage and holds each stage to
// what it promises, so an input that breaks a promise is a compiler bug:
//
//	(a) the lexer, parser and checker never panic;
//	(b) parsed, lexically well-formed source formats idempotently and keeps its token
//	    stream (goalfmt's contract; it refuses malformed source);
//	(c) a checker-clean input — no diagnostic at all — lowers: backend.Transpile does not
//	    fail (the exit-3 ICE class);
//	(d) that lowered Go parses with go/parser and survives go/format;
//	(e) the typed depth stage reports no [internal-lowering]: generated code type-checks.
//
// It does not require the lowered Go to type-check: `x := undefinedThing + 1` is
// checker-clean and correctly reported as [go-type-error] by the depth stage.
// Every corpus input seeds it, so `go test` replays them all. Run `task fuzz` to fuzz.
func FuzzPipeline(f *testing.F) {
	for _, src := range corpusSeeds(f) {
		f.Add(src)
	}
	dir := f.TempDir()
	var shared *typecheck.Importers
	runs := 0
	f.Fuzz(func(t *testing.T, src string) {
		if runs%importerReuse == 0 {
			shared = fuzzImporters()
		}
		runs++
		checkPipeline(t, src, shared, dir)
	})
}

// importerReuse is how many inputs one importer serves. Sharing it caches the standard
// library across inputs, but its FileSet keeps every file it loads (about 700 bytes an
// input), so a worker rebuilds it this often to keep a long run's memory flat.
const importerReuse = 10000

// fuzzImporters is a fresh depth-stage importer that loads only the standard library.
func fuzzImporters() *typecheck.Importers {
	imps := typecheck.NewImporters()
	imps.Imp = stdlibOnly{next: imps.Imp}
	return imps
}

// checkPipeline runs src through every stage, failing t on the first broken promise.
// Oracle (a) needs no check of its own: a panic in any stage fails the target.
func checkPipeline(t *testing.T, src string, shared *typecheck.Importers, dir string) {
	_, lexErrs := lexer.Scan(src)
	file, err := goalparser.ParseFile(src)
	if err != nil || file.Name == nil {
		return
	}
	if len(lexErrs) == 0 && !checkFormat(t, src) {
		return
	}
	diags, err := sema.Analyze(src)
	if err != nil {
		fail(t, src, "source that parses failed the checker's own parse: %v", err)
		return
	}
	if len(diags) == 0 {
		checkLowers(t, src, file)
	}
	checkNoInternalLowering(t, src, file, shared, dir)
}

// checkFormat is oracle (b). It reports whether src kept goalfmt's promise.
func checkFormat(t *testing.T, src string) bool {
	once, err := goalfmt.Source(src)
	if err != nil {
		fail(t, src, "goalfmt rejected source the parser accepts: %v", err)
		return false
	}
	twice, err := goalfmt.Source(once)
	if err != nil {
		fail(t, src, "goalfmt output does not parse: %v\n--- formatted ---\n%s", err, once)
		return false
	}
	if twice != once {
		fail(t, src, "goalfmt is not idempotent\n--- once ---\n%s\n--- twice ---\n%s", once, twice)
		return false
	}
	if diff := tokenDiff(src, once); diff != "" {
		fail(t, src, "goalfmt changed the token stream: %s\n--- formatted ---\n%s", diff, once)
		return false
	}
	return true
}

// tokenDiff describes the first token where a and b lex differently, or "" when their
// token streams (kinds and spellings; positions aside) are identical. A comment is
// compared without its lines' trailing whitespace, which goalfmt strips by design (as
// gofmt does); every other token, string literals included, must match exactly.
func tokenDiff(a, b string) string {
	ta, tb := lexer.Tokens(a), lexer.Tokens(b)
	for i := 0; i < len(ta) && i < len(tb); i++ {
		if ta[i].Kind != tb[i].Kind || tokenText(ta[i]) != tokenText(tb[i]) {
			return fmt.Sprintf("token %d: %s %q became %s %q", i, ta[i].Kind, ta[i].Lit, tb[i].Kind, tb[i].Lit)
		}
	}
	if len(ta) != len(tb) {
		return fmt.Sprintf("%d tokens became %d", len(ta), len(tb))
	}
	return ""
}

// tokenText is t's spelling as tokenDiff compares it.
func tokenText(t token.Token) string {
	if t.Kind != token.COMMENT && t.Kind != token.DOC_COMMENT {
		return t.Lit
	}
	lines := strings.Split(t.Lit, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t\r")
	}
	return strings.Join(lines, "\n")
}

// checkLowers is oracles (c) and (d), for a checker-clean src parsed as file.
func checkLowers(t *testing.T, src string, file *goalast.File) {
	out, err := backend.Transpile(src)
	if err != nil {
		if note := knownGapNote(err.Error(), file); note != "" {
			t.Logf("known gap: %s", note)
			return
		}
		fail(t, src, "checker-clean source does not lower (an ICE): %v", err)
		return
	}
	checkGoSource(t, src, "lowered Go", out.Go)
	if out.Test != "" {
		checkGoSource(t, src, "doctest sidecar", out.Test)
	}
}

// checkGoSource is oracle (d) for goSrc, what src lowered to.
func checkGoSource(t *testing.T, src, what, goSrc string) {
	if _, err := goparser.ParseFile(gotoken.NewFileSet(), "out.go", goSrc, goparser.ParseComments); err != nil {
		fail(t, src, "%s does not parse: %v\n--- %s ---\n%s", what, err, what, goSrc)
		return
	}
	if _, err := format.Source([]byte(goSrc)); err != nil {
		fail(t, src, "%s does not survive go/format: %v\n--- %s ---\n%s", what, err, what, goSrc)
	}
}

// checkNoInternalLowering is oracle (e). Source that does not lower is skipped: Load
// reports that as an error, and oracle (c) judges it.
func checkNoInternalLowering(t *testing.T, src string, file *goalast.File, shared *typecheck.Importers, dir string) {
	pkg := &project.Package{
		Dir:   dir,
		Name:  file.Name.Name,
		Files: []project.File{{Path: filepath.Join(dir, "fuzz.goal"), Name: "fuzz.goal", Src: src}},
	}
	diags, err := typecheck.GoTypesChecker{Shared: shared}.Check(pkg)
	if err != nil {
		return
	}
	for _, d := range diags {
		if d.Code != "internal-lowering" {
			continue
		}
		failure := fmt.Sprintf("%s:%d: [%s] %s", d.Pos.Filename, d.Pos.Line, d.Code, d.Message)
		if note := knownGapNote(failure, file); note != "" {
			t.Logf("known gap: %s", note)
			return
		}
		fail(t, src, "%s", failure)
		return
	}
}

// fail reports a broken promise about src. It fails t, unless GOAL_FUZZ_SURVEY names a
// directory: then it appends the failure's first line and src to a file there (one per
// fuzz worker process) and the run goes on, so one run lists every failing class rather
// than stopping at the first (`GOAL_FUZZ_SURVEY=/tmp/survey task fuzz`).
func fail(t *testing.T, src, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	dir := os.Getenv("GOAL_FUZZ_SURVEY")
	if dir == "" {
		t.Fatal(msg)
	}
	first, _, _ := strings.Cut(msg, "\n")
	name := filepath.Join(dir, fmt.Sprintf("survey-%d.txt", os.Getpid()))
	out, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("survey: %v", err)
	}
	defer out.Close()
	fmt.Fprintf(out, "%s\n\t%q\n", first, src)
}

// stdlibOnly is the fuzz run's importer: it loads standard-library packages and refuses
// every other path at once. Any other path would send the source importer to `go list`,
// far too slow per input; a refused import reads as "could not import", which the depth
// stage tolerates and which keeps oracle (e) from judging a partial typed view.
type stdlibOnly struct {
	next types.Importer
}

// Import implements types.Importer.
func (s stdlibOnly) Import(path string) (*types.Package, error) {
	return s.ImportFrom(path, "", 0)
}

// ImportFrom implements types.ImporterFrom.
func (s stdlibOnly) ImportFrom(path, dir string, mode types.ImportMode) (*types.Package, error) {
	if !inGOROOT(path) {
		return nil, fmt.Errorf("fuzz: %q is not a standard-library package", path)
	}
	if from, ok := s.next.(types.ImporterFrom); ok {
		return from.ImportFrom(path, dir, mode)
	}
	return s.next.Import(path)
}

// inGOROOT reports whether path names a package directory of the standard library.
func inGOROOT(path string) bool {
	if path == "" || strings.HasPrefix(path, "/") || strings.Contains(path, "..") || strings.Contains(path, "\\") {
		return false
	}
	fi, err := os.Stat(filepath.Join(build.Default.GOROOT, "src", filepath.FromSlash(path)))
	return err == nil && fi.IsDir()
}

// corpusSeeds returns the source of every goal file the corpus manifest names, once each.
func corpusSeeds(f *testing.F) []string {
	m, err := Load(manifestPath)
	if err != nil {
		f.Fatalf("Load(%q): %v", manifestPath, err)
	}
	seen := map[string]bool{}
	var seeds []string
	for _, c := range m.Cases {
		for _, rel := range CaseInputs(c) {
			if seen[rel] {
				continue
			}
			seen[rel] = true
			src, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
			if err != nil {
				f.Fatalf("read seed %s: %v", rel, err)
			}
			seeds = append(seeds, string(src))
		}
	}
	return seeds
}
