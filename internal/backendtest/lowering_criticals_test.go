package backendtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"goal/internal/backend"
)

// These tests pin the five critical findings of the Go source-lowering audit
// (audits/go-source-lowering.md, F1–F5). Each lowers a program, runs it, and asserts
// its output: the miscompiles were checker-clean and built, so only running the
// program observes them.

// runLowered transpiles src as a single-file main package, runs it in an isolated
// temp module, and returns its combined output.
func runLowered(t *testing.T, src string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("spawns the go toolchain")
	}
	out, err := backend.Transpile(src)
	if err != nil {
		t.Fatalf("transpile: %v", err)
	}
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module goaltest\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "main.go"), []byte(out.Go), 0o644); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	cmd := exec.Command("go", "run", ".")
	cmd.Dir = tmp
	got, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go run failed: %v\noutput:\n%s\ngenerated:\n%s", err, got, out.Go)
	}
	return string(got)
}

func assertLines(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w+"\n") {
			t.Errorf("want line %q in output, got:\n%s", w, got)
		}
	}
}

// F1: a match-arm payload binding must obey ordinary scoping. A closure parameter of
// the same name shadows it, and a struct-literal key spelled like it is a field name.
func TestArmBindingIsScoped(t *testing.T) {
	src := `package main

import "errors"
import "fmt"

enum Tok {
	Num { v: int }
	Word { s: string }
	End
}

type P struct {
	n int
	v int
}

type Other struct {
	s string
}

sealed interface Shape {}

type Circle struct implements Shape { r int }
type Square struct implements Shape { side int }

func g(i int) Result[int, error] {
	if i < 0 {
		return Result.Err(errors.New("neg"))
	}
	return Result.Ok(i)
}

func closureShadow() {
	match g(5) {
		Result.Ok(n) => {
			add := func(n int) int { return n + 100 }
			fmt.Println("closure", add(1), n)
		}
		Result.Err(e) => fmt.Println(e)
	}
}

func structKey() {
	match g(42) {
		Result.Ok(n) => fmt.Println("key", P{n: n})
		Result.Err(e) => fmt.Println(e)
	}
}

func enumKey(t Tok) string {
	match t {
		Tok.Num(n) => {
			return fmt.Sprint("enumkey ", P{n: n.v})
		}
		Tok.Word(w) => {
			read := func(w Other) string { return w.s }
			return "word " + read(Other{s: "inner"}) + " " + w.s
		}
		Tok.End => {
			return "end"
		}
	}
}

func area(sh Shape) int {
	match sh {
		*Circle(c) => {
			double := func(c int) int { return c * 2 }
			return double(c.r)
		}
		*Square(q) => {
			return q.side
		}
	}
}

func main() {
	closureShadow()
	structKey()
	fmt.Println(enumKey(Tok.Num(v: 5)))
	fmt.Println(enumKey(Tok.Word(s: "outer")))
	fmt.Println("area", area(&Circle{r: 3}))
}
`
	assertLines(t, runLowered(t, src),
		"closure 101 5",
		"key {42 0}",
		"enumkey {5 0}",
		"word inner outer",
		"area 6",
	)
}

// F2: hoisting a `?` must not move it ahead of an earlier side effect: a method
// receiver, an earlier operand of a multi-value assignment or return, or a map key.
func TestQuestionHoistKeepsOrder(t *testing.T) {
	src := `package main

import "fmt"

var trace []string

func L(tag string, v int) int {
	trace = append(trace, tag)
	return v
}

func g() Result[int, error] {
	trace = append(trace, "g")
	return Result.Ok(10)
}

type Obj struct {
	n int
}

func (o Obj) m(x int) int {
	trace = append(trace, "m")
	return x
}

func obj() Obj {
	trace = append(trace, "obj")
	return Obj{n: 1}
}

func recv() Result[int, error] {
	x := obj().m(g()?)
	return Result.Ok(x)
}

func multi() Result[int, error] {
	x, y := L("a", 1), g()?
	return Result.Ok(x + y)
}

func ret() (int, int, error) {
	return L("a", 1), g()?, nil
}

func mapKey() Result[int, error] {
	m := map[int]int{L("k", 1): g()?}
	return Result.Ok(len(m))
}

func show(name string) {
	fmt.Println(name, trace)
	trace = nil
}

func main() {
	recv()
	show("recv")
	multi()
	show("multi")
	ret()
	show("ret")
	mapKey()
	show("mapkey")
}
`
	assertLines(t, runLowered(t, src),
		"recv [obj g m]",
		"multi [a g]",
		"ret [a g]",
		"mapkey [k g]",
	)
}

// F3: an unlabeled `break` in a match arm exits the innermost enclosing loop, switch
// or select, as if the match were not there, whichever Go construct the match lowers
// to.
func TestBreakInArmExitsLoop(t *testing.T) {
	src := `package main

import "errors"
import "fmt"

enum Tok {
	Word { s: string }
	Stop
}

enum CErr {
	Bad
}

sealed interface Shape {}

type Circle struct implements Shape { r int }
type Square struct implements Shape { side int }

func pick(i int) Option[int] {
	if i == 1 {
		return Option.None
	}
	return Option.Some(i)
}

func ropen(i int) Result[int, error] {
	if i == 1 {
		return Result.Err(errors.New("bad"))
	}
	return Result.Ok(i)
}

func rclosed(i int) Result[int, CErr] {
	if i == 1 {
		return Result.Err(CErr.Bad)
	}
	return Result.Ok(i)
}

func enumLoop(toks []Tok) int {
	n := 0
	for _, t := range toks {
		match t {
			Tok.Word(w) => {
				n += len(w.s)
			}
			Tok.Stop => {
				break
			}
		}
	}
	return n
}

func sealedLoop(shapes []Shape) int {
	n := 0
	for _, sh := range shapes {
		match sh {
			*Circle(c) => {
				n += c.r
			}
			*Square(_) => {
				break
			}
		}
	}
	return n
}

func closedLoop() int {
	n := 0
	for i := 0; i < 3; i++ {
		match rclosed(i) {
			Result.Ok(v) => {
				n += v + 1
			}
			Result.Err(e) => {
				break
			}
		}
	}
	return n
}

func optionLoop() int {
	n := 0
	for i := 0; i < 3; i++ {
		match pick(i) {
			Option.Some(v) => {
				n += v + 1
			}
			Option.None => {
				break
			}
		}
	}
	return n
}

func openLoop() int {
	n := 0
	for i := 0; i < 3; i++ {
		match ropen(i) {
			Result.Ok(v) => {
				n += v + 1
			}
			Result.Err(e) => {
				break
			}
		}
	}
	return n
}

func labeledInner() int {
	n := 0
	toks := []Tok{Tok.Word(s: "ab"), Tok.Stop, Tok.Word(s: "zzz")}
outer:
	for i := 0; i < 3; i++ {
		for _, t := range toks {
			match t {
				Tok.Word(w) => {
					n += len(w.s)
				}
				Tok.Stop => {
					break
				}
			}
		}
		if i == 1 {
			break outer
		}
	}
	return n
}

func main() {
	fmt.Println("enum", enumLoop([]Tok{Tok.Word(s: "ab"), Tok.Stop, Tok.Word(s: "zzz")}))
	fmt.Println("sealed", sealedLoop([]Shape{&Circle{r: 2}, &Square{side: 1}, &Circle{r: 5}}))
	fmt.Println("closed", closedLoop())
	fmt.Println("option", optionLoop())
	fmt.Println("open", openLoop())
	fmt.Println("labeled", labeledInner())
}
`
	assertLines(t, runLowered(t, src),
		"enum 2",
		"sealed 2",
		"closed 1",
		"option 1",
		"open 1",
		"labeled 4",
	)
}

// F4: a `?` on a callee whose error result is a concrete pointer type must not turn
// a nil pointer into a non-nil error on the success path, at function top level or
// through an `=` assignment.
func TestQuestionTypedNilSucceeds(t *testing.T) {
	src := `package main

import "fmt"

type MyErr struct{}

func (*MyErr) Error() string { return "my" }

type C struct{}

func (C) Do(fail bool) (int, *MyErr) {
	if fail {
		return 0, &MyErr{}
	}
	return 42, nil
}

func newC() C {
	return C{}
}

func top(fail bool) Result[int, error] {
	c := newC()
	v := c.Do(fail)?
	return Result.Ok(v)
}

func assign(fail bool) Result[int, error] {
	c := newC()
	v := 0
	v = c.Do(fail)?
	return Result.Ok(v)
}

func main() {
	match top(false) {
		Result.Ok(v) => fmt.Println("top ok", v)
		Result.Err(e) => fmt.Println("top err", e)
	}
	match top(true) {
		Result.Ok(v) => fmt.Println("topfail ok", v)
		Result.Err(e) => fmt.Println("topfail err", e)
	}
	match assign(false) {
		Result.Ok(v) => fmt.Println("assign ok", v)
		Result.Err(e) => fmt.Println("assign err", e)
	}
	match assign(true) {
		Result.Ok(v) => fmt.Println("assignfail ok", v)
		Result.Err(e) => fmt.Println("assignfail err", e)
	}
}
`
	assertLines(t, runLowered(t, src),
		"top ok 42",
		"topfail err my",
		"assign ok 42",
		"assignfail err my",
	)
}

// F5: a `?` in an if, for or switch init statement lowers to valid Go that keeps the
// init's scope and per-iteration loop variables, and an else-if init runs only when
// its branch is reached.
func TestQuestionInHeaderInit(t *testing.T) {
	src := `package main

import "errors"
import "fmt"

func gi(i int) Result[int, error] {
	if i < 0 {
		return Result.Err(errors.New("neg"))
	}
	return Result.Ok(i)
}

func ifInit(i int) Result[int, error] {
	if x := gi(i)?; x > 3 {
		return Result.Ok(x)
	}
	return Result.Ok(0)
}

func elseIfInit(i int) Result[int, error] {
	if i < 0 {
		return Result.Ok(-1)
	} else if x := gi(i)?; x > 3 {
		return Result.Ok(x)
	}
	return Result.Ok(0)
}

func forInit() Result[int, error] {
	var fs []func() int
	for i := gi(0)?; i < 3; i++ {
		fs = append(fs, func() int { return i })
	}
	sum := 0
	for _, f := range fs {
		sum = sum*10 + f()
	}
	return Result.Ok(sum)
}

func labeledFor() Result[int, error] {
	n := 0
outer:
	for i := gi(0)?; i < 3; i++ {
		for j := 0; j < 3; j++ {
			if j == 1 {
				continue outer
			}
			n++
		}
	}
	return Result.Ok(n)
}

func switchInit() Result[int, error] {
	switch x := gi(2)?; x {
	case 2:
		return Result.Ok(20)
	}
	return Result.Ok(0)
}

func main() {
	match ifInit(5) {
		Result.Ok(v) => fmt.Println("if ok", v)
		Result.Err(e) => fmt.Println("if err", e)
	}
	match ifInit(-1) {
		Result.Ok(v) => fmt.Println("iffail ok", v)
		Result.Err(e) => fmt.Println("iffail err", e)
	}
	match elseIfInit(-5) {
		Result.Ok(v) => fmt.Println("elseif ok", v)
		Result.Err(e) => fmt.Println("elseif err", e)
	}
	match elseIfInit(7) {
		Result.Ok(v) => fmt.Println("elseif2 ok", v)
		Result.Err(e) => fmt.Println("elseif2 err", e)
	}
	match forInit() {
		Result.Ok(v) => fmt.Println("for ok", v)
		Result.Err(e) => fmt.Println("for err", e)
	}
	match labeledFor() {
		Result.Ok(v) => fmt.Println("labeled ok", v)
		Result.Err(e) => fmt.Println("labeled err", e)
	}
	match switchInit() {
		Result.Ok(v) => fmt.Println("switch ok", v)
		Result.Err(e) => fmt.Println("switch err", e)
	}
}
`
	assertLines(t, runLowered(t, src),
		"if ok 5",
		"iffail err neg",
		"elseif ok -1",
		"elseif2 ok 7",
		"for ok 12",
		"labeled ok 3",
		"switch ok 20",
	)
}
