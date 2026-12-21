package corpus

import (
	"strings"

	goalast "goal/internal/ast"
)

// knownGap is an oracle failure FuzzPipeline found and that is recorded but not yet
// fixed: each is a compiler bug with a saved input under testdata/fuzz/FuzzPipeline. A
// failure falls in it when its message holds one of symptoms — each the specific
// refusal or parse error the gap causes — and, when shape is set, its source has that
// shape. Recording it keeps the fuzzer from rediscovering a
// known bug while every other failure still fails the target; fixing it means deleting
// the entry.
type knownGap struct {
	symptoms []string
	shape    func(*goalast.File) bool
	note     string
}

// knownGaps are the open gaps. Most are the checker accepting source the backend cannot
// lower: closing one belongs in the checker, which must report or defer the construct
// with a located diagnostic. A few are the backend emitting Go that does not parse where
// it should refuse.
var knownGaps = []knownGap{
	{
		symptoms: []string{"needs an inferable result type"},
		note: "an unannotated value `match` (`x := match …`, or one hoisted out of an " +
			"expression) whose result type neither the arms' shapes nor the type-check probe " +
			"recover — an arm does not type-check (`Kind.A => undefinedName`) or the arms' types " +
			"disagree — makes the backend ask for an annotation. The checker cannot decide it " +
			"without types, and deferring every probe-typed match would warn on valid code; the " +
			"fix belongs where the probe runs, reporting the arm's own type error at its line",
	},
	{
		symptoms: []string{"expected type, found"},
		shape:    hasLiteralTypeArg,
		note: "the parser accepts an index list whose element is a literal (`B[0, 0]`, " +
			"`A[A, 0]{…}`), which Go reads as a generic instantiation and so rejects: its " +
			"elements must be types. The parser refuses this only in type position " +
			"(`Result[0, 0]` as a result type), not in an expression or a composite literal's " +
			"type",
	},
	{
		symptoms: []string{"expected type, found '...'"},
		shape:    hasEllipsisTypeSpec,
		note: "the parser accepts `...T` as a type declaration's type (`type A ...struct{}`), " +
			"where Go allows it only as a final parameter's type, and the backend emits it " +
			"verbatim",
	},
	{
		symptoms: []string{"expected ')', found '{'"},
		shape:    hasVariantAsType,
		note: "an enum variant written where a type belongs (`x.(Enum.V)`, a field or var of " +
			"type `Enum.V`) is the author's error, but the emitter rewrites the variant reference " +
			"into its construction even in type position, so the lowered Go does not parse " +
			"instead of reporting a located type error",
	},
}

// knownGapNote returns the note of the known gap failure, an oracle's message about
// file, falls in, or "".
func knownGapNote(failure string, file *goalast.File) string {
	for _, g := range knownGaps {
		if hasAny(failure, g.symptoms) && (g.shape == nil || g.shape(file)) {
			return g.note
		}
	}
	return ""
}

// hasAny reports whether s contains one of subs.
func hasAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// hasVariantAsType reports whether file writes `Enum.V`, Enum one of its enums, as a
// type assertion's type or a field's or var's type.
func hasVariantAsType(file *goalast.File) bool {
	enums := map[string]bool{}
	for _, d := range file.Decls {
		if ed, ok := d.(*goalast.EnumDecl); ok && ed.Name != nil {
			enums[ed.Name.Name] = true
		}
	}
	isVariant := func(t goalast.Expr) bool {
		sel, ok := t.(*goalast.SelectorExpr)
		if !ok {
			return false
		}
		id, ok := sel.X.(*goalast.Ident)
		return ok && enums[id.Name]
	}
	found := false
	goalast.Walk(visitFunc(func(n goalast.Node) {
		switch x := n.(type) {
		case *goalast.TypeAssertExpr:
			found = found || isVariant(x.Type)
		case *goalast.Field:
			found = found || isVariant(x.Type)
		case *goalast.ValueSpec:
			found = found || isVariant(x.Type)
		}
	}), file)
	return found
}

// hasLiteralTypeArg reports whether file holds an index list `X[a, b, …]` with a basic
// literal element.
func hasLiteralTypeArg(file *goalast.File) bool {
	found := false
	goalast.Walk(visitFunc(func(n goalast.Node) {
		il, ok := n.(*goalast.IndexListExpr)
		if !ok {
			return
		}
		for _, idx := range il.Indices {
			if _, lit := idx.(*goalast.BasicLit); lit {
				found = true
			}
		}
	}), file)
	return found
}

// hasEllipsisTypeSpec reports whether file declares a type as `...T`.
func hasEllipsisTypeSpec(file *goalast.File) bool {
	found := false
	goalast.Walk(visitFunc(func(n goalast.Node) {
		if ts, ok := n.(*goalast.TypeSpec); ok {
			if _, ell := ts.Type.(*goalast.Ellipsis); ell {
				found = true
			}
		}
	}), file)
	return found
}

// visitFunc adapts a function called on every node to a goalast.Visitor.
type visitFunc func(goalast.Node)

// Visit implements goalast.Visitor.
func (f visitFunc) Visit(n goalast.Node) goalast.Visitor {
	if n != nil {
		f(n)
	}
	return f
}
