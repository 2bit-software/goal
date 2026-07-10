# Design: cross-package, import-aware LSP navigation

Status: **proposal / for sign-off**. Date: 2026-07-10.

Goal: make **go-to-definition, find-references, rename, and go-to-implementation**
work **across packages** — including packages the file imports — in the goal LSP.
This document is the output of an audit + design session. It records what exists
today, the load-bearing architecture decision, and a phased build plan. No code
has been written yet.

---

## 0. Executive summary

**Answer navigation from goal source via a new located, workspace-level symbol
model — never from the lowered Go the depth checker feeds to `go/types`.**

Three independent audits (package/import model, semantic binding, go/types
integration) converged on the same conclusion: goal has excellent raw material
(an AST with exact byte-offset positions on every identifier) but **no reusable
identifier→declaration binder**, and the `go/types` path — despite being
healthier than assumed — cannot answer navigation because lowering is lossy and
one-directional and its position bridge is line-granular.

The build is **one component delivered in four additive slices**. The foundation
is a **scoped binder** (a go/types-shaped `Object`/`Scope` model over the goal
AST) that lives in a **shared package** so the compiler's checks and the LSP
consume one resolver. Each slice extends the binder and its index; none is thrown
away by a later slice.

Decisions taken (2026-07-10):
1. **Native binder over the goal AST**, not reuse of `go/types` Defs/Uses.
2. **Binder lives in a shared package** (`internal/sema`), not LSP-only.
3. **Non-goal ceiling: jump into the target's real Go source** (GOROOT / module
   cache) via resolve + `go/parser`, with **no transpile, no `go/types`, no gopls**.
   goal↔goal navigation is precise in `.goal`; goal's own generated `.go` is never
   required for the Go jump. (See §3.5 — this refines the sign-off answer, which
   had assumed the go/types/generated-`.go` route.)
4. **Build order: Slice 1 (package-local binder) first.**

---

## 1. Where we are today (grounded)

### 1.1 What exists and is reusable

| Asset | Location | Note |
|---|---|---|
| AST with exact byte-offset `Pos`/`End` on every node incl. `Ident.NamePos` | `internal/ast/ast.goal:280` | The raw material go/types lacks |
| Package discovery → `Package{Dir,Name,Files}` | `internal/project/project.goal:53` | Package = unit of work everywhere |
| Import resolver `DefaultResolver` (module-local walk + `go list` fallback) | `internal/sema/foreign.goal:570` | LSP already holds it (`server.goal:65`) |
| Forward module-local import closure `discoverClosure` | `cmd/goal/main.go:882` | Forward-only, lives in `cmd/goal` |
| Package-level diagnostics with open-buffer overlay `mergePackageView` | `internal/lsp/diagnostics.goal:200` | The freshness model nav needs |
| Single-file nav prototypes `declIndex`/`refVisitor`/`occVisitor` | `internal/lsp/definition.goal:68`, `references.goal:162` | Seed to generalize |
| Whole-package fact merge `ResolvePackage` | `internal/sema/resolve.goal:27` | Name-keyed, positionless |
| `go/types` depth stage with retained `types.Info` (Defs/Uses) | `internal/typecheck/typecheck.goal:97` | Source importer; sees siblings' generated `.go` |

### 1.2 What is missing (the actual work)

1. **No binder / `Object` model.** `sema.Info` is name-keyed, **positionless**, and
   top-level only; `ast.Ident` has no `Obj` back-pointer. Nothing resolves an
   identifier *occurrence* to a *declaration*. (`sema/resolve.goal`, `sema/sema.goal:97`.)
2. **Foreign symbols carry no position.** `EnrichForeign` folds `pkg.Sym` into
   `Info` as string-keyed facts (`alias.X` → arity/type-string) and discards file
   and range. (`sema/foreign.goal:60`.)
3. **Nav is single-file / single-buffer.** `definition`/`references`/`rename` parse
   only the open buffer and index only that file's top-level decls; qualified
   `pkg.Sym`, locals, params, struct literals, and fields do not resolve.
   (`lsp/definition.goal:41`, `lsp/references.goal:105`.)
4. **No workspace symbol index and no reverse graph** ("who references X across
   the module").
5. **Rename emits one document edit** for the current URI only.
   (`lsp/references.goal:63`.)
6. **Two divergent import resolvers** (`sema.DefaultResolver` vs `cmd/goal`'s
   `moduleInfo`/`resolveLocalImport`), no shared module model.
7. **`.goal`-only siblings expose only exported enums + sealed sets** across the
   boundary; struct/func facts require a generated `.go`. (`sema/foreign.goal:330`.)

---

## 2. Decision: native binder, not go/types reuse

`go/types` runs over the **lowered** Go and retains a full `types.Info`
(Defs/Uses/Types/Selections) on `Package.Info`. The importer is
`importer.ForCompiler(fset, "source", nil)` — the "importer.Default can't see
siblings" limitation is already **fixed**; cross-package *type checking* of
siblings with committed generated `.go` works today (`typecheck.goal:78`,
`docs/STATUS.md:83`). It is still the wrong foundation for navigation:

The two **decisive** blockers (verified in the audit):

1. **Positions are line-only.** The sole goal↔Go bridge is `//line` directives —
   line-accurate, **column best-effort** (`typecheck.goal:170`, worked around in
   `diagnostics.goal:302` by spanning column→EOL). Rename needs the exact
   identifier span.
2. **Lowering is lossy and invents identifiers.** `implements` is erased;
   `match`/`derive`/`?` are rewritten; gensym invents `err`/`out`. `Defs`/`Uses`
   keys are *generated* idents, so enums/variants/sealed interfaces — the symbols
   nav most cares about — often have **no 1:1 goal identifier**.

Two lesser, contributing points (weaker than the above, kept for completeness):

3. **No reverse index built in.** `//line` is Go→goal only. (`Info.Uses` *is* a
   scannable occurrence→object map, so this is surmountable — it is the coordinate
   and identifier problems above, not this, that are fatal.)
4. **Imported siblings are read from committed `.go` on disk.** (The *current*
   package's depth stage already transpiles from the open-buffer overlay
   (`diagnostics.goal:76`), so this staleness is confined to *imported* packages —
   still a drawback for cross-package nav, but not a whole-program one.)

One line: *go/types sees a program that is no longer the goal program, at
coordinates that don't round-trip to goal columns* — and no hybrid over the lowered
Go recovers exact goal identifier spans for the erased/synthetic constructs.

The native binder inverts all four: exact byte columns, operates on goal
constructs directly, is bidirectional by construction, and reads open buffers.
`go/types` is kept **only** for what it is good at — type-identity diagnostics
(implements/assignability/method sets) — and for the non-goal navigation fallback
(§3.5).

---

## 3. Target architecture: a located workspace symbol model

One new shared component, four capabilities layered on it. The binder is
**engine-neutral** and lives beside the checker so the compiler and every tool
share it (consistent with `docs/archive/REWRITE-ARCHITECTURE.md` §3: "tools consume `ast` +
`sema`").

```
  parse (per file, cached by version)
        │
        ▼
  bind (scopes: package▸file▸func▸block) ──▶ Object model
        │                                     Ident ▸ Object{declRange, kind, pkg}
        ▼
  package index (per pkg: name ▸ Object, all occurrences)
        │
        ▼
  workspace index (import graph + reverse refs across packages)
        │
        ├─▶ definition / hover        (cursor ▸ Object ▸ declRange)
        ├─▶ references / rename        (Object ▸ all occurrences ▸ WorkspaceEdit)
        ├─▶ implementation             (iface ▸ implementors; sealed ▸ variants)
        └─▶ non-goal fallback          (Go symbol ▸ go/types ▸ generated/real .go)
```

### 3.1 The binder (foundation — shared, in `internal/sema`)

A pass over the goal AST that builds a scope tree and resolves every identifier
occurrence to an `Object`. The `Object`/`Scope` API is the load-bearing contract —
**it is what to sign off before any code is written.**

Indicative shape (goal source; final names TBD at sign-off):

```go
// Object is a resolved declaration: what an identifier occurrence binds to.
type Object struct {
	Name    string
	Kind    ObjKind        // Func, Method, Type, Enum, Variant, Struct, Field,
	                        // Var, Param, Const, Package, Import
	Pkg     string         // owning package import path ("" = local/builtin)
	File    string         // declaring file (cleaned path)
	DeclRange Range         // exact byte range of the declaring identifier
	Exported bool
}

// Scope is one lexical scope with a link to its parent.
type Scope struct {
	Parent  *Scope
	Objects map[string]*Object
}

// Bindings is the binder's output for one package: the resolved view.
type Bindings struct {
	Decls   map[string]*Object        // package-level name ▸ Object (all files)
	Uses    map[*ast.Ident]*Object    // every occurrence ▸ what it binds to
	Defs    map[*ast.Ident]*Object    // declaring idents ▸ their Object
}
```

Requirements the binder must meet that `sema.Resolve` does **not** today:
- **Positions retained** — every `Object` keeps the declaring `Ident`'s byte range.
- **Scoped locals & params** — walk function bodies and parameter lists; a scope
  stack with shadowing, not a flat name map.
- **Struct fields & selectors** — resolve `x.Field` and `Enum.Variant`.
- **Bidirectional** — `Uses` (occurrence→decl) and `Defs` (decl→object) both.

Placement: new file(s) in `internal/sema` (e.g. `bind.goal`) producing `Bindings`
alongside the existing `Info`. If `sema` grows unwieldy it can graduate to
`internal/binder`, but starting in `sema` keeps resolution cohesive and lets the
checker adopt located bindings incrementally (retiring name-keyed lookups that
have caused comma-split bugs — `docs/archive/REWRITE-ARCHITECTURE.md:116`).

### 3.2 The package index

Per package, built by running the binder over **all** files in the directory
(reusing `project.Discover` + the LSP's open-buffer overlay):
- `Decls`: exported and unexported package-level `Object`s keyed by name.
- Occurrence table: every identifier occurrence → `Object`, for
  references/rename within the package.

This alone delivers within-package cross-file navigation and multi-file rename.

### 3.3 The module / import model (unify the two resolvers)

Introduce one module abstraction that both `cmd/goal` and the LSP consume,
subsuming `sema.DefaultResolver` and `cmd/goal`'s `moduleInfo`/`resolveLocalImport`.
It answers:
- import path ⇄ package directory (module-local, with `go list` fallback),
- a package's file set,
- import alias → import path within a file.

Cross-package resolution: a `pkg.Sym` selector resolves `pkg` (alias) → import
path → package index → exported `Object` → its `.goal` declaration range.

### 3.4 The workspace index and reverse graph

For workspace-wide references/rename, maintain:
- a **forward import graph** (generalized `discoverClosure`, made reusable and
  no longer forward-only), and
- a **reverse index**: symbol → all occurrences across every package that imports
  its package.

Rename produces a multi-file/multi-package `WorkspaceEdit`, respecting Go export
visibility (a cross-package rename touches only exported references).

### 3.5 Non-goal fallback (jump into real Go source, no transpile)

When a cursor resolves to a **non-goal** symbol (Go stdlib or third-party Go, for
which no `.goal` source exists), the native index has nothing to point at.
Navigation jumps into the **Go package's own source** — and does so **without
transpiling goal to Go and without `go/types`**.

Separate the two disk dependencies this touches:
- **goal's *generated* `.go` — not needed, avoided.** Nothing about locating a Go
  symbol requires emitting goal's transpile output. The earlier draft routed this
  through the depth stage (transpile current package → `go/types` → `Object.Pos()`);
  that is dropped as needless.
- **The target Go package's *own* source — required, but always already present.**
  Go-to-definition is a jump to a real file at a real position, so the destination
  must be a file. For stdlib that is the source shipped in `GOROOT` (present with
  any Go install); for third-party it is the module cache (present after
  `go mod download`). We do not generate it — Go put it there. This is exactly what
  gopls opens too; there is no in-memory-only definition target.

Approach (stdlib-only, reuses machinery that already exists):
1. Resolve the import path → package directory via the existing resolver
   (`DefaultResolver`: module-local walk + `go list` fallback, `foreign.goal:570`).
2. Parse the package's real Go source with stdlib `go/parser` — the same read
   `foreignDecls` already does (`foreign.goal:184`) — but **retain the declaration
   position** that enrichment currently discards.
3. Find the exported declaration by name → return its `.go` file + range.

Go has no overloading, so name lookup in the resolved package is unambiguous; the
basic jump needs no `go/types`. `go/types` stays a *later refinement* only for
method-through-interface/embedding resolution, not a dependency of the jump.

**Explicitly not adopted:** vendoring gopls / `golang.org/x/tools/go/packages`.
That breaks the **stdlib-only-analysis constraint** (the compiler's *analysis* stack
takes no third-party deps; note `go.mod` does depend on `urfave/cli/v3`, so "zero
third-party analysis/tooling deps" is the accurate framing, not "zero dependencies")
and is far heavier than the resolve-and-parse path above, which the codebase already
implements minus positions.

goal↔goal always prefers the `.goal` declaration; only genuinely non-goal symbols
take the Go jump. The rule is decided by whether the resolved `Object` has an owning
`.goal` package in the workspace index.

---

## 4. Build plan — four additive slices

Each slice ends at a green gate. The binder built in Slice 1 is extended, never
rewritten, by 2–4.

### Slice 1 — Package-local located binder (start here)

- Build the `Object`/`Scope`/`Bindings` model and the scoped binder in
  `internal/sema`, over all files of one package, including locals/params/fields.
- Point the LSP's `definition`/`references`/`rename` at the binder instead of the
  single-file `declIndex`. Rename becomes a multi-file `WorkspaceEdit` **within the
  package**.
- **Unlocks:** the struct-literal/field case, cross-file-within-package
  go-to-def, locals & params, within-package references/rename.
- **Gate:** go-to-def resolves a struct literal's type and a sibling-file symbol;
  rename edits all files in the package; existing LSP + checker suites green.

### Slice 2 — Cross-package resolution (imports)

- Land the unified module model (§3.3); resolve qualified `pkg.Sym` selectors to
  the imported package's exported `Object`.
- Read imported goal packages from **`.goal` source** (removing the "only
  enums+sealed cross the boundary" limitation), with open-buffer overlay for
  imported packages that are also open.
- **Unlocks:** go-to-definition and hover into imported goal packages — the
  headline goal.
- **Gate:** go-to-def from a `pkg.Foo()` call jumps into `pkg`'s `.goal`
  declaration across a module-local import.

### Slice 3 — Workspace-wide references / rename

- Build the forward import graph + reverse reference index (§3.4); make
  references/rename span the whole module with a multi-package `WorkspaceEdit`,
  export-visibility-aware.
- Add incremental freshness (§5) so the workspace index survives edits without
  reparsing the world.
- **Unlocks:** correct cross-package find-references and rename.
- **Gate:** renaming an exported symbol updates every importing package; closing/
  editing a file keeps the index consistent.

### Slice 4 — Go-to-implementation + non-goal fallback

- Advertise `implementationProvider`; answer interface→implementors and
  sealed→variants from the index (invert the `implements`/variant data).
- Add the non-goal fallback (§3.5): resolve import → parse the target's real Go
  source with `go/parser` → jump to the exported decl. No transpile, no `go/types`,
  no gopls. Retain the positions `foreignDecls` already discards.
- **Unlocks:** go-to-implementation; navigation into Go stdlib/third-party.
- **Gate:** implementation lists all `implements` types for an interface;
  go-to-def on `fmt.Println` opens its GOROOT source file.

---

## 5. Hard problems & mitigations

- **Freshness / incrementality.** A per-file parse+bind cache keyed by document
  version; invalidate a package's index on any member edit and invalidate
  dependent packages via the reverse import graph. Reuse the existing debounce
  machinery (`server.goal:245`). Mitigation: start Slice 1 with per-package
  rebuild (cheap: one directory), add cross-package invalidation in Slice 3.
- **Unsaved sibling / imported buffers.** The index must read open buffers, not
  just disk. Reuse `mergePackageView`'s overlay (`diagnostics.goal:200`) and
  extend it to imported packages in Slice 2.
- **Read `.goal`, not generated `.go`.** Building the index on goal source removes
  today's `.goal`-only-siblings limitation and works in a pure-source workspace.
  Generated `.go` is used **only** for the non-goal Go fallback (§3.5).
- **Visibility rules.** The binder enforces Go export semantics at the package
  boundary; cross-package references/rename touch exported references only.
- **Contextual `Enum.Variant(x)` ambiguity** (construct vs. destructure vs. call)
  is already resolved structurally by the AST node types — the binder keys off
  node kind, not spelling.
- **Two resolvers drift.** Unify behind one module model (§3.3) in Slice 2 so
  `cmd/goal` and the LSP cannot diverge.

---

## 6. Open questions for sign-off

1. **`Object`/`Scope`/`Bindings` API** (§3.1) — final field set and package home
   (`internal/sema` vs a new `internal/binder`). *Recommend: `internal/sema` now,
   graduate later if needed.*
2. **Should the checker adopt located bindings in Slice 1**, or only the LSP at
   first (checker migration deferred)? *Recommend: LSP first; migrate checks
   opportunistically once the binder is proven.*
3. **Incremental model depth** — per-package rebuild vs. finer-grained
   invalidation. *Recommend: per-package now, cross-package reverse-invalidation
   in Slice 3.*
4. **Non-goal jump target** — settled (§3.5): jump into the target's **real Go
   source** (GOROOT for stdlib, module cache for third-party) via resolve +
   `go/parser`, with no transpile, no `go/types`, and no gopls/x-tools dependency.
   goal's own generated `.go` is never required for this.

---

## 7. Slice 1 sign-off spec: the binder in detail

This is the concrete contract to approve before writing Slice 1. Names are
indicative; node references are grounded in `internal/ast/ast.goal`,
`goal_decl.goal`, and `goal_expr.goal`.

### 7.1 A simplification the AST hands us

`token.Pos` already carries `{Offset, Line, Col}` (`ast.goal` uses
`e.NamePos.Offset/Line/Col` throughout), and **every `Ident` has `NamePos`** plus a
computed `End()`. So a declaration's range is available directly from its `*Ident`
— no offset recomputation, no re-lexing. The binder's job is purely to *link*
occurrence idents to declaration idents; the positions are already on both ends. The
binder works in **byte offsets** only (`Ident.End()`'s `Col` arithmetic adds byte
length to a rune-based `Col`, and the lexer accepts Unicode identifiers, so `Col` is
not reliable — trust `Offset`).

**UTF-16 correction (was wrong in an earlier draft).** LSP positions are 0-based and
UTF-16 by default. The nav helpers this design reuses at the boundary —
`offsetForPosition` (`definition.goal:239`, which treats `Character` as a *byte*
index under a "source is ASCII" assumption) and `rangeOf` (`symbols.goal`, rune-based
`Col-1`) — are **not** UTF-16-aware. Only the *diagnostics* path is
(`utf16Char`, `diagnostics.goal:367`), and that is all `internal/lsptest/utf16_test.go`
covers. **Slice 1 must therefore make the inbound cursor→offset and outbound
offset→Range conversions UTF-16-correct** (lift the diagnostics-path logic into a
shared helper), or negotiate LSP 3.17 `positionEncoding: "utf-8"` where the client
supports it. Until then any line containing a non-ASCII rune (a string literal with
an emoji suffices) misresolves. This is a Slice 1 work item, not a free reuse.

### 7.2 The `Object` model

```go
enum ObjKind {
	Func           // FuncDecl, Recv == nil
	Method         // FuncDecl, Recv != nil
	TypeName       // TypeSpec
	Enum           // EnumDecl
	Variant        // Variant inside an EnumDecl
	Sealed         // SealedInterfaceDecl
	Field          // struct Field name / PayloadField
	Var            // ValueSpec(VAR), AssignStmt(DEFINE), range vars, pattern bindings
	Const          // ValueSpec(CONST)
	Param          // Field in FuncType.Params/Results, Recv, or TypeParams
	ImportName     // ImportSpec local name (the `pkg` in `pkg.Sym`)
	Label          // LabeledStmt (goto/break/continue targets)
	Builtin        // predeclared (len, cap, make, true, error, int, ...)
}

// ObjID is an Object's STABLE identity — the key everything matches on. It must be
// value-comparable and survive a package rebuild (fresh *Object pointers), because
// cross-package references/rename compare identity across independently-built
// packages (see §8.8, §10.2). NEVER compare Objects by pointer across a boundary.
type ObjID struct {
	Pkg    string   // owning package import path ("" = current/local, "builtin" = predeclared)
	Kind   ObjKind
	Name   string
	Parent string   // qualified name of the enclosing Object (receiver type / enum), or ""
}

// Object is a resolved declaration: what an identifier occurrence binds to.
type Object struct {
	ID        ObjID
	Pkg       string      // = ID.Pkg, for convenience
	Kind      ObjKind     // = ID.Kind
	Name      string      // = ID.Name
	File      string      // declaring file (cleaned path); "" for builtins
	DeclName  *ast.Ident  // the declaring identifier (carries NamePos/End); nil for builtins/foreign-Go
	Parent    *Object     // in-package enclosing Object (a Variant's Enum, a Method's/Field's owner type); or nil
	Exported  bool        // derived from Name's first rune (Go rule); gates cross-package lookup (§8.6)
}
```

Rules the model must hold, per the audit:

- **Identity is `ObjID`, not the pointer.** Within one build, pointer equality is a
  fast path; across packages or across a rebuild, match on `ID`. This closes the
  §8.8/§10.2 contradiction where a rebuilt `P` would strand stale `*Object`s in an
  importer's occurrence tables. Adding this later would be an Object-model change —
  so it is in the Slice 1 model now.
- **`Parent` carries structure, not scope.** Methods, variants, and fields are **not**
  package-scope names (see §7.4): a method `String` hangs off its receiver
  `TypeName` via `Parent`; a variant `Pending` hangs off its `Enum`. They are
  reachable through their owner, never as bare `Decls` entries — otherwise a bare
  local `Pending` would falsely resolve to the variant.
- **`DeclName`** (not a copied `Range`) keeps the range tied to the live identifier;
  it is `nil` for builtins and for foreign-Go symbols resolved by the Slice 4 jump
  (whose position lives in a Go `token.FileSet`, not a goal `Ident`).
- **`Pkg`/`File` populated now** (`""`/local) so **Slice 2 is a data-source swap, not
  a model change**.

### 7.3 The `Scope` tree and what opens a scope

```go
type Scope struct {
	Parent  *Scope
	Objects map[string]*Object   // value namespace: name ▸ Object
	Labels  map[string]*Object   // SEPARATE namespace for statement labels (Go rule)
}
```

Labels occupy their own namespace (a `loop:` label does not collide with a `loop`
variable), so they get a distinct map, resolved only from `BranchStmt.Label`
(`goal_stmt`/`ast.goal:865`) against the enclosing function.

Scope nesting, each grounded in a real node:

| Scope | Opened by | Declares |
|---|---|---|
| Universe | synthetic | builtins / predeclared identifiers |
| Package | the package (all files' `File.Decls` merged) | funcs, **types** (incl. enums/sealed), package var/const — **not** methods/variants (those hang off their owner via `Parent`, §7.4) |
| File | each `ast.File` | `ImportSpec` names (file-scoped, per Go) |
| Type-params | `TypeSpec.TypeParams` (`ast.goal:253`) | `type Pair[K, V] …` — K/V over the spec's type expression |
| Function | `FuncDecl` / `FuncLit` | `Recv` names; **receiver type params** (`func (b Box[T])` declares `T` from the receiver type expr, *not* `FuncType.TypeParams`); `FuncType.TypeParams`; `Params`; `Results` |
| Block | `BlockStmt` | `DeclStmt` vars/consts/types, `AssignStmt`(DEFINE) LHS |
| Control-init | `IfStmt.Init`, `ForStmt.Init`, `SwitchStmt.Init`, `TypeSwitchStmt.Init` | init-statement `:=` bindings, scoped to the stmt + its body |
| Range | `RangeStmt` (Tok == DEFINE) | `Key`, `Value` bound in the body scope |
| Type-switch | `TypeSwitchStmt.Assign` | the `v := x.(type)` binding, re-typed per clause |
| Case | `CaseClause` / `CommClause` | clause-local declarations |
| Match-arm | `MatchArm` | `VariantPattern.Binding`, `TypePattern.Binding` — scoped to that arm's `Body` |
| Label | per-function | `LabeledStmt.Label` (separate `Labels` namespace) |

Two goal/Go-specific notes:
- **Match-arm bindings** — a pattern's `Binding *Ident` (`goal_expr.goal:69,117`)
  declares a `Var` visible only inside that arm's `Body`.
- **Receiver type params** are declared by the receiver *type expression*
  (`(b *Box[T])`), a case Go's own binder handles specially; the walk must read `T`
  from `Recv`, not from `FuncType.TypeParams`.

### 7.4 The binder algorithm (per package)

Two passes over the package's parsed files, so forward references resolve (a call to
a function declared later, an enum used before its `enum` line):

**Pass 1 — declare.** Walk every file's top-level `File.Decls` and populate the
**Package** scope with *only genuine package-scope names*: `FuncDecl.Name` where
`Recv == nil` (Func), `TypeSpec.Name` (TypeName), `EnumDecl.Name` (Enum),
`SealedInterfaceDecl.Name` (Sealed), `GenDecl(VAR/CONST)` `ValueSpec.Names`. In the
**same pass**, attach the non-package-scope members via `Parent`:

- a `FuncDecl` with `Recv != nil` → a `Method` `Object` hung off its receiver
  `TypeName` (keyed by `(receiver, name)`), **not** placed in `Decls`. Two `String`
  methods on different receivers no longer collide, and a bare `String` cannot
  falsely resolve to one.
- each `Variant.Name` → a `Variant` `Object` hung off its `Enum` via `Parent`, reached
  only through `Enum.Variant` selectors or (contextually) inside a match arm — never
  as a bare `Decls` entry.
- struct/payload `Field`s → hung off their owning `TypeName`/`Enum`.

`init` functions (multiple `func init()` are legal) and blank `_` declarations are
**not** keyed by name — record them in a side list so a name-keyed `Decls` map never
has to hold duplicates or the blank identifier. This generalizes today's
`buildDeclIndex` (`definition.goal:68`) from one file to the package and from a
`Range` map to `Object`s.

**Pass 2 — resolve.** Walk each file's decls and bodies with a scope stack
(push/pop per §7.3). Declaration order matters: **resolve a statement's RHS before
declaring its LHS**, so `x := x` binds the RHS to the outer `x`, not to itself;
params bind at function entry, pattern bindings at the arm. For every identifier:

- **Bare `*Ident` in value/type position** → look up the scope chain → `Object`;
  record in `Uses[ident]`. Unresolved ⇒ leave absent (best-effort, matches today).
- **Bare variant pattern in a match arm** (`Pending =>`, the spec's canonical form,
  where `VariantPattern.Enum == nil`, `goal_expr.goal:66`) → resolving the tag needs
  the **subject's** enum type, i.e. `typeOf(MatchExpr.Subject)` — a Slice 2 step.
  **In Slice 1 a bare-tag pattern is left unresolved** (the qualified `Enum.Variant`
  pattern resolves fine). Named explicitly so the flagship `match` construct's
  partial coverage in Slice 1 is not mistaken for a bug.
- **`SelectorExpr{X, Sel}`** →
  - `X` resolves to an `ImportName` ⇒ `pkg.Sym` — **deferred to Slice 2**.
  - `X` resolves to an `Enum` ⇒ resolve `Sel` against that enum's variant set (via
    `Parent`).
  - `X` is a value whose type is **syntactically evident** ⇒ resolve `Sel` against
    that type's fields/methods. Slice 1 covers only the evident cases (a
    `CompositeLit{Type: Point}` key against `Point`'s fields; a method's own receiver
    fields). Arbitrary `someExpr.field`/`.method` needing inference is the bounded
    `typeOf` step (§8.5), **explicitly out of Slice 1**. Left unresolved, not wrong.

**Method-call go-to-def (regression guard, B6).** Today `x.Foo()` resolves by *name*
(`refFunc(fun.Sel)`, `definition.goal:139`) — imprecise but useful. The binder leaves
`value.method` unresolved until §8.5, so a naive switch **regresses** this. Slice 1
therefore keeps a **name-keyed method fallback**: when a `Sel` in call position
matches exactly one package method name, offer it as a *definition* result, tagged
best-effort. This fallback is **never** used for references or rename (which require
exact resolution, §7.5). So "the binder is a superset of today" holds for definition
without the fallback being trusted for edits.

Output per package (occurrences carry their file, since `ast.File` has no filename
and `token.Pos` no file — references/rename and range-building both need it):

```go
type Bindings struct {
	Pkg     string                       // import path ("" for the main/local package)
	Files   []string                     // member file paths
	Texts   map[string]string            // file path ▸ source text (for building Ranges)
	Decls   map[string]*Object           // package-scope names ONLY (no methods/variants)
	Members map[ObjID][]*Object          // owner ObjID ▸ its methods/variants/fields
	Uses    map[*ast.Ident]*Object       // every resolved occurrence ▸ its Object
	Defs    map[*ast.Ident]*Object       // declaring idents ▸ their Object
	// reverse index for references/rename, matched by stable ObjID (§7.2), with file:
	Occurrences map[ObjID][]Occurrence    // Occurrence = {file string; ident *ast.Ident}
}
```

### 7.5 How each LSP request becomes a query

Given a cursor `(uri, line, char)` → byte offset (existing `offsetForPosition`) →
find the `*ast.Ident` whose `[Pos().Offset, End().Offset)` covers it (a positional
walk, or a precomputed sorted occurrence list):

- **definition** → `obj := Uses[ident]` (or `Defs[ident]`) →
  `Location{URI: fileURI(obj.File), Range: rangeOf(obj.DeclName)}`. `obj.File` may be a
  **sibling file** in the same package — the cross-file win.
- **references** → resolve `ident → obj` → `Occurrences[obj.ID]` → `[]Location`
  (respecting `IncludeDeclaration`).
- **rename** — **gated by resolution completeness (B1).** An incomplete occurrence
  set does not produce a *safe partial* like definition does; it produces a **broken
  program** (renaming a field but missing the `p.X` uses whose receiver type wasn't
  evident). So rename is offered **only for `ObjKind`s whose resolution is provably
  total** in the current slice: package-level `Func`/`TypeName`/`Enum`/`Sealed`,
  `Var`/`Const`/`Param` locals, and `Label`. For `Field`, `Method`, and `Variant`,
  rename is **refused with a clear message** (or gated behind explicit confirmation)
  until resolution for that symbol is provably complete — never silently partial. The
  same occurrence set as references, grouped into per-file edits (validate `isIdent`,
  reuse `references.goal:283`), returned as one `WorkspaceEdit`.
  - **Protocol (B9):** multi-file rename edits sibling files that may not be open, so
    it must use `OptionalVersionedTextDocumentIdentifier` (null version) for those —
    `versionedTextDocumentIdentifier.Version` is a non-optional `int` today
    (`protocol.goal:294`) and needs an optional-version variant. Honor the client's
    `workspace.workspaceEdit.documentChanges` capability. This is Slice 1 protocol
    work, not an afterthought.
- **prepareRename** (new, cheap) → clients probe rename validity before prompting;
  answer from the same gate so a refused kind never shows a rename box.
- **hover** → `obj.Kind` + signature rebuilt from the decl node.
- **documentHighlight** (new, cheap once `Occurrences` exists) → same-file subset of
  the occurrence set.
- **documentSymbol** → re-expressed over `Defs` filtered to the file (optional).

### 7.6 Server integration

Add a **package-bindings cache** on `Server`:

```go
type pkgBindings struct {
	versions map[string]int      // OPEN file path ▸ doc version used to build
	stamps   map[string]int64    // DISK file path ▸ mtime (or content hash) used to build
	bindings *sema.Bindings
}
// keyed by package directory:
bindingsCache map[string]*pkgBindings   // guarded by a mutex
```

- On a nav request for `uri`: `dir := filepath.Dir(path)`; assemble the package file
  set with the existing overlay (`mergePackageView`, `diagnostics.goal:200`) so open
  buffers win over disk. Reuse the cache **only if both** the open-buffer `versions`
  **and** the disk-file `stamps` still match; else re-bind and store.
- **Disk-change invalidation (B8):** the version cache tracks only open buffers, so a
  sibling changed on disk (git checkout, `goal fmt`, codegen) would otherwise never
  invalidate. Either stamp disk-sourced members by mtime/content-hash (above), or —
  simplest and matching the diagnostics path — **re-read the directory per nav
  request** (diagnostics already re-reads disk every compile, so this is proven cheap
  for one package).
- Serialize builds under a mutex; queries read an immutable `*Bindings` snapshot,
  mirroring `analysisMu` (`server.goal:56`). Note the current request loop is
  single-threaded (`server.goal:104`); a slow bind blocks other requests — acceptable
  for one package in Slice 1, but see §10.7 (cancellation) once Slice 3 adds
  module-wide operations.

### 7.7 Test strategy

- **Binder unit tests (in `internal/sema`)** — table-driven, fully in-memory: a
  package as `map[filename]src`, a cursor marker, the expected declaring range.
  Assert `Uses`/`Defs`/`Occurrences` directly. Covers locals, params, shadowing,
  forward refs, enum/variant, struct-literal keys, match-arm bindings, `_` non-binding.
- **LSP integration tests (`internal/lsptest`)** — drive `NewServerWithIO` with an
  injected multi-file `dirReader` (no disk, no `go` toolchain), `didOpen` the files,
  and assert `definition`/`references`/`rename` payloads — including a definition
  that lands in a **sibling file** and a rename that edits **two files**.
- Keep the existing single-file nav tests green through the switchover — the binder
  is a **definition** superset (with the §7.4 method fallback), though `value.method`
  is best-effort until §8.5. Delete the ad-hoc `declIndex`/`refVisitor` only once the
  binder subsumes them. Add UTF-16 cases (a non-ASCII line) to the nav suite, since
  §7.1 makes that a Slice 1 correctness item.

### 7.8 Slice 1 scope boundary (explicit)

**In:** one package, all files; locals, params, shadowing (incl. `x := x`); type
params + receiver type params; labels (separate namespace); package-scope
funcs/types/enums/sealed/vars; **qualified** `Enum.Variant`; struct-literal type
names and their keys; match-arm *binding* variables; within-package cross-file
definition/references; **gated** rename (§7.5); UTF-16-correct positions;
`Object.ID`/`Pkg` populated so Slices 2–3 slot in.

**Out (named so they are not mistaken for bugs):** bare-tag match patterns (need
`typeOf(Subject)`, Slice 2); `pkg.Sym` cross-package resolution (Slice 2); arbitrary
`value.field`/`value.method` needing inference (bounded `typeOf`, Slice 2 — only a
best-effort method-name fallback for *definition* in Slice 1); rename of
`Field`/`Method`/`Variant` (refused until resolution is total); go-to-implementation
and the Go jump (Slice 4). Reads degrade to "no result"; **rename degrades to
"refused," never to a partial edit.**

---

## 8. Slice 2 sign-off spec: cross-package (import-aware) resolution

Slice 2 is the headline goal: go-to-definition and hover **into the goal packages a
file imports**. It is built as a **data-source extension of Slice 1's binder** — the
`Object` model does not change (it already has `Pkg`/`File`), and the selector
resolution deferred in §7.4 is completed here. This slice resolves the deferred
"type-of-expression" question, because member access across a package boundary
(`pkgValue.Method`) needs it just as same-package `value.field` does.

### 8.1 The unified module model

Introduce **one** module abstraction both `cmd/goal` and the LSP consume, retiring
the drift between `sema.DefaultResolver` and `cmd/goal`'s
`moduleInfo`/`resolveLocalImport`/`pkgImportPath` (`cmd/goal/main.go`). Its kernel
already exists and is correct — `moduleResolve` + `readModulePath`
(`foreign.goal:582-625`) — so this is consolidation, not new algorithm:

```go
type Module struct {
	Root    string   // dir of the nearest go.mod
	Path    string   // module path from `module` directive
}

// resolve an import path to its package directory (module-local first, `go list` fallback)
func (m *Module) DirFor(importPath string) (dir string, local bool, err error)
// invert: a directory to its import path (module-local only)
func (m *Module) ImportPathFor(dir string) (string, bool)
```

`DirFor` **is** today's `DefaultResolver` (`foreign.goal:575`); `ImportPathFor` **is**
`cmd/goal`'s `pkgImportPath` (`main.go:1034`); `local` is `isModuleLocal`
(`main.go:1047`). Both call sites become wrappers so they cannot diverge (§5 "two
resolvers drift"). The LSP already holds the resolver seam (`server.goal:58`), so
this is a substitution behind the same seam.

### 8.2 Package-addressable index

Slice 1's bindings cache is keyed by directory. Slice 2 adds **import-path
addressing**: given an import path, resolve it to a dir via `Module.DirFor`, then
build-or-reuse that package's `Bindings` exactly as for the current package (same
binder, same overlay). No new index type — the same `map[dir]*pkgBindings` with a
thin `importPath → dir → Bindings` lookup in front.

Resolution stays **lazy / pull-based**: a `pkg.Sym` query resolves and binds only
the one imported package it needs. Eagerly walking the whole import graph is Slice 3
(needed only for reverse queries), so Slice 2 does not build a workspace graph.

### 8.3 Resolving qualified selectors (completing §7.4)

The file-scope `ImportName` object carries its import path. Resolution of
`SelectorExpr{X, Sel}` when `X` binds to an `ImportName` with path `P`:

1. `dir, local, _ := module.DirFor(P)`.
2. If `local` and the dir holds `.goal` files → build that package's `Bindings`
   (§8.4); `obj := imported.Decls[Sel.Name]`; require `obj.Exported` (§8.6). The
   returned Object carries the imported symbol's `ID` (`ID.Pkg == P`), `File`, and
   `DeclName` — cross-package matches use `ID`, never the pointer (§7.2). **This is
   the jump into the imported `.goal` source.**
3. Selector chains resolve left-to-right on the same machinery:
   `pkg.Enum.Variant` (imported enum → its variant, via `imported.Members[enum.ID]`),
   `pkg.Type` then a further `.Method`/`.Field` (via `Members` + the type-of step,
   §8.5). Cross-package member visibility still requires `Exported`.
4. If `P` is **not** module-local, or the dir has no `.goal` (an external/Go
   package) → hand off to the Slice 4 non-goal Go jump (§3.5). Slice 2's precise
   win is **module-local goal imports**; Go/stdlib is Slice 4.

Import-name binding detail: an **aliased** import (`import m "mathx"`) declares
`ImportName{Name:"m", Path:"mathx"}` directly from `ImportSpec.Name`
(`importAlias`, `foreign.goal:130`). An **unaliased** import (`import "mathx"`)
declares under the imported package's *own* declared name — which requires reading
that package's `package` clause (`File.Name`). Resolve this lazily: on first
`ident.Sel` where `ident` is an unresolved bare name matching no local, check
whether it is an unaliased import's package name by resolving each import's package
clause (cheap — one file's header) and cache it.

### 8.4 Reading imported goal packages from source (removes a real limitation)

Nav reads the imported package's **`.goal` source** through Slice 1's binder, so it
sees **all exported declarations with positions**. This deletes the current
boundary limitation where a `.goal`-only sibling exposes *only* exported enums +
sealed sets (`goalForeignDecls`, `foreign.goal:330`) — that restriction exists
because `EnrichForeign` reconstructs facts from generated `.go`; the binder has no
such dependency.

Note the division of labor: `EnrichForeign` stays as the **checker's** cross-package
*type-fact* source (arities for `?`, field sets for depth checks) keyed by
`alias.X`; the binder is the **navigation** source keyed by located `Object`. They
coexist in Slice 2. Unifying them (binder becomes the checker's fact source too) is
an attractive follow-on but is **not** required here — flagged, not scoped.

### 8.5 The bounded type-of step (resolves the §7 deferral)

Member selectors (`value.Field`, `value.Method`) need the *type* of the receiver.
Slice 2 adds a deliberately shallow `typeOf`:

```go
// typeOf reports the declared type Object of an expression, when statically evident.
func (b *binder) typeOf(x ast.Expr, scope *Scope) (*Object, bool)
```

The boundary is definable, but **only if written as an explicit case list with
tests** — otherwise it creeps toward full inference. Cases it **resolves** (each
syntactically evident, no flow analysis):
- an `Ident` bound to a `Var`/`Param`/`Field` whose declaration has an explicit
  `Type` expression → that type name's `Object` (chase `type A = B` aliases and
  `type M Point` named-of-named to the underlying type for member lookup);
- a `:=` whose RHS is a `CompositeLit`, or `&CompositeLit` (a `UnaryExpr`/`StarExpr`
  wrapping it, e.g. `x := &Point{}`) → the literal's `Type`;
- a `:=` whose RHS is a `CallExpr` to a func/method with a **single** known result →
  that result type; a **conversion** `T(x)` (callee resolves to a `TypeName`) → `T`;
- the receiver inside a method body → the receiver's `TypeName`.

Cases it **explicitly refuses** (returns `false` → selector unresolved, and — per B1
— rename of the selector target refused, never partial): multi-value `a, b := f()`
(result-index mapping), interface-typed receivers resolved to a dynamic type, and any
value whose type needs real inference. Resolving an interface value's *static* method
to the interface's method decl is fine for **definition** but **must not** drive
rename (folds into the B1 gate).

Note this introduces a **third** type representation alongside sema's type-*strings*
and go/types (§8.4). That coexistence is acceptable, but design the binder's type
objects so they can later subsume `sema.FuncSig`/`Field` rather than forking a fourth.

### 8.6 Visibility

Cross-package resolution returns **exported** symbols only. Derive `Exported` on
`Object` from the Go rule (first rune upper-case). Same-package resolution (Slice 1)
ignores it; cross-package lookup in §8.3 requires it. This also gates §8.4's imported
`Decls` — an unexported imported symbol resolves to "no result," matching Go
visibility.

### 8.7 What Slice 2 delivers vs. explicitly defers

- **Delivers:** go-to-definition and **hover** into imported module-local goal
  packages; `pkg.Func`, `pkg.Type`, `pkg.Enum.Variant`, and — via §8.5 —
  `pkgValue.Method`/`.Field`; plus the same member access *within* a package.
- **Defers to Slice 3:** cross-package **references and rename**. Finding every
  reference to an exported symbol requires scanning all *importers*, which needs the
  reverse import graph (Slice 3). At Slice 2, references/rename remain
  **package-scoped** (correct within the declaring package, silent about other
  packages) — an honest partial, not a wrong answer. A cross-package rename must be
  refused or clearly scoped until Slice 3.
- **Defers to Slice 4:** jumping into **Go/stdlib** imports (the non-goal path,
  §3.5) and go-to-implementation.

### 8.8 Freshness & caching across packages

The bindings cache now holds the current package **and** imported packages, keyed by
dir. Two correctness rules the audit forced:

- **Match by `ObjID`, never by pointer (B2).** A rebuild of package `P` allocates
  fresh `*Object`s. Any place that compares "is this the same symbol?" across a
  package boundary or across a rebuild — references, rename, the `Occurrences` index
  (§7.4) — compares `Object.ID`, the stable value key. This is why identity lives in
  the Slice 1 model, not bolted on here. It means the earlier draft's "don't cache
  resolved cross-package Objects" is unnecessary: caching a resolved Object is safe
  because it is re-*matched* by `ID`, and a rebuilt `P` simply produces Objects with
  the same `ID`s.
- **Pin a per-query snapshot (B2, race).** Binds run on debounce/timer goroutines
  while requests run on the main loop. A single reference/rename query must resolve
  the cursor symbol **and** scan candidate packages against **one** immutable
  snapshot of each consulted package's `Bindings`. Grab the snapshot pointers under
  the cache mutex once at the start of the query; do not re-fetch mid-scan, or the
  cursor-side and scan-side could see different builds and split identity.

Invalidation:
- An imported package **open** in the editor invalidates on `didChange` (version
  check, Slice 1). Importers need no push-invalidation: a reference query re-scans
  live through the (freshly rebuilt) imported `Bindings` and matches by `ID`.
- An imported package **on disk only**: read once, cache by dir with an mtime/hash
  stamp (§7.6); the server receives no `didSave` for files it hasn't opened, so a
  coarse mtime check — not a `didSave` hook — is the correct trigger. Watched-file
  events (Slice 3) make this precise.

### 8.9 Slice 2 scope boundary (explicit)

**In:** module-local goal imports; qualified `pkg.Sym` go-to-def + hover; selector
chains; the bounded `typeOf` for member access (same- and cross-package); export
visibility; the unified `Module` model replacing both resolvers; imported packages
read from `.goal` source (removing the enums+sealed-only boundary).

**Out:** cross-package references/rename (Slice 3); Go/stdlib jump and
implementation (Slice 4); full type inference for non-evident receiver types
(remains a bounded `typeOf`, extended only as needed); dot-import name injection
(`. "pkg"`) and dynamic-dispatch interface member resolution — both left unresolved,
never wrong.

---

## 9. Slice 4 sign-off spec: go-to-implementation + the Go jump

Two independent capabilities, grouped because both read data the earlier slices
already produce. Neither depends on Slice 3.

### 9.1 Go-to-implementation semantics in goal

`textDocument/implementation` maps to goal's closed-hierarchy constructs:

| Cursor on | Returns | Scope |
|---|---|---|
| an **enum** name | its variants (the enum's "implementations") | **local & precise** — variants are declared inside the `EnumDecl` |
| a **struct** with an `implements` clause | the interface(s) it implements (inverse jump) | **local** — read off the struct |
| a **sealed interface** name | every type declaring `implements ThatInterface` | **module-wide** (see §9.3) — needs the Slice 3 graph for completeness |
| a **regular (non-sealed) interface** name | implementors in the module | **module-wide, best-effort** — needs Slice 3 |

The **enum** row is the precise, fully-local one; the sealed/regular-interface rows
are module-scoped (§9.3) and reach full completeness only with Slice 3's graph.

### 9.2 The located `implements` relation

The binder already visits `StructType.Implements` (`ImplementsClause`, used today at
`implements.goal:46-54`) and enums carry `Variant.Parent`. Extend `Bindings` with a
located relation built during Pass 2:

```go
// on Bindings (keyed by stable ObjID, not pointer — §7.2/B2):
Implementors map[ObjID][]*Object   // interface/enum ▸ implementor/variant Objects
Implements   map[ObjID][]*Object   // struct ▸ interfaces it declares implements
```

Both sides store located `Object`s (so the result is a real jump target), derived by
pairing the existing name-list data (`info.SealedImpls`, already cascaded up nested
sealed hierarchies by `cascadeSealedImpls`, `resolve.goal:119`) with the `TypeName`
`Object`s. Enum→variant is the inverse of the enum's `Members` (§7.4) — no new scan,
and fully local. The sealed-interface relation is only *complete* at module scope
(§9.3): a package's `Bindings` holds the implementors declared **in that package**;
Slice 3 unions across the module.

### 9.3 sealed scope: module-wide (corrected)

An earlier draft claimed a sealed interface's implementors are closed to its
*declaring package*. **That contradicts the spec** — the language spec says the
declaring **module** owns the implementor set (spec §2.1: "the declaring module owns
the full set"; §2.6: "compiler gathers all implementors in the module"). The
soundness rule (a *consumer* cannot add a variant) is about closure against
downstream modules, not package confinement. And today's checker does **not** reject
a cross-package `implements pkg.Sealed`: `CheckImplements` *defers* any qualified
interface with a warning (`implements.goal:72`), so the violation would only surface
at `go build`. So package-closure is neither the spec's rule nor an enforced
invariant. **Decision: sealed is module-wide** (matches the spec).

Consequence for go-to-implementation:
- **Enum → variants** stays local and precise (variants live in the `EnumDecl`).
- **Sealed interface → implementors** is **module-scoped**: complete only with the
  Slice 3 reverse-import graph. Within Slice 4 alone it is **best-effort** from
  packages already loaded (the current + imported ones), same as a regular interface.
- **Regular interface** — likewise module-wide, best-effort in Slice 4, complete in
  Slice 3.

So Slice 4 ships enum implementation as precise, and sealed/regular-interface
implementation as best-effort; Slice 3 (§10.6) closes both to module completeness.
Still never wrong — only, until Slice 3, possibly incomplete, and the response should
not claim exhaustiveness it can't guarantee.

### 9.4 Request handlers

- `implementation(pos)` → resolve `ident → Object`; if `Sealed`/`Enum` → return
  `Implementors[obj]` locations; if a struct with a clause → `Implements[obj]`; if a
  regular interface → best-effort implementors (§9.3).
- **Cheap bonus enabled here:** `textDocument/typeDefinition` — cursor on a value →
  `typeOf` (§8.5) → the type `Object`'s decl. Costs almost nothing once §8.5 exists;
  include it in this slice if desired.

### 9.5 The Go jump (non-goal fallback, §3.5) — mechanics

When resolution lands on a **non-goal** symbol — a Go/stdlib import, or an *external*
goal package present only as generated `.go` — jump into that Go source. The
machinery is `foreignDecls` (`foreign.goal:149`) with **positions retained**:

1. `dir, _, _ := module.DirFor(importPath)` (§8.1); for stdlib/third-party this
   returns the GOROOT / module-cache directory via the `go list` fallback.
2. Parse the package's Go files with `go/parser` into a `token.FileSet` — this is
   the exact loop `foreignDecls` runs today (`foreign.goal:184-188`).
3. Find the exported declaration by name in the Go AST — the same `*goast.GenDecl`
   (types/vars/consts) and `*goast.FuncDecl` (funcs; methods via
   `foreignRecvBase`, `foreign.goal:465`) walk (`foreign.goal:208-240`) — and read
   `fset.Position(nameIdent.Pos())` for its **file, line, and column**.
4. Return `Location{URI: file://<that Go file>, Range}`. The target sits outside the
   workspace (GOROOT / cache / a colocated generated `.go`); editors open it
   read-only, which is the expected behavior.

Selector forms resolve the same way: `pkg.Fn` / `pkg.Type` → top-level decl;
`pkg.Type.Method` → `FuncDecl` whose receiver base is `Type` and name is `Method`.
No `go/types`, no transpile, no gopls — only stdlib `go/parser` over source Go
already places on disk. This is also the path for the sign-off decision "also jump
into generated Go": an external goal package with no `.goal` on disk resolves through
its generated `.go` by exactly this route.

Honest caveats: (a) the jump needs the target source present — stdlib always is
(GOROOT; a `-nosrc` distro install degrades to "no result"), third-party needs
`go mod download` to have populated the cache. (b) Go has no overloading, so name
lookup is unambiguous; `go/types` would only be needed for
method-set-through-embedding, a later refinement. (c) **Build tags:** parsing *all*
`.go` files in the dir can surface a symbol defined per-platform in the wrong
platform's file — a *plausible-but-wrong* jump. Mitigate with deterministic file
ordering (prefer the current GOOS/GOARCH via a minimal `//go:build`/name-suffix
filter); full constraint evaluation is out of scope. cgo and generics parse fine with
stdlib `go/parser`.

### 9.6 Capability registration

Advertise `implementationProvider: true` in `InitializeResult`
(`server.goal:124-136`) and route `textDocument/implementation` (and, if included,
`textDocument/typeDefinition`) in `handle` (`server.goal:155-164`), mirroring the
existing definition/references/rename wiring.

### 9.7 Freshness

- The `Implementors`/`Implements` relations rebuild with their package's `Bindings`
  (same cache as Slices 1–2). **Enum** implementation is complete per-package; the
  **sealed/regular-interface** relations are per-package fragments unioned across the
  module only in Slice 3, so Slice 4 must present them as best-effort.
- The Go-jump parses the target Go package lazily and caches it by directory; GOROOT
  / cache contents are effectively immutable during a session, so no invalidation is
  needed beyond process lifetime.

### 9.8 Slice 4 scope boundary (explicit)

**In:** go-to-implementation for **enums** (precise, local); struct→interface
inverse; **sealed/regular-interface** implementors **best-effort** from loaded
packages (module completeness deferred to Slice 3, §9.3); the Go jump into
stdlib/third-party/external-generated Go via `go/parser`+positions (with
current-platform file filtering); optional `typeDefinition`.

**Out:** module-complete sealed/regular-interface implementation (Slice 3 reverse
graph); method-set-through-embedding into Go (the `go/types` refinement); jumping into
a target whose Go source is not on disk (degrades to no result). Nothing produces a
wrong jump; incomplete implementation results must not be presented as exhaustive.

---

## 10. Slice 3 sign-off spec: workspace-wide references & rename

Slice 2 gives cross-package *reads* (go-to-def/hover) by resolving *outward* along a
file's imports. References and rename need the opposite direction — *who refers to
this symbol* — which requires knowing every **importer** of the declaring package.
That is the reverse import graph, and it is the whole of Slice 3.

### 10.1 The reverse import graph

A module-scoped graph of packages:

```go
type ImportGraph struct {
	Forward map[string][]string   // package import path ▸ paths it imports
	Reverse map[string][]string   // package import path ▸ paths that import it
	DirOf   map[string]string     // import path ▸ package directory
}
```

- **Build (once, on initialize):** walk the module's `.goal` files with
  `project.Discover` (`project.goal:53`); for each package, extract *only its import
  specs* — a cheap parse, not a full bind — reusing `importPath`/`importAlias`
  (`foreign.goal:130-147`). This is `cmd/goal`'s `packageImports`/`discoverClosure`
  (`main.go:892,1054`) generalized from a forward closure into a reusable
  bidirectional graph, moved out of `cmd/goal` into the shared module model (§8.1).
  Import-spec extraction over a whole module is inexpensive; full `Bindings` are
  still built lazily per §8.2.
- **Scope:** one module (the `go.mod` from §8.1). Multi-module / `go.work`
  workspaces are out (§10.8). `replace` directives are honored only via the `go list`
  fallback in `Module.DirFor` (§8.1).

### 10.2 Cross-package references

To list all references to an exported symbol `S` declared in package `P` (with stable
identity `S.ID`, §7.2):

1. **Local:** `P`'s own `Bindings.Occurrences[S.ID]` (Slice 1).
2. **Importers:** for each `Q` in `graph.Reverse[P]`, build `Q`'s `Bindings` (Slice 2
   resolution makes `Q`'s `alias.S` selectors resolve to an Object with **the same
   `ID`** as `S`), and collect occurrences whose resolved `Object.ID == S.ID`.
3. Union → `[]Location` (each `Occurrence` carries its file, §7.4).

The load-bearing correctness property: matches are by **stable resolved identity**
(`ObjID`), not by pointer and not by name (B2). An `alias.S` in `Q` that resolves
elsewhere, or a local `S` in `Q`, is never included. Pin one snapshot of `P` and each
scanned `Q` for the whole query (§8.8) so identity can't split mid-scan.

Cost is bounded by `|Reverse[P]|` (typically a handful of packages), not module size.

### 10.3 Cross-package rename

Same occurrence set as §10.2 → one `WorkspaceEdit` of per-file `TextDocumentEdit`s
across `P` and its importers, using `OptionalVersionedTextDocumentIdentifier` for
files that aren't open (§7.5/B9). Correctness rules:

- **Gate first (B1).** The §7.5 rename gate applies module-wide: `Field`/`Method`/
  `Variant` rename stays refused until resolution is provably total. A cross-package
  field rename with a best-effort `typeOf` would silently miss uses in importers — the
  worst version of the B1 hole — so it must be refused, not attempted.
- **Alias-aware edits.** In an importer the reference is `alias.S`; rename replaces
  **only the `Sel`** (`S`→`NewName`), never the alias, and each importing file may use
  a different alias — computed from each occurrence's own `Sel` ident range.
- **Identity-scoped.** Only idents whose resolved `Object.ID == S.ID` are edited.
- **Visibility guard.** If the rename flips exported/unexported (first-rune case), it
  changes cross-package visibility — refuse or require confirmation. Reject a
  `NewName` that collides in `P`'s package scope.

Atomicity: validate the full set (all files parse, `NewName` legal via `isIdent`, no
collision) **before** returning, so a rename is all-or-nothing.

### 10.4 Incremental invalidation

Keep the graph and the per-package `Bindings` cache fresh without rebuilding the world:

- **On `didChange`/`didSave` to a file in package `P`:** rebuild `P`'s `Bindings`.
  Re-extract the file's import specs; **if the import set changed**, patch
  `graph.Forward[P]` and the affected `Reverse` edges. Importers need no rebuild:
  reference/rename pull from `Reverse[P]` at query time and re-match by `ObjID` against
  the freshly rebuilt `P` (§8.8) — freshness is a property of querying through the
  graph, not of push-invalidation.

### 10.5 File creation / deletion and watched files

Add/remove of a `.goal` file, or a change to its `package`/`import` clauses, changes
the graph. Register `workspace/didChangeWatchedFiles` (a new client capability) to
receive create/delete/rename events and patch `Forward`/`Reverse`/`DirOf`
incrementally; on `didOpen` of a not-yet-known file, lazily fold it in. A full graph
rebuild is the fallback if events are missed (cheap: import-spec parse only). This is
also the correct trigger for invalidating on-disk imported packages (§8.8), which fire
no `didSave`.

### 10.6 What Slice 3 completes elsewhere

- **Sealed and regular-interface go-to-implementation (§9.3).** With the graph,
  "implementors anywhere in the module" is answerable: scan the module for
  `implements ThatInterface` (for a sealed interface, this is where its
  spec-mandated *module-wide* implementor set is finally complete). Slice 4's enum
  implementation was already precise; this closes both interface cases to module
  completeness.
- **`workspace/symbol` (bonus).** The graph's `DirOf` plus each package's
  `Bindings.Decls` is a ready-made workspace symbol table — a near-free add.

### 10.7 Scale, performance & cancellation

- References/rename: O(importers of `P`), not O(module).
- Graph build: one import-spec parse per file at startup; maintained by deltas. No
  full bind of the module is ever required.
- **Cancellation (from the audit).** The request loop is single-threaded
  (`server.goal:104`); a module-wide rename over a widely-imported base package blocks
  `didChange` and every other request, and there is no `$/cancelRequest` handling
  today. Slice 3 should add request cancellation (and surface progress via the LSP
  progress API, `log()`-ing the importer count) so a large operation neither hangs the
  loop nor appears frozen. State the threading model explicitly when building this.

### 10.8 Slice 3 scope boundary (explicit)

**In:** module-wide references and (gated) rename by stable `ObjID`; alias-aware,
visibility-guarded, atomic `WorkspaceEdit` with optional-version edits; the reverse
import graph and its incremental + watched-file maintenance; module-complete
sealed/regular-interface implementation; request cancellation; optional
`workspace/symbol`.

**Out:** multi-module / `go.work` (single `go.mod` only); references into **Go/stdlib**
symbols (read-only externals — the Go jump answers *their* definition, while the graph
answers "who references them on the goal side"); renaming into third-party code
(never).

---

## 11. Status of this design

- §1–3: problem, decision (native binder, not `go/types`), and target architecture — **settled**.
- §4: all four slices at plan level — **settled**.
- §7 (Slice 1), §8 (Slice 2), §9 (Slice 4), §10 (Slice 3): **sign-off-grade** detail.
  Section order is narrative (1→2→4→3), not build order (below).

**Audited (Fable-5) and revised.** An adversarial audit verified the doc's
`file:line` claims against the code and the language spec. Corrections folded in:

- **Object identity is a stable `ObjID`, not a pointer** (§7.2) — closes the
  §8.8/§10.2 contradiction; required for cross-package references/rename across
  rebuilds, so it is in the Slice 1 model.
- **Methods/variants hang off their owner via `Parent`, not package scope** (§7.2,
  §7.4) — a bare local can no longer falsely resolve to a variant, and method names
  no longer collide.
- **Rename is gated by resolution completeness** (§7.5, §10.3) — `Field`/`Method`/
  `Variant` rename is refused, not silently partial (a partial rename corrupts code;
  the "never wrong, only absent" invariant holds for reads, not for rename).
- **Scope-table gaps filled** (§7.3): type params, receiver type params, a separate
  label namespace, `x := x` RHS-before-LHS ordering; bare match patterns scoped to
  Slice 2 (§7.4).
- **UTF-16 positions are a Slice 1 work item** (§7.1), not a free reuse — the nav
  helpers are byte/rune-based; only diagnostics is UTF-16-correct.
- **`sealed` is module-wide** (§9.3), matching the spec — so sealed
  go-to-implementation is best-effort in Slice 4 and complete only in Slice 3 (§10.6);
  only **enum** implementation is precise-local.
- Plus: disk-change invalidation (§7.6), multi-file `WorkspaceEdit` optional-version
  (§7.5), Go-jump build-tag filtering (§9.5), `typeOf` case list (§8.5), request
  cancellation (§10.7), and corrected citations (§2 blocker scoping;
  `docs/archive/REWRITE-ARCHITECTURE.md`; "no third-party analysis deps" not
  "zero-dependency").

**Audit verdict:** build with these changes — do not start Slice 1 against the
pre-revision §7. The architecture (native binder, shared package, order 1→2 then
3/4) was affirmed as correct.

- Sequencing: build **Slice 1 first** (foundation), then Slice 2 (headline
  cross-package go-to-def). Slices 3 and 4 follow in either order — Slice 4's **enum**
  implementation and the Go jump are independent of Slice 3's graph; Slice 3 completes
  cross-package references/rename and module-complete interface implementation.
