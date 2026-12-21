package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// The typed depth stage imports a sibling goal package from its transpiled source
// (typecheck's goal-aware importer), so a call into a sibling with a wrong-typed
// argument surfaces as a located `[go-type-error]` — with no generated Go on disk and
// whatever the working directory (docs/checker-hardening.md, fix B). Before, the
// sibling resolved only from committed generated Go, and only from the module root.
func TestCheckSurfacesCrossPackageGoTypeError(t *testing.T) {
	const mathx = `package mathx

func Double(n int) int {
	return n * 2
}
`
	const mainSrc = `package main

import (
	"fmt"

	"demo/mathx"
)

func main() {
	fmt.Println(mathx.Double("not an int"))
}
`
	dir := goalModule(t, map[string]string{
		"mathx/mathx.goal": mathx,
		"main.goal":        mainSrc,
	})

	// Run from an unrelated directory: no go.mod above it, no generated Go anywhere.
	t.Chdir(t.TempDir())
	var out, errOut bytes.Buffer
	err := run([]string{"check", dir}, &out, &errOut)
	if err == nil {
		t.Fatalf("expected check to fail on the cross-package type error\nstdout: %s\nstderr: %s", out.String(), errOut.String())
	}
	got := errOut.String()
	if !strings.Contains(got, "[go-type-error]") {
		t.Errorf("cross-package type error not surfaced with the [go-type-error] code:\n%s", got)
	}
	// The mismatched argument is located at the call site in main.goal.
	if !strings.Contains(got, "main.goal:") {
		t.Errorf("cross-package diagnostic not located in main.goal:\n%s", got)
	}
	if !strings.Contains(got, "mathx.Double") {
		t.Errorf("diagnostic does not name the sibling callee mathx.Double:\n%s", got)
	}
}

// crossPkgOther is a goal sibling with a named map of structs, used by the elided-
// literal tests below.
const crossPkgOther = `package other

type Def struct {
    Name      string
    Resources map[string]string
}

type Catalog map[string]Def
`

// TestCheckElidedForeignMapNoEmit is gap 5b: elided values in another package's named
// map type check cleanly with no generated Go on disk — no false "missing type in
// composite literal" — and an elided value that omits an unsafe field is reported
// (gap 1's typed half), the same from the module root and from elsewhere.
func TestCheckElidedForeignMapNoEmit(t *testing.T) {
	const clean = `package verdict

import "demo/other"

func full() other.Catalog {
    return other.Catalog{"b": {Name: "y", Resources: map[string]string{}}}
}
`
	dir := goalModule(t, map[string]string{"other/other.goal": crossPkgOther, "verdict/verdict.goal": clean})
	for _, wd := range []string{dir, t.TempDir()} {
		t.Run(filepath.Base(wd), func(t *testing.T) {
			t.Chdir(wd)
			var out, errOut bytes.Buffer
			if err := run([]string{"check", filepath.Join(dir, "verdict")}, &out, &errOut); err != nil {
				t.Errorf("check failed: %v\n%s", err, errOut.String())
			}
		})
	}

	const omits = `package verdict

import "demo/other"

func named() other.Catalog {
    return other.Catalog{"a": {Name: "x"}}
}
`
	dir = goalModule(t, map[string]string{"other/other.goal": crossPkgOther, "verdict/verdict.goal": omits})
	var out, errOut bytes.Buffer
	err := run([]string{"check", filepath.Join(dir, "verdict")}, &out, &errOut)
	if err == nil || !strings.Contains(errOut.String(), "[unsafe-zero] elided literal of `other.Def` omits field `Resources`") {
		t.Errorf("want the elided omission of other.Def reported, got err=%v\n%s", err, errOut.String())
	}
	if strings.Contains(errOut.String(), "missing type in composite literal") {
		t.Errorf("the cascade go-type-error survived:\n%s", errOut.String())
	}
}

// TestCheckDropsCascadeOfUnresolvedImport is the backstop: when an import cannot be
// loaded at all (here a third-party path that does not exist), the elided elements of a
// literal of its type are not reported as "missing type in composite literal".
func TestCheckDropsCascadeOfUnresolvedImport(t *testing.T) {
	const src = `package verdict

import "example.com/nowhere/other"

func named() other.Catalog {
    return other.Catalog{"a": {Name: "x"}}
}
`
	dir := goalModule(t, map[string]string{"verdict/verdict.goal": src})
	var out, errOut bytes.Buffer
	_ = run([]string{"check", filepath.Join(dir, "verdict")}, &out, &errOut)
	if strings.Contains(errOut.String(), "missing type in composite literal") {
		t.Errorf("the cascade of an unresolvable import was reported:\n%s", errOut.String())
	}
}

// TestCheckReportsUnloadableGoalImport pins [depth-import]: a module-local goal
// sibling the depth stage cannot load (it does not transpile) is a Warning in the
// importing package, since every use of it there goes unchecked.
func TestCheckReportsUnloadableGoalImport(t *testing.T) {
	const broken = `package other

type Def struct {
    Name      string
    Resources map[string]string
}

func Make() Def {
    return Def{Name: "x", ...defaults}
}
`
	const user = `package verdict

import "demo/other"

func Get() other.Def {
    return other.Make()
}
`
	dir := goalModule(t, map[string]string{"other/other.goal": broken, "verdict/verdict.goal": user})
	var out, errOut bytes.Buffer
	_ = run([]string{"check", filepath.Join(dir, "verdict")}, &out, &errOut)
	if !strings.Contains(errOut.String(), "warning: [depth-import]") || !strings.Contains(errOut.String(), `"demo/other"`) {
		t.Errorf("want a [depth-import] warning naming demo/other, got:\n%s", errOut.String())
	}
}
