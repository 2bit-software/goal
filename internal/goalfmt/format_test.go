package goalfmt

import "testing"

// enumPreamble is a valid two-variant enum every match fixture below matches over,
// so each source parses (goalfmt formats only well-formed goal).
const enumPreamble = `package app

enum Shape {
	A { n: int }
	B { n: int }
}

`

func TestExpandsSingleLineMatchToOneArmPerLine(t *testing.T) {
	src := enumPreamble + `func pick(a Shape) int {
	return match a { A(x) => x.n  B(x) => x.n }
}
`
	want := enumPreamble + `func pick(a Shape) int {
	return match a {
		A(x) => x.n
		B(x) => x.n
	}
}
`
	got, err := Source(src)
	if err != nil {
		t.Fatalf("Source: %v", err)
	}
	if got != want {
		t.Errorf("match not expanded to one arm per line:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestExpandsNestedMatchArmBody(t *testing.T) {
	src := enumPreamble + `func eq(a Shape, b Shape) bool {
	return match a {
		A(x) => match b { A(y) => x.n == y.n  _ => false }
		B(x) => match b { B(y) => x.n == y.n  _ => false }
	}
}
`
	want := enumPreamble + `func eq(a Shape, b Shape) bool {
	return match a {
		A(x) => match b {
			A(y) => x.n == y.n
			_ => false
		}
		B(x) => match b {
			B(y) => x.n == y.n
			_ => false
		}
	}
}
`
	got, err := Source(src)
	if err != nil {
		t.Fatalf("Source: %v", err)
	}
	if got != want {
		t.Errorf("nested match not expanded:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

func TestAlreadyExpandedMatchIsUnchanged(t *testing.T) {
	src := enumPreamble + `func pick(a Shape) int {
	return match a {
		A(x) => x.n
		B(x) => x.n
	}
}
`
	got, err := Source(src)
	if err != nil {
		t.Fatalf("Source: %v", err)
	}
	if got != src {
		t.Errorf("already-canonical match was reformatted:\n--- got ---\n%s\n--- src ---\n%s", got, src)
	}
}

func TestExpandMatchIsIdempotent(t *testing.T) {
	src := enumPreamble + `func pick(a Shape) int {
	return match a { A(x) => x.n  B(x) => x.n }
}
`
	once, err := Source(src)
	if err != nil {
		t.Fatalf("Source (first): %v", err)
	}
	twice, err := Source(once)
	if err != nil {
		t.Fatalf("Source (second): %v", err)
	}
	if once != twice {
		t.Errorf("Source is not idempotent on a match:\n--- once ---\n%s\n--- twice ---\n%s", once, twice)
	}
}

// TestExpandMatchPreservesArmComment pins that splitting arms onto their own lines
// keeps a comment between arms verbatim (goalfmt rewrites only whitespace; the goal
// parser drops comments, so a byte-faithful pass is the only way they survive).
func TestExpandMatchPreservesArmComment(t *testing.T) {
	src := enumPreamble + `func pick(a Shape) int {
	return match a { A(x) => x.n /* fallthrough */ B(x) => x.n }
}
`
	got, err := Source(src)
	if err != nil {
		t.Fatalf("Source: %v", err)
	}
	if !contains(got, "/* fallthrough */") {
		t.Errorf("arm comment was dropped:\n%s", got)
	}
	// The comment trails arm A; arm B must still begin its own line.
	if !contains(got, "\t\tB(x) => x.n\n") {
		t.Errorf("second arm not on its own line:\n%s", got)
	}
}

// TestNonMatchSourceUnaffected guards that the pass touches nothing when a file has
// no match expression.
func TestNonMatchSourceUnaffected(t *testing.T) {
	src := `package app

func add(a int, b int) int {
	return a + b
}
`
	got, err := Source(src)
	if err != nil {
		t.Fatalf("Source: %v", err)
	}
	if got != src {
		t.Errorf("match-free source was altered:\n--- got ---\n%s\n--- src ---\n%s", got, src)
	}
}

// contains is a tiny substring check kept local so the test file pulls in no imports
// beyond testing.
func contains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
