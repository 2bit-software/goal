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
		symptoms: []string{"is not sourced from"},
		note: "a `derive func` overriding a field in only some of its returns: sema unions " +
			"overrides across every return (2d36163) while the backend lowers each `...derive` " +
			"return on its own and refuses the one lacking it, so " +
			"testdata/check/12-derive-convert/nested_override_return.goal is checker-clean yet " +
			"does not lower; which side is right is a language decision",
	},
	{
		symptoms: []string{"`...derive` at"},
		note: "sema checks a `derive func` declaration but not an inline `...derive(src)` " +
			"spread, so a spread outside a return, onto an undeclared target struct, from a " +
			"source that is not a parameter, or leaving a field unsourced or unconvertible is " +
			"checker-clean and the backend refuses it",
	},
	{
		symptoms: []string{"needs a single named source parameter"},
		note:     derivePlanGap,
	},
	{
		symptoms: []string{"cannot determine target type from result list"},
		note:     derivePlanGap,
	},
	{
		symptoms: []string{"unsupported variant construction (enum not resolved)"},
		note: "a payload variant construction whose enum the file does not declare " +
			"(`Foo.V(a: 0)` with no enum Foo: an undeclared name, or a sibling-file or foreign " +
			"enum) is checker-clean, since sema skips unknown qualifiers on purpose, but the " +
			"single-file backend refuses it, so `goal build` exits 3 and `goal check` reports only " +
			"an unlocated [depth-transpile]",
	},
	{
		symptoms: []string{"`...defaults` for unknown struct type"},
		note:     defaultsGap,
	},
	{
		symptoms: []string{"the fields of a struct from a plain-Go package"},
		note:     defaultsGap,
	},
	{
		symptoms: []string{"unsupported statement-position match on"},
		note: "a statement-position `match` whose arms name no enum, Result or Option " +
			"(`match x {}`, or `_` arms only): sema's exhaustiveness check returns early when no " +
			"arm is enum-qualified, so it is checker-clean, but the backend lowers only " +
			"Result/Option and enum matches",
	},
	{
		symptoms: []string{"is not hoistable"},
		note: "a `match` used as an operand inside a larger expression (`!match x {…}`) is " +
			"checker-clean, but the backend lowers a value-position match only where it can " +
			"hoist it to a statement of its own, and asks the author to bind it to a variable " +
			"first; the checker should report that position with a located Error",
	},
	{
		symptoms: []string{"needs an inferable result type"},
		note: "a value-position `match` whose arms are not all one enum, string or bool has no " +
			"result type the backend can infer, and the backend asks for an annotation; the " +
			"checker accepts it silently",
	},
	{
		symptoms: []string{"expected operand, found 'return'", "expected operand, found '{'"},
		shape:    hasStatementArmInValueMatch,
		note: "a value-position `match` (`return match …`, `x := match …`) whose arm body is a " +
			"statement or block (`=> return`, `=> { … }`) is checker-clean, and the backend, " +
			"rather than refusing, lowers it to Go that does not parse (`return return`)",
	},
	{
		symptoms: []string{"expected ')', found '{'"},
		shape:    hasVariantAsType,
		note: "an enum variant written where a type belongs (`x.(Enum.V)`, a field or var of " +
			"type `Enum.V`) is the author's error, but the emitter rewrites the variant reference " +
			"into its construction even in type position, so the lowered Go does not parse " +
			"instead of reporting a located type error",
	},
	{symptoms: []string{"doctest sidecar parse"}, note: doctestGap},
	{symptoms: []string{"generated test did not parse"}, note: doctestGap},
	{
		symptoms: questionRefusals,
		shape:    hasNestedQuestion,
		note: "sema's `?` checks walk only statement-level `?` sites (collectQuestionSites: an " +
			"expression statement or an assignment's right-hand side), so a `?` nested in an " +
			"expression (`show(strconv.Atoi(s)?)`, `return f()?`) gets no located Error or " +
			"deferral (question-outside-result, question-binds-nonvalue, the closed-E checks), " +
			"is checker-clean, and the backend refuses it",
	},
	{
		symptoms: questionRefusals,
		shape:    hasQuestionInFuncLit,
		note: "sema judges a `?` inside a func literal against the enclosing function's " +
			"signature rather than the literal's own (`func g() Result[…] { func() { f()? } }`), " +
			"so a `?` in a closure that returns neither Result nor Option, or a different " +
			"closed error type, is checker-clean, and the backend, which scopes it correctly, " +
			"refuses it",
	},
	{
		symptoms: questionRefusals,
		shape:    hasQuestionInModFunc,
		note: "sema's `?` checks skip `from func` and `derive func` bodies, so a `?` there that " +
			"the function cannot propagate is checker-clean, and the backend refuses it",
	},
	{
		symptoms: []string{"redeclared in this block"},
		shape:    hasDuplicateEnumName,
		note: "sema does not reject an enum that repeats a variant name (`enum A { d d }`) or a " +
			"variant that repeats a payload field name, so it is checker-clean and lowers to Go " +
			"declaring the variant type or field twice, which [internal-lowering] then reports",
	},
	{
		symptoms: []string{"expected operand, found '}'", "expected operand, found ','"},
		shape:    hasBadConstructorArity,
		note: "sema does not check the arity of `Result.Ok`, `Result.Err` or `Option.Some`, so " +
			"`Result.Ok()` is checker-clean and the backend lowers it, unchecked, to Go that " +
			"does not parse (`Ok[T, E]{Value: }`, or `return , nil` for an open-E Result)",
	},
}

// questionRefusals are the backend's refusals of a `?` the checker should have judged:
// the gaps whose `?` sites sema does not walk (nested, in a closure, in a from or derive
// func) surface as any of them.
var questionRefusals = []string{
	"`?` outside a Result- or Option-returning function",
	"closed-E `?` needs a closed-E Result-returning callee",
	"`?` binds a value but the callee returns",
	"no `from func` conversion declared for",
}

// doctestGap is the note of the gap two backend messages report, one per transpile path.
const doctestGap = "a doctest whose `>>>` expression or expected value is not a valid " +
	"expression (`/// >>> !`, an expected `\"`) is checker-clean, since the checker never " +
	"parses doctest comments, but the backend cannot render its test sidecar, so the whole " +
	"file fails to lower"

// derivePlanGap is the note of the gap the backend's two derive-signature refusals report.
const derivePlanGap = "sema does not check a `derive func`'s signature, so one without a " +
	"single named source parameter (a bodyless `derive func f()`) or without a resolvable " +
	"target result type is checker-clean, and the backend refuses it"

// defaultsGap is the note of the gap the backend's two unresolvable-`...defaults` refusals
// report.
const defaultsGap = "a `...defaults` literal of a type the package does not declare as a " +
	"struct (`A{...defaults}` with no `type A struct`, or a selector into a plain-Go or " +
	"unknown package) is checker-clean, since the unsafe-default check skips a type it " +
	"cannot resolve, but the backend refuses it"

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

// hasStatementArmInValueMatch reports whether file returns or assigns a `match` with an
// arm whose body is a statement or block rather than an expression.
func hasStatementArmInValueMatch(file *goalast.File) bool {
	found := false
	goalast.Walk(visitFunc(func(n goalast.Node) {
		var values []goalast.Expr
		switch s := n.(type) {
		case *goalast.ReturnStmt:
			values = s.Results
		case *goalast.AssignStmt:
			values = s.Rhs
		}
		for _, v := range values {
			if m, ok := v.(*goalast.MatchExpr); ok && hasStatementArm(m) {
				found = true
			}
		}
	}), file)
	return found
}

// hasStatementArm reports whether one of m's arms has a statement or block body.
func hasStatementArm(m *goalast.MatchExpr) bool {
	for _, arm := range m.Arms {
		if _, isExpr := arm.Body.(goalast.Expr); !isExpr && arm.Body != nil {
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

// hasQuestionInModFunc reports whether a `from func` or `derive func` body in file holds
// a `?`.
func hasQuestionInModFunc(file *goalast.File) bool {
	for _, d := range file.Decls {
		fd, ok := d.(*goalast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		if _, plain := fd.Mod.Variant.(goalast.FuncMod_FuncPlain); plain {
			continue
		}
		found := false
		goalast.Walk(visitFunc(func(n goalast.Node) {
			if _, ok := n.(*goalast.UnwrapExpr); ok {
				found = true
			}
		}), fd.Body)
		if found {
			return true
		}
	}
	return false
}

// hasDuplicateEnumName reports whether an enum in file repeats a variant name, or a
// variant repeats a payload field name.
func hasDuplicateEnumName(file *goalast.File) bool {
	for _, d := range file.Decls {
		ed, ok := d.(*goalast.EnumDecl)
		if !ok {
			continue
		}
		variants := map[string]bool{}
		for _, v := range ed.Variants {
			if v.Name == nil {
				continue
			}
			if variants[v.Name.Name] || duplicatePayloadField(v) {
				return true
			}
			variants[v.Name.Name] = true
		}
	}
	return false
}

// duplicatePayloadField reports whether variant v repeats a payload field name.
func duplicatePayloadField(v *goalast.Variant) bool {
	fields := map[string]bool{}
	for _, f := range v.Payload {
		if f.Name == nil {
			continue
		}
		if fields[f.Name.Name] {
			return true
		}
		fields[f.Name.Name] = true
	}
	return false
}

// hasBadConstructorArity reports whether file calls `Result.Ok`, `Result.Err` or
// `Option.Some` with other than one argument.
func hasBadConstructorArity(file *goalast.File) bool {
	found := false
	goalast.Walk(visitFunc(func(n goalast.Node) {
		call, ok := n.(*goalast.CallExpr)
		if ok && isBuiltinConstructor(call.Fun) && len(call.Args) != 1 {
			found = true
		}
	}), file)
	return found
}

// isBuiltinConstructor reports whether fun names `Result.Ok`, `Result.Err` or
// `Option.Some`.
func isBuiltinConstructor(fun goalast.Expr) bool {
	sel, ok := fun.(*goalast.SelectorExpr)
	if !ok || sel.Sel == nil {
		return false
	}
	base, ok := sel.X.(*goalast.Ident)
	if !ok {
		return false
	}
	switch base.Name + "." + sel.Sel.Name {
	case "Result.Ok", "Result.Err", "Option.Some":
		return true
	}
	return false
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

// hasQuestionInFuncLit reports whether file holds a `?` inside a func literal.
func hasQuestionInFuncLit(file *goalast.File) bool {
	found := false
	goalast.Walk(visitFunc(func(n goalast.Node) {
		lit, ok := n.(*goalast.FuncLit)
		if !ok || found {
			return
		}
		goalast.Walk(visitFunc(func(m goalast.Node) {
			if _, ok := m.(*goalast.UnwrapExpr); ok {
				found = true
			}
		}), lit)
	}), file)
	return found
}

// hasNestedQuestion reports whether file holds a `?` that is not a whole expression
// statement or a whole assignment right-hand side.
func hasNestedQuestion(file *goalast.File) bool {
	found := false
	goalast.Walk(nestedQuestion{found: &found}, file)
	return found
}

// nestedQuestion is the goalast.Visitor behind hasNestedQuestion.
type nestedQuestion struct {
	found *bool
}

// Visit implements goalast.Visitor: a statement-level `?` is stepped over (its operand
// still walked), and any other `?` sets found.
func (v nestedQuestion) Visit(n goalast.Node) goalast.Visitor {
	switch s := n.(type) {
	case *goalast.UnwrapExpr:
		*v.found = true
	case *goalast.ExprStmt:
		v.walkStatementLevel(s.X)
		return nil
	case *goalast.AssignStmt:
		for _, lhs := range s.Lhs {
			goalast.Walk(v, lhs)
		}
		for _, rhs := range s.Rhs {
			v.walkStatementLevel(rhs)
		}
		return nil
	}
	return v
}

// walkStatementLevel walks x, standing at statement level: a `?` there is not nested.
func (v nestedQuestion) walkStatementLevel(x goalast.Expr) {
	if u, ok := x.(*goalast.UnwrapExpr); ok {
		x = u.X
	}
	goalast.Walk(v, x)
}
