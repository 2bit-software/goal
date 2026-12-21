package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestHeaderPreludeAfterAssignmentRuns pins a `?` in an if init that directly follows
// an assignment or an arm's payload alias. The lowering opens a block there, so the
// generated Go has `x := y` followed by a bare `{` on the next line, which package
// mode re-parses for its source map; that must read as two statements, as in Go.
func TestHeaderPreludeAfterAssignmentRuns(t *testing.T) {
	const src = `package main

import "errors"
import "fmt"

func gi(i int) Result[int, error] {
	if i < 0 {
		return Result.Err(errors.New("neg"))
	}
	return Result.Ok(i)
}

func viaAssign(i int) Result[int, error] {
	a := i
	if x := gi(a)?; x > 3 {
		return Result.Ok(x)
	}
	return Result.Ok(0)
}

func viaArm(i int) Result[int, error] {
	match gi(i) {
		Result.Ok(n) => {
			if x := gi(n)?; x > 3 {
				return Result.Ok(x)
			}
			return Result.Ok(n)
		}
		Result.Err(e) => {
			return Result.Err(e)
		}
	}
}

func main() {
	match viaAssign(5) {
		Result.Ok(v) => fmt.Println("assign ok", v)
		Result.Err(e) => fmt.Println("assign err", e)
	}
	match viaArm(7) {
		Result.Ok(v) => fmt.Println("arm ok", v)
		Result.Err(e) => fmt.Println("arm err", e)
	}
}
`
	assertGoalRunOutput(t, src, "assign ok 5", "arm ok 7")
}

// TestArmBlockMayRedeclareBinding pins that a match arm's block is its own scope, so
// it may redeclare the arm's binding (`n := n + 1`), as it could before payload
// bindings were declared under their source names.
func TestArmBlockMayRedeclareBinding(t *testing.T) {
	const src = `package main

import "errors"
import "fmt"

enum Tok {
	Num { v: int }
	End
}

func g(i int) Result[int, error] {
	if i < 0 {
		return Result.Err(errors.New("neg"))
	}
	return Result.Ok(i)
}

func openRedecl(i int) int {
	match g(i) {
		Result.Ok(n) => {
			n := n + 1
			return n
		}
		Result.Err(err) => {
			err := fmt.Errorf("wrapped: %w", err)
			fmt.Println(err)
			return -1
		}
	}
}

func enumRedecl(t Tok) int {
	match t {
		Tok.Num(n) => {
			n := n.v * 2
			return n
		}
		Tok.End => {
			return 0
		}
	}
}

func main() {
	fmt.Println(openRedecl(4), openRedecl(-1), enumRedecl(Tok.Num(v: 5)))
}
`
	assertGoalRunOutput(t, src, "wrapped: neg", "5 -1 10")
}

func assertGoalRunOutput(t *testing.T, src string, want ...string) {
	t.Helper()
	if testing.Short() {
		t.Skip("spawns the go toolchain")
	}
	dir := goalModule(t, map[string]string{"main.goal": src})
	var out, errOut bytes.Buffer
	if err := run([]string{"run", dir}, &out, &errOut); err != nil {
		t.Fatalf("goal run: %v\nstdout:\n%s\nstderr:\n%s", err, out.String(), errOut.String())
	}
	for _, w := range want {
		if !strings.Contains(out.String(), w+"\n") {
			t.Errorf("want line %q in output, got:\n%s", w, out.String())
		}
	}
}
