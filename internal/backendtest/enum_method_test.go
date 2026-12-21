package backendtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// enumMethodFixture is the goal source that declares a sum type carrying
// value-receiver methods (US-001). It lives beside the test so the lowered-source
// assertions and the build-and-run parity check read the same program.
const enumMethodFixture = "../backend/testdata/enummethods/main.goal"

// enumMethodReference is a hand-authored Go program that models the same behaviour
// with an explicit interface + type switch. TestEnumMethodBehaviour asserts the
// transpiled program's stdout matches this reference's stdout.
const enumMethodReference = `package main

import "fmt"

type Shape interface{ isShape() }
type Circle struct{ r float64 }
type Rect struct {
	w, h float64
}

func (Circle) isShape() {}
func (Rect) isShape()   {}

func area(s Shape) float64 {
	switch v := s.(type) {
	case Circle:
		return 3 * v.r * v.r
	case Rect:
		return v.w * v.h
	}
	panic("unreachable")
}

func scaled(s Shape, factor float64) float64 { return area(s) * factor }

func dims(s Shape) (float64, bool) {
	var isRect bool
	switch v := s.(type) {
	case Circle:
		isRect = v.r < 0
	case Rect:
		isRect = v.w >= 0
	}
	return area(s), isRect
}

func main() {
	var c Shape = Circle{2}
	var r Shape = Rect{3, 4}
	cw, cRect := dims(c)
	rw, rRect := dims(r)
	fmt.Printf("%.1f %.1f %.1f %v\n", area(c), scaled(c, 2), cw, cRect)
	fmt.Printf("%.1f %.1f %.1f %v\n", area(r), scaled(r, 2), rw, rRect)
}
`

// TestEnumMethodLowering asserts the lowered Go for an enum with value-receiver
// methods: the enum lowers to its §8.1 box, and each method is one ordinary method on
// the box whose body holds the source body, with no per-variant forwarders.
func TestEnumMethodLowering(t *testing.T) {
	goSrc := mustTranspile(t, readFixture(t, enumMethodFixture))

	if !strings.Contains(goSrc, "type Shape struct{ Variant interface{ isShape() } }") {
		t.Fatalf("no §8.1 box for Shape in lowered source:\n%s", goSrc)
	}
	for _, m := range []string{"func (s Shape) Area() float64", "func (s Shape) Scaled(factor float64) float64", "func (s Shape) Dims() (float64, bool)"} {
		if got := strings.Count(goSrc, m); got != 1 {
			t.Errorf("expected exactly one method %q on the box, found %d:\n%s", m, got, goSrc)
		}
	}
	for _, variant := range []string{"Shape_Circle", "Shape_Rect"} {
		for _, name := range []string{"Area", "Scaled", "Dims"} {
			if fwd := "func (s " + variant + ") " + name; strings.Contains(goSrc, fwd) {
				t.Errorf("unexpected per-variant forwarder %q in lowered source:\n%s", fwd, goSrc)
			}
		}
	}
}

// TestEnumMethodBehaviour builds and runs the transpiled fixture and asserts its
// stdout equals the hand-authored type-switch reference implementation.
func TestEnumMethodBehaviour(t *testing.T) {
	goSrc := mustTranspile(t, readFixture(t, enumMethodFixture))

	got := runGoMain(t, goSrc)
	want := runGoMain(t, enumMethodReference)
	if got != want {
		t.Errorf("transpiled output differs from reference type-switch:\ntranspiled:\n%s\nreference:\n%s", got, want)
	}
}

// readFixture returns the contents of a goal fixture file relative to the test.
func readFixture(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	return string(b)
}

// runGoMain writes a `package main` Go source into an isolated module, runs it, and
// returns its stdout. It fails the test on any build or run error.
func runGoMain(t *testing.T, goSrc string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(goSrc), 0o644); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module enummethodtest\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	cmd := exec.Command("go", "run", ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go run failed: %v\noutput:\n%s\nsource:\n%s", err, out, goSrc)
	}
	return string(out)
}
