package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sealedHolderGoal passes an untagged struct holding a sealed interface to codec calls,
// and an enum-only struct, whose enum encodes through its generated codecs.
const sealedHolderGoal = `package main

import (
    "encoding/json"
    "fmt"

    "gopkg.in/yaml.v3"
)

type Circle struct implements Shape {
    R float64
}

sealed interface Shape {}

enum Kind {
    Alpha
    Beta
}

type holder struct {
    K Kind
    S Shape
}

type fine struct {
    K Kind
    N int
}

func main() {
    b, err := json.Marshal(holder{K: Kind.Alpha, S: Circle{R: 1}})
    fmt.Println(string(b), err)
    var back holder
    fmt.Println(yaml.Unmarshal(b, &back))
    c, _ := json.Marshal(fine{K: Kind.Beta, N: 1})
    fmt.Println(string(c))
}
`

// TestCheckSumTypeEncodingAtCalls pins the typed half of [sum-type-encoding]: a json or
// yaml call whose value reaches a sealed interface is reported at the call, whether or
// not the struct is tagged; an enum-only value is not. yaml.v3 is a local stub module,
// so the test needs no network.
func TestCheckSumTypeEncodingAtCalls(t *testing.T) {
	dir := goalModule(t, map[string]string{
		"main.goal":        sealedHolderGoal,
		"yamlstub/go.mod":  "module gopkg.in/yaml.v3\n\ngo 1.26\n",
		"yamlstub/yaml.go": "package yaml\n\nfunc Marshal(v any) ([]byte, error) { return nil, nil }\n\nfunc Unmarshal(in []byte, out any) error { return nil }\n",
	})
	gomod := "module demo\n\ngo 1.26\n\nrequire gopkg.in/yaml.v3 v3.0.1\n\nreplace gopkg.in/yaml.v3 => ./yamlstub\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	err := run([]string{"check", dir}, &out, &errOut)
	got := errOut.String()
	if exitCode(err) != 1 {
		t.Fatalf("check exit = %d (%v), want 1\n%s", exitCode(err), err, got)
	}
	for _, want := range []string{
		"main.goal:32:0: error: [sum-type-encoding] `json.Marshal` of a `holder` reaches sealed interface `Shape`",
		"main.goal:35:0: error: [sum-type-encoding] `yaml.Unmarshal` of a `*holder` reaches sealed interface `Shape`",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Count(got, "[sum-type-encoding]") != 2 {
		t.Errorf("want exactly the two holder calls reported (not the enum-only fine), got:\n%s", got)
	}
}

// TestPanicAfterVarDeclMapsToItsLine pins the source mapping of a statement that
// follows a `var` declaration: its /*line*/ directive must stay on the statement's own
// line, so a panic there reports that line, not the one after.
func TestPanicAfterVarDeclMapsToItsLine(t *testing.T) {
	const src = `package main

import "fmt"

func main() {
    var n int
    panic(fmt.Sprintf("boom %d", n))
}
`
	dir := goalModule(t, map[string]string{"crash.goal": src})
	var out, errOut bytes.Buffer
	if err := run([]string{"run", dir}, &out, &errOut); err == nil {
		t.Fatal("run succeeded; want the panic")
	}
	if !strings.Contains(errOut.String(), "crash.goal:7") || strings.Contains(errOut.String(), "crash.goal:8") {
		t.Errorf("the panic is not located at crash.goal:7:\n%s", errOut.String())
	}
}

// TestCheckNilMapWrite pins R4 ([nil-map-write]): a write to an unexported map field
// that only ever holds nil is reported at the write; a lazily created map, one built in
// the constructor literal, one filled through its address, and an exported map (a
// decoder or another package may fill it) are not.
func TestCheckNilMapWrite(t *testing.T) {
	const src = `package store

type Store struct {
    never  map[string]int
    lazy   map[string]int
    built  map[string]int
    filled map[string]int
    Public map[string]int
}

type Pair struct {
    name string
    tags map[string]int
}

func NewPair() Pair {
    return Pair{"p", map[string]int{}}
}

func (p Pair) Tag(k string) {
    p.tags[k] = 1
}

func fill(m *map[string]int) {
    *m = map[string]int{}
}

func New() *Store {
    s := &Store{never: nil, lazy: nil, built: map[string]int{}, filled: nil, Public: nil}
    fill(&s.filled)
    return s
}

func (s *Store) Put(k string) {
    s.never[k] = 1
    if s.lazy == nil {
        s.lazy = map[string]int{}
    }
    s.lazy[k] = 1
    s.built[k]++
    s.filled[k] = 1
    s.Public[k] = 1
}
`
	dir := goalModule(t, map[string]string{"store/store.goal": src})
	var out, errOut bytes.Buffer
	err := run([]string{"check", dir}, &out, &errOut)
	got := errOut.String()
	if exitCode(err) != 1 || !strings.Contains(got, "store.goal:35:0: error: [nil-map-write] write to map field `never`") {
		t.Fatalf("want [nil-map-write] at the write to never, got exit %d:\n%s", exitCode(err), got)
	}
	if n := strings.Count(got, "[nil-map-write]"); n != 1 {
		t.Errorf("want exactly one [nil-map-write], got %d:\n%s", n, got)
	}
}
