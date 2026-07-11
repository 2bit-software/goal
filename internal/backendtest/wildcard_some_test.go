package backendtest

import (
	"strings"
	"testing"

	"goal/internal/backend"
)

// A wildcard `Option.Some(_)` arm discards its payload, so the emitter must
// never declare it. The payload line `<binder> := *o` is only legal when the
// binder is a real name; for the blank `_` it emits `_ := *o`, which is invalid
// Go ("no new variables on left side of :="). The leak only surfaces when the
// arm body contains another blank `_` — a nested wildcard pattern or a
// `for _, v := range` blank — because the elision guard keys off whether the
// body "uses" the binder and a stray `_` in the body reads as a use.
func TestWildcardSomeArmDoesNotDeclareBlankPayload(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "nested match",
			body: "match b { Option.None => {} Option.Some(_) => {} }",
		},
		{
			name: "slice for-range blank",
			body: "for _, v := range xs { total = total + v }",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := `package app

func f(o Option[int], b Option[int], xs []int) int {
	total := 0
	match o {
		Option.None => {}
		Option.Some(_) => { ` + tc.body + ` }
	}
	return total
}
`
			out, err := backend.Transpile(src)
			if err != nil {
				t.Fatalf("transpile failed: %v", err)
			}
			if strings.Contains(out.Go, "_ := *") {
				t.Errorf("wildcard Some(_) arm declared its discarded payload with `_ := *` (invalid Go), got:\n%s", out.Go)
			}
		})
	}
}
