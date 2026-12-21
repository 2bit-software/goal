package backendtest

import (
	"strings"
	"testing"
)

// enumCodecFixture exercises the codecs the backend generates for every enum: a
// unit-only enum (text codecs) and a payload enum (externally tagged JSON and YAML
// hooks), directly and through Option, slices and map keys. The YAML hooks are driven
// by fakeYAML, a stand-in for a yaml.v2/v3 unmarshal callback, so the test needs no
// dependency outside the standard library.
const enumCodecFixture = `package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
)

enum Kind {
	Alpha
	Beta
}

enum Shape {
	Circle { r: float64 }
	Rect { w: float64, h: float64 }
	Dot
}

type Doc struct {
	K  Kind         ` + "`json:\"k\"`" + `
	S  Shape        ` + "`json:\"s\"`" + `
	D  Shape        ` + "`json:\"d\"`" + `
	OK Option[Kind] ` + "`json:\"ok\"`" + `
	L  []Shape      ` + "`json:\"l\"`" + `
	M  map[Kind]int ` + "`json:\"m\"`" + `
}

func describe(s Shape) string {
	return match s {
		Shape.Circle(c) => fmt.Sprintf("circle(%v)", c.r)
		Shape.Rect(r) => fmt.Sprintf("rect(%vx%v)", r.w, r.h)
		Shape.Dot => "dot"
	}
}

func fakeYAML(node string) func(any) error {
	return func(v any) error {
		switch p := v.(type) {
		case *string:
			return json.Unmarshal([]byte(node), p)
		case *map[string]any:
			return json.Unmarshal([]byte(node), p)
		}
		rv := reflect.ValueOf(v).Elem()
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(node), &m); err != nil {
			return err
		}
		raw, ok := m[rv.Type().Field(0).Tag.Get("yaml")]
		if !ok {
			return errors.New("fakeYAML: missing key")
		}
		return json.Unmarshal(raw, rv.Field(0).Addr().Interface())
	}
}

func main() {
	d := Doc{K: Kind.Beta, S: Shape.Circle(r: 2), D: Shape.Dot, OK: Option.Some(Kind.Alpha), L: []Shape{Shape.Rect(w: 1, h: 2), Shape.Dot}, M: map[Kind]int{Kind.Alpha: 1}}
	b, err := json.Marshal(d)
	fmt.Println(string(b), err)
	var back Doc
	err = json.Unmarshal(b, &back)
	fmt.Println(err, reflect.DeepEqual(back, d), describe(back.S), describe(back.L[0]))

	var bad Doc
	fmt.Println(json.Unmarshal([]byte(` + "`" + `{"k":"Gamma"}` + "`" + `), &bad))
	fmt.Println(json.Unmarshal([]byte(` + "`" + `{"s":{"Tri":{}}}` + "`" + `), &bad))
	fmt.Println(json.Unmarshal([]byte(` + "`" + `{"s":{"Circle":{},"Dot":{}}}` + "`" + `), &bad))
	fmt.Println(json.Unmarshal([]byte(` + "`" + `{"s":"Circle"}` + "`" + `), &bad))
	_, err = json.Marshal(Doc{})
	fmt.Println(err)

	var y Shape
	fmt.Println(y.UnmarshalYAML(fakeYAML(` + "`" + `{"Rect":{"w":3,"h":4}}` + "`" + `)), describe(y))
	w, err := y.MarshalYAML()
	fmt.Println(w, err)
	fmt.Println(y.UnmarshalYAML(fakeYAML(` + "`" + `"Dot"` + "`" + `)), describe(y))
	fmt.Println(y.UnmarshalYAML(fakeYAML(` + "`" + `{"Tri":{}}` + "`" + `)))
}
`

// TestEnumCodecRoundTrip builds and runs the fixture and asserts that both kinds of
// enum survive encoding/json in both directions, that a zero enum and an unknown or
// malformed variant are errors rather than silent garbage, and that the YAML hooks
// decode and encode the same externally tagged form.
func TestEnumCodecRoundTrip(t *testing.T) {
	got := strings.TrimSpace(runGoMain(t, mustTranspile(t, enumCodecFixture)))
	want := strings.Join([]string{
		`{"k":"Beta","s":{"Circle":{"r":2}},"d":"Dot","ok":"Alpha","l":[{"Rect":{"w":1,"h":2}},"Dot"],"m":{"Alpha":1}} <nil>`,
		`<nil> true circle(2) rect(1x2)`,
		`Kind: unknown variant "Gamma"`,
		`Shape: unknown variant "Tri"`,
		`Shape: want a one-key object, got 2 keys`,
		`Shape: unknown unit variant "Circle"`,
		`json: error calling MarshalText for type main.Kind: Kind: no variant (zero value)`,
		`<nil> rect(3x4)`,
		`map[Rect:{3 4}] <nil>`,
		`<nil> dot`,
		`Shape: unknown variant "Tri"`,
	}, "\n")
	if got != want {
		t.Errorf("enum codec program output:\n%s\nwant:\n%s", got, want)
	}
}
