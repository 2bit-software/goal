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

1. **Positions are line-only.** The sole goal↔Go bridge is `//line` directives —
   line-accurate, **column best-effort** (`typecheck.goal:170`, worked around in
   `diagnostics.goal:302` by spanning column→EOL). Rename needs the exact
   identifier span.
2. **Lowering is lossy and invents identifiers.** `implements` is erased;
   `match`/`derive`/`?` are rewritten; gensym invents `err`/`out`. `Defs`/`Uses`
   keys are *generated* idents, so enums/variants/sealed interfaces — the symbols
   nav most cares about — often have **no 1:1 goal identifier**.
3. **No reverse index.** `//line` is Go→goal only; nav needs goal-cursor→symbol.
4. **Reads committed `.go` on disk**, not editor buffers — stale mid-edit.

One line: *go/types sees a program that is no longer the goal program, at
coordinates that don't round-trip to goal columns.*

The native binder inverts all four: exact byte columns, operates on goal
constructs directly, is bidirectional by construction, and reads open buffers.
`go/types` is kept **only** for what it is good at — type-identity diagnostics
(implements/assignability/method sets) — and for the non-goal navigation fallback
(§3.5).

---

## 3. Target architecture: a located workspace symbol model

One new shared component, four capabilities layered on it. The binder is
**engine-neutral** and lives beside the checker so the compiler and every tool
share it (consistent with `REWRITE-ARCHITECTURE.md` §3: "tools consume `ast` +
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
have caused comma-split bugs — `REWRITE-ARCHITECTURE.md:116`).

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
That breaks the zero-dependency, stdlib-only constraint and is far heavier than the
resolve-and-parse path above, which the codebase already implements minus positions.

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
occurrence idents to declaration idents; the positions are already on both ends.
(LSP line/char is 0-based UTF-16; conversion stays at the LSP boundary, reusing the
existing `rangeOf`/`offsetForPosition` and the UTF-16 handling already tested in
`internal/lsptest/utf16_test.go`.)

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

// Object is a resolved declaration: what an identifier occurrence binds to.
type Object struct {
	Name      string
	Kind      ObjKind
	Pkg       string      // import path of the owning package; "" = current pkg or builtin
	File      string      // declaring file (cleaned path); "" for builtins
	DeclName  *ast.Ident  // the declaring identifier (carries NamePos/End)
	Parent    *Object     // enclosing Object: a Variant's Enum, a Field's TypeName/Enum, a Method's receiver type; or nil
}
```

`DeclName` (not a copied `Range`) keeps the binder honest: the range is always the
live identifier's, and `Parent` gives go-to-implementation and member queries their
structure for free (Slice 4 reads `Enum → Variants`, `Sealed → implementors`).
`Pkg` is populated now (`""` for local) so **Slice 2 is a data-source swap, not a
model change** — cross-package resolution fills `Pkg`/`File` from the imported
package's index and nothing above it changes.

### 7.3 The `Scope` tree and what opens a scope

```go
type Scope struct {
	Parent  *Scope
	Objects map[string]*Object   // name ▸ Object declared directly in this scope
}
```

Scope nesting, each grounded in a real node:

| Scope | Opened by | Declares |
|---|---|---|
| Universe | synthetic | builtins / predeclared identifiers |
| Package | the package (all files' `File.Decls` merged) | funcs, methods, types, enums+variants, sealed, package var/const |
| File | each `ast.File` | `ImportSpec` names (file-scoped, per Go) |
| Function | `FuncDecl` / `FuncLit` | `Recv` names, `FuncType.TypeParams`, `Params`, `Results` |
| Block | `BlockStmt` | `DeclStmt` vars/consts/types, `AssignStmt`(DEFINE) LHS |
| Control-init | `IfStmt.Init`, `ForStmt.Init`, `SwitchStmt.Init`, `TypeSwitchStmt.Init` | init-statement `:=` bindings, scoped to the stmt + its body |
| Range | `RangeStmt` (Tok == DEFINE) | `Key`, `Value` bound in the body scope |
| Type-switch | `TypeSwitchStmt.Assign` | the `v := x.(type)` binding, re-typed per clause |
| Case | `CaseClause` / `CommClause` | clause-local declarations |
| Match-arm | `MatchArm` | `VariantPattern.Binding`, `TypePattern.Binding` — scoped to that arm's `Body` |

The match-arm row is the goal-specific one: a pattern's `Binding *Ident`
(`goal_expr.goal:69,117`) declares a `Var` visible only inside that arm's `Body`.

### 7.4 The binder algorithm (per package)

Two passes over the package's parsed files, so forward references resolve (a call to
a function declared later, an enum used before its `enum` line):

**Pass 1 — declare.** Walk every file's top-level `File.Decls`; for each, add an
`Object` to the **Package** scope: `FuncDecl.Name` (Func/Method), `TypeSpec.Name`
(TypeName), `EnumDecl.Name` + each `Variant.Name` (Enum + Variants, `Parent` = the
enum), `SealedInterfaceDecl.Name` (Sealed), `GenDecl(VAR/CONST)` `ValueSpec.Names`.
Add each file's `ImportSpec` names to that **File** scope. This is today's
`buildDeclIndex` (`definition.goal:68`) generalized from one file to the package and
from a `Range` map to `Object`s.

**Pass 2 — resolve.** Walk each file's decls and bodies with a scope stack
(push/pop per §7.3). Declare locals as encountered (params at function entry, `:=`
LHS at the statement, pattern bindings at the arm). For every identifier:

- **Bare `*Ident` in value/type position** → look up the scope chain → `Object`;
  record in `Uses[ident]`. Unresolved ⇒ leave absent (best-effort, matches today).
- **`SelectorExpr{X, Sel}`** →
  - `X` resolves to an `ImportName` ⇒ `pkg.Sym` — **deferred to Slice 2** (record as
    a pending foreign selector; resolves once the import index exists).
  - `X` resolves to an `Enum` (or `VariantLit.Enum`/`VariantPattern.Enum` is an
    enum) ⇒ resolve `Sel`/`Variant` against that enum's variant set.
  - `X` is a value whose type is a locally-declared struct ⇒ resolve `Sel` against
    that type's fields/methods. **Bounded:** this needs the *type of `X`*, i.e. a
    light "type-of-expression" step. Slice 1 covers the cases where the type is
    syntactically present (a `CompositeLit{Type: Point}` key resolves against
    `Point`'s fields; a receiver's own fields inside a method); arbitrary
    `someExpr.field` where the type must be inferred is **explicitly out of Slice 1**
    and folds into the type work alongside Slice 2. Left unresolved, not wrong.

Output per package:

```go
type Bindings struct {
	Pkg   string                    // import path ("" for the main/local package)
	Files []string                  // member file paths
	Decls map[string]*Object        // package-scope name ▸ Object
	Uses  map[*ast.Ident]*Object    // every resolved occurrence ▸ its Object
	Defs  map[*ast.Ident]*Object    // declaring idents ▸ their Object
	// occ index for reverse lookup, built from Uses+Defs:
	Occurrences map[*Object][]*ast.Ident
}
```

### 7.5 How each LSP request becomes a query

Given a cursor `(uri, line, char)` → byte offset (existing `offsetForPosition`) →
find the `*ast.Ident` whose `[Pos().Offset, End().Offset)` covers it (a positional
walk, or a precomputed sorted occurrence list):

- **definition** → `obj := Uses[ident]` (or `Defs[ident]` if the cursor is on the
  declaration) → `Location{URI: fileURI(obj.File), Range: rangeOf(obj.DeclName)}`.
  Within Slice 1 `obj.File` may be a **sibling file** in the same package — that is
  the cross-file win.
- **references** → resolve `ident → obj` → `Occurrences[obj]` → `[]Location`
  (respecting `IncludeDeclaration`).
- **rename** → same occurrence set, grouped by file into per-file
  `TextDocumentEdit`s → one multi-file `WorkspaceEdit` (validate `isIdent`, reuse
  `references.goal:283`). This replaces today's single-document rename.
- **hover** → `obj.Kind` + signature rebuilt from the decl node (precise, replaces
  the current name-matched hover).
- **documentSymbol** → re-expressed over `Defs` filtered to the file (optional; the
  existing implementation can stand).

### 7.6 Server integration

Add a **package-bindings cache** on `Server`:

```go
type pkgBindings struct {
	versions map[string]int      // file path ▸ doc version used to build
	bindings *sema.Bindings
}
// keyed by package directory:
bindingsCache map[string]*pkgBindings   // guarded by a mutex
```

- On a nav request for `uri`: `dir := filepath.Dir(path)`; assemble the package file
  set with the existing overlay (`mergePackageView`, `diagnostics.goal:200`) so open
  buffers win over disk; if the cache entry's `versions` match, reuse; else re-bind
  the package and store. Building one package is cheap (one directory), so Slice 1
  needs no finer invalidation — that arrives in Slice 3.
- Serialize builds under a mutex; queries read an immutable `*Bindings` snapshot.
  This mirrors the existing `analysisMu` discipline for diagnostics
  (`server.goal:56`).

### 7.7 Test strategy

- **Binder unit tests (in `internal/sema`)** — table-driven, fully in-memory: a
  package as `map[filename]src`, a cursor marker, the expected declaring range.
  Assert `Uses`/`Defs`/`Occurrences` directly. Covers locals, params, shadowing,
  forward refs, enum/variant, struct-literal keys, match-arm bindings, `_` non-binding.
- **LSP integration tests (`internal/lsptest`)** — drive `NewServerWithIO` with an
  injected multi-file `dirReader` (no disk, no `go` toolchain), `didOpen` the files,
  and assert `definition`/`references`/`rename` payloads — including a definition
  that lands in a **sibling file** and a rename that edits **two files**.
- Keep the existing single-file nav tests green through the switchover (the new
  binder must be a superset), then delete the ad-hoc `declIndex`/`refVisitor` once
  the binder subsumes them.

### 7.8 Slice 1 scope boundary (explicit)

**In:** one package, all files; locals, params, shadowing; funcs/types/enums/
variants/sealed/package vars; struct-literal type names and their keys; match-arm
pattern bindings; within-package cross-file definition/references/rename (multi-file
`WorkspaceEdit`); `Object.Pkg` populated so Slice 2 slots in.

**Out (named so they are not mistaken for bugs):** `pkg.Sym` cross-package
resolution (Slice 2); arbitrary `value.field`/`value.method` where the receiver type
must be inferred (the bounded type-of step, with Slice 2's type work);
go-to-implementation (Slice 4); the non-goal Go jump (Slice 4). All of these degrade
to "unresolved / no result," never to a wrong jump.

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
   (§8.4); `obj := imported.Decls[Sel.Name]`; require `obj.Exported` (§8.6) →
   `Object{Pkg: P, File: obj.File, DeclName: obj.DeclName}`. **This is the jump into
   the imported `.goal` source.**
3. Selector chains resolve left-to-right on the same machinery:
   `pkg.Enum.Variant` (imported enum → its variant, via `Object.Parent`),
   `pkg.Type` then a further `.Method`/`.Field` (via the type-of step, §8.5).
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

Cases it handles (each syntactically evident — no flow analysis):
- an `Ident` bound to a `Var`/`Param`/`Field` whose declaration has an explicit
  `Type` expression → resolve that type name to its `Object`;
- a `:=` whose RHS is a `CompositeLit` → the literal's `Type`;
- a `:=` whose RHS is a `CallExpr` to a function/method with a known result type →
  that result type (read from the callee `Object`'s signature);
- the receiver inside a method body → the receiver's `TypeName` `Object`.

Everything else (a value whose type needs real inference, an interface value's
dynamic type) → `false`, and the selector is left unresolved. This unblocks the
common `p.X` / `p.Method()` cases **both** within a package (the §7 deferral) and
across one (`imported.Value.Method`), while staying honest about what it can't see.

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

The bindings cache now holds the current package **and** imported packages, all
keyed by dir:
- An imported package that is **open** in the editor: its `Bindings` invalidate on
  `didChange` to any of its files, via the same version check as Slice 1 — and a
  change there should invalidate *importers'* cached resolutions too. For Slice 2
  (pull-based, no reverse graph) the cheap correct move is to **not cache resolved
  cross-package `Object`s** beyond the target package's own `Bindings`; each query
  re-looks-up through the (cached) imported `Bindings`, so a rebuild of the imported
  package is picked up on the next query with no importer-side invalidation. Precise
  reverse invalidation arrives with the Slice 3 graph.
- An imported package that is **on disk only**: read once, cache by dir; a coarse
  invalidation (e.g. on `didSave` anywhere under the module, or mtime check) is
  enough — it is not being edited in-session.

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

| Cursor on | Returns |
|---|---|
| a **sealed interface** name | every type declaring `implements ThatInterface` (its implementors) |
| an **enum** name | its variants (the enum's "implementations") |
| a **struct** with an `implements` clause | the interface(s) it implements (the inverse jump) |
| a **regular (non-sealed) interface** name | implementors found in-workspace — **best-effort** (see §9.3) |

The sealed and enum rows are the precise, high-value ones; goal's whole design is
built on those being closed and enumerable.

### 9.2 The located `implements` relation

The binder already visits `StructType.Implements` (`ImplementsClause`, used today at
`implements.goal:46-54`) and enums carry `Variant.Parent`. Extend `Bindings` with a
located relation built during Pass 2:

```go
// on Bindings:
Implementors map[*Object][]*Object   // interface/enum Object ▸ implementor/variant Objects
Implements   map[*Object][]*Object   // struct Object ▸ interfaces it declares implements
```

Both sides store located `Object`s (so the result is a real jump target), derived by
pairing the existing name-list data (`info.SealedImpls`, already cascaded up nested
sealed hierarchies by `cascadeSealedImpls`, `resolve.goal:119`) with the `TypeName`
`Object`s in the package. Enum→variant is just the inverse of `Variant.Parent` from
§7.2 — no new scan.

### 9.3 sealed vs. regular interface (a correctness win goal gives us)

A **sealed** interface's implementors are, by language rule, **closed to its
declaring package** (spec §soundness: a consumer cannot add a variant/implementor).
So go-to-implementation on a sealed interface is **precise and fully local** — it
needs only the declaring package's `Bindings`, no workspace scan, and it can never be
incomplete. This is a real advantage over Go, where `implementation` must scan the
world.

A **regular** interface (an ordinary Go-style `interface{...}`) can be implemented
anywhere. Slice 4 answers it **best-effort** from packages already loaded (the
current package + imported ones), and marks full-workspace completeness as dependent
on the Slice 3 reverse graph. Never wrong, possibly partial — and the doc says so.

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

Two honest caveats: (a) the jump needs the target source present — stdlib always is
(GOROOT), third-party needs `go mod download` to have populated the cache; absent
that, it degrades to "no result." (b) Go has no overloading, so name lookup is
unambiguous; `go/types` would only be needed for method-set-through-embedding
resolution, which is a later refinement, not part of the basic jump.

### 9.6 Capability registration

Advertise `implementationProvider: true` in `InitializeResult`
(`server.goal:124-136`) and route `textDocument/implementation` (and, if included,
`textDocument/typeDefinition`) in `handle` (`server.goal:155-164`), mirroring the
existing definition/references/rename wiring.

### 9.7 Freshness

- The `Implementors`/`Implements` relations rebuild with their package's `Bindings`
  (same version-keyed cache as Slices 1–2) — sealed completeness is automatic
  because it is package-local.
- The Go-jump parses the target Go package lazily and caches it by directory; GOROOT
  / cache contents are effectively immutable during a session, so no invalidation is
  needed beyond process lifetime.

### 9.8 Slice 4 scope boundary (explicit)

**In:** go-to-implementation for sealed interfaces (precise, local) and enums;
struct→interface inverse; regular-interface implementors best-effort from loaded
packages; the Go jump into stdlib/third-party/external-generated Go via
`go/parser`+positions; optional `typeDefinition`.

**Out:** full-workspace completeness for regular-interface implementation (Slice 3
reverse graph); method-set-through-embedding resolution into Go (the `go/types`
refinement); jumping into a target whose Go source is not on disk (degrades to no
result). None produces a wrong jump.

---

## 10. Slice 3 sign-off spec: workspace-wide references & rename

Slice 2 gives cross-package *reads* (go-to-def/hover) by resolving *outward* along a
file's imports. References and rename need the opposite direction — *who refers to
this symbol* — which requires knowing every **importer** of the declaring package.
That is the reverse import graph, and it is the whole of Slice 3.

### 11.1 The reverse import graph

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
  workspaces are out (§11.8).

### 11.2 Cross-package references

To list all references to an exported symbol `S` declared in package `P`:

1. **Local:** `P`'s own `Bindings.Occurrences[S]` (Slice 1).
2. **Importers:** for each `Q` in `graph.Reverse[P]`, build `Q`'s `Bindings` (Slice
   2 resolution makes `Q`'s `alias.S` selectors resolve to the *same* `Object` `S`),
   and collect the occurrences whose resolved `Object == S`.
3. Union → `[]Location`.

The load-bearing correctness property: matches are by **resolved identity**, not by
name. An `alias.S` in `Q` that resolves elsewhere, or a local `S` in `Q` that shadows
nothing of `P`'s, is never included. This is exactly what the name-matching prototype
(`references.goal`) cannot guarantee and why references were single-file until now.

Cost is bounded by `|Reverse[P]|` (typically a handful of packages), not the module
size — the graph is what keeps this from being a whole-workspace scan.

### 11.3 Cross-package rename

Same occurrence set as §11.2 → one `WorkspaceEdit` grouping per-file
`TextDocumentEdit`s across `P` and its importers. Three correctness rules specific to
cross-package rename:

- **Alias-aware edits.** In an importer, the reference is `alias.S`; rename replaces
  **only the `Sel`** (`S`→`NewName`), never the alias, and each importing file may
  use a different alias — the edit is computed from each occurrence's own `Sel`
  ident range, so this is automatic (we edit identifier ranges, not text patterns).
- **Resolution-scoped.** Only idents whose resolved `Object == S` are edited; a
  same-named symbol in another package is untouched. (Same property as §11.2.)
- **Visibility guard.** If the rename changes the exported/unexported status (case of
  the first rune), it changes cross-package visibility — refuse with a clear message,
  or require explicit confirmation, rather than silently break importers. Also reject
  a `NewName` that would collide in `P`'s package scope.

Atomicity: `WorkspaceEdit` is applied by the client as a unit; validate the full set
(all files parse, `NewName` is a legal ident via `isIdent`, no collision) **before**
returning it, so a rename is all-or-nothing.

### 11.4 Incremental invalidation

The graph and the per-package `Bindings` cache must stay fresh without rebuilding the
world per keystroke:

- **On `didChange`/`didSave` to a file in package `P`:** rebuild `P`'s `Bindings`
  (version-keyed, Slices 1–2). Re-extract the file's import specs; **if the import
  set changed**, update `graph.Forward[P]` and the affected `Reverse` edges.
  Importers of `P` need no rebuild until queried — their cached `Bindings` are
  structurally unchanged; only their *resolution* of `alias.S` may differ, and that
  is recomputed on the next reference/rename query against the freshly rebuilt `P`
  (Slice 2 deliberately does not cache resolved cross-package `Object`s, §8.8).
- **The graph is the invalidation index:** because references/rename pull from
  `Reverse[P]` at query time, there is no eager importer invalidation to get wrong —
  freshness is a property of querying through the graph, not of push-invalidation.

### 11.5 File creation / deletion and watched files

Add/remove of a `.goal` file, or a change to its `package`/`import` clauses, changes
the graph. Register `workspace/didChangeWatchedFiles` (a new client capability) to
receive create/delete/rename events and patch `Forward`/`Reverse`/`DirOf`
incrementally; on `didOpen` of a not-yet-known file, lazily fold it in. A full graph
rebuild is the fallback if events are missed (cheap: import-spec parse only).

### 11.6 What Slice 3 completes elsewhere

- **Regular-interface go-to-implementation (§9.3).** With the graph, "implementors
  anywhere in the module" becomes answerable: scan candidate packages for
  `implements ThatInterface`. Slice 4's sealed/enum answers were already precise;
  this closes the regular-interface gap to full-module completeness.
- **`workspace/symbol` (bonus).** The graph's `DirOf` plus each package's
  `Bindings.Decls` is a ready-made workspace symbol table — a near-free add if
  wanted.

### 11.7 Scale & performance

- References/rename: O(importers of `P`), not O(module). The common case (a symbol
  used by two or three packages) touches two or three packages.
- Graph build: one import-spec parse per file at startup; maintained by deltas
  thereafter. No full bind of the module is ever required.
- Large monorepo caveat: if a very widely-imported package (e.g. a base util) is
  renamed, the importer set is genuinely large; surface progress via the LSP
  progress API and `log()` the count rather than appearing to hang.

### 11.8 Slice 3 scope boundary (explicit)

**In:** module-wide references and rename by resolved identity; alias-aware,
visibility-guarded, atomic `WorkspaceEdit`; the reverse import graph and its
incremental maintenance; watched-file handling; completion of regular-interface
implementation; optional `workspace/symbol`.

**Out:** multi-module / `go.work` workspaces (single `go.mod` only); references into
**Go/stdlib** symbols (their sources are read-only externals — the Go jump answers
definition, not "who references `fmt.Println` in my code," which the graph *does*
answer for the goal side); renaming across a module boundary into third-party code
(never — external code is not ours to edit).

---

## 11. Status of this design

- §1–3: problem, decision (native binder, not `go/types`), and target architecture — **settled**.
- §4: all four slices at plan level — **settled**.
- §7, §8, §9, §11: **sign-off-grade** detail for Slices 1, 2, 4, and 3 respectively.
  (Section order is narrative — Slices 1→2→4 came first, Slice 3 last — not build
  order; build order is §10 below.)
- Sequencing recommendation: build **Slice 1 first** (foundation), then Slice 2
  (headline cross-package go-to-def). Slices 3 and 4 follow in either order — Slice
  4's sealed/enum implementation and the Go jump are independent of Slice 3's graph,
  and Slice 3 completes cross-package references/rename plus regular-interface
  implementation completeness.
