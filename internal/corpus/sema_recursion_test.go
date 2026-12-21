package corpus

import (
	"testing"

	"goal/internal/sema"
)

// A struct that holds itself, directly or through another struct, is an invalid
// recursive type go/types reports at the typed stage. The checker must still finish:
// walking such a struct's fields for unset enums once recursed until the stack overflowed,
// killing `goal check`.
func TestSemaFinishesOnRecursiveStructs(t *testing.T) {
	for _, src := range []string{
		"package g\n\ntype g struct{ w g }\n\nfunc f() (t g) {\n\treturn\n}\n",
		"package g\n\ntype a struct{ b b }\n\ntype b struct{ a a }\n\nfunc f() (x a) {\n\treturn\n}\n",
	} {
		if _, err := sema.Analyze(src); err != nil {
			t.Errorf("Analyze(%q): %v", src, err)
		}
	}
}
