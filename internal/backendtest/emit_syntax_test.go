package backendtest

import (
	goparser "go/parser"
	gotoken "go/token"
	"testing"

	"goal/internal/backend"
)

// An empty declaration group (`import ()`, `var ()`) is valid Go only with its
// parentheses, so the emitter keeps them; dropping them left a bare `import`.
func TestEmptyDeclarationGroupKeepsParens(t *testing.T) {
	out, err := backend.Transpile("package p\n\nimport ()\n\nconst ()\n\nfunc f() {\n\tvar ()\n}\n")
	if err != nil {
		t.Fatalf("transpile: %v", err)
	}
	if _, err := goparser.ParseFile(gotoken.NewFileSet(), "p.go", out.Go, 0); err != nil {
		t.Fatalf("lowered Go does not parse: %v\n%s", err, out.Go)
	}
}

// A selector on an integer literal (`9 .Ok`) is valid Go, but printed without a space
// the literal lexes as a float (`9.Ok`); the emitter parenthesizes it.
func TestSelectorOnIntegerLiteralParses(t *testing.T) {
	out, err := backend.Transpile("package p\n\nfunc f() {\n\tx := 9 .Ok\n\t_ = x\n}\n")
	if err != nil {
		t.Fatalf("transpile: %v", err)
	}
	if _, err := goparser.ParseFile(gotoken.NewFileSet(), "p.go", out.Go, 0); err != nil {
		t.Fatalf("lowered Go does not parse: %v\n%s", err, out.Go)
	}
}
