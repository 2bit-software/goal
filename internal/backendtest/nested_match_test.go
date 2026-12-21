package backendtest

import (
	"strings"
	"testing"

	"goal/internal/backend"
)

// shapeEnum is the shared enum preamble for the nested-match cases: two
// payload-carrying variants that both expose an `n int` field, so a
// value-position `match` over a Shape has arms of a single shared type (int or
// bool) and is legal to lower anywhere an expression is.
const shapeEnum = `package app

enum Shape {
	A { n: int }
	B { n: int }
}
`

// TestMatchAsCallArgument pins the fix for a value-position `match` used as a
// call argument. The backend previously lowered a MatchExpr only when it was the
// outermost expression of a return/assignment; reached through the general
// expression emitter it fell through to `unsupported expression *ast.MatchExpr`.
func TestMatchAsCallArgument(t *testing.T) {
	src := shapeEnum + `
func id(n int) int { return n }

func pick(a Shape) int {
	return id(match a { Shape.A(x) => x.n  Shape.B(x) => x.n })
}
`
	got := mustTranspile(t, src)
	if !strings.Contains(got, "id(") {
		t.Errorf("expected the call to id(...) to survive lowering, got:\n%s", got)
	}
}

// TestMatchAsMatchArmBody pins the fix for a `match` nested as the body of
// another match arm — the kind-aware structural-equality shape (nodesEqual
// dedup). Both the outer and inner match are value-position and must lower.
func TestMatchAsMatchArmBody(t *testing.T) {
	src := shapeEnum + `
func eq(a Shape, b Shape) bool {
	return match a {
		Shape.A(x) => match b { Shape.A(y) => x.n == y.n  _ => false }
		Shape.B(x) => match b { Shape.B(y) => x.n == y.n  _ => false }
	}
}
`
	out, err := backend.Transpile(src)
	if err != nil {
		t.Fatalf("transpile failed for nested value-position match: %v", err)
	}
	if !strings.Contains(out.Go, "func eq(") {
		t.Errorf("expected eq to be emitted, got:\n%s", out.Go)
	}
}

// TestTopLevelMatchStillLowers guards against a regression: a `match` that is
// the outermost expression of a return already worked and must keep working.
func TestTopLevelMatchStillLowers(t *testing.T) {
	src := shapeEnum + `
func pick(a Shape) int {
	return match a { Shape.A(x) => x.n  Shape.B(x) => x.n }
}
`
	mustTranspile(t, src)
}

// TestTwoMatchArgsHoistDistinctlyInOrder proves two value-position matches in one
// expression each hoist to their own temp, in source (left-to-right) order — the
// first match (over a) is lowered before the second (over b), matching Go's
// argument evaluation order.
func TestTwoMatchArgsHoistDistinctlyInOrder(t *testing.T) {
	src := shapeEnum + `
func id(n int) int { return n }

func sum(a Shape, b Shape) int {
	return id(match a { Shape.A(x) => x.n  Shape.B(x) => x.n }) + id(match b { Shape.A(y) => y.n  Shape.B(y) => y.n })
}
`
	got := mustTranspile(t, src)
	aSwitch := strings.Index(got, "a.Variant.(type)")
	bSwitch := strings.Index(got, "b.Variant.(type)")
	if aSwitch < 0 || bSwitch < 0 {
		t.Fatalf("expected a type-switch per match, got:\n%s", got)
	}
	if aSwitch > bSwitch {
		t.Errorf("expected the match over `a` to lower before the match over `b`, got:\n%s", got)
	}
}

// TestMatchArmBodyReferencesOuterBinding pins the field-export fix: an inner match
// arm body reads a field off the OUTER match arm's payload binding (`x.n`), which
// must export to the generated struct field on the outer guard variable, not stay a
// lowercase field on an undefined name.
func TestMatchArmBodyReferencesOuterBinding(t *testing.T) {
	src := shapeEnum + `
func eq(a Shape, b Shape) bool {
	return match a {
		Shape.A(x) => match b { Shape.A(y) => x.n == y.n  _ => false }
		Shape.B(x) => match b { Shape.B(y) => x.n == y.n  _ => false }
	}
}
`
	got := mustTranspile(t, src)
	if strings.Contains(got, ".n ") || strings.Contains(got, ".n=") || strings.Contains(got, ".n\n") {
		t.Errorf("expected every `.n` field access to export to `.N`, got un-exported access:\n%s", got)
	}
	if !strings.Contains(got, ".N == ") {
		t.Errorf("expected the equality to compare exported fields (`.N == .N`), got:\n%s", got)
	}
}
