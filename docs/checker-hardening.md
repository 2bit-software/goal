# Design: hardening the goal checker — seven gaps found in morse-code

Status: **implemented** — see §13 for what landed, where it departs from this proposal, and
the audit corrections folded into the text below. Date: 2026-12-20. Audited at `main` @
`2e31a69`.

This document audits seven checker and transpiler gaps that surfaced while making
morse-code (an orchestrator written in goal) `goal check`-clean, and proposes how to
close each one. The gaps come from morse-code's
`docs/reviews/6f4803d-goal-strictness.md`, section "Making the Goal toolchain catch
more". For every gap it gives:

- a repro confirmed against a toolchain built from this checkout;
- the root cause, with `.goal` line references;
- a fix, with its diagnostic code and severity;
- the tests to add, in this repo's style;
- the compatibility and performance risk;
- a rough effort.

It ends with a recommended order of work and the decisions that need sign-off. No
compiler code was changed for this audit.

Effort scale, for one engineer or one PRD-loop story, including tests and goldens:
**XS** ≤ ½ day · **S** ≈ 1 day · **M** 2–4 days · **L** 1–2 weeks · **XL** > 2 weeks.

---

## 0. Executive summary

All seven gaps reproduce at `2e31a69`. Three are wider than reported:

- **Gap 2 is not specific to interfaces.** A field is missed whenever its type is a
  named type declared in another file of the package and is unsafe because of its
  underlying type: interface, map, func, or pointer alias. Only enums are caught,
  because they are the one kind `ZeroSafety` reads from the package-merged facts.
- **Gap 5b is the visible edge of a blind spot.** The typed depth stage can import a
  sibling goal package only when that package's generated `.go` is committed beside it,
  and it resolves imports against the process's working directory. morse-code commits
  no generated Go. There, every package that imports a sibling fails *all* of those
  imports at the depth stage, and nothing reports it. `ok` therefore says nothing about
  cross-package typing.
- **Gap 7 crashes on YAML.** Decoding an enum field with `gopkg.in/yaml.v3` panics
  instead of returning an error. In JSON, payload variants also lose their
  discriminator.

Found along the way, in the same root-cause families:

- `ZeroSafety` strips package qualifiers. A field of another package's enum or
  interface type is treated as safe. A field of another package's *struct* is falsely
  flagged when a local interface has the same bare name (A.9).
- `...defaults` over a sibling-file interface lowers to `Reader{}`, so the user sees a
  raw Go type error instead of `[unsafe-default]` (A.3). Over another package's type it
  is an internal error with exit 3 (A.12).
- A `_` rest-arm on an `Option` or `Result` match is also an internal error with exit 3
  (A.13), although `_` is valid on enums.
- `README.md:185-186` and `docs/ai/diagnostics.md:2-3` say checker errors gate
  `goal build`/`run`. Only `goalc` does.
- `goal check ./internal` is not clean at this commit: 3 `[unsafe-zero]`, 1
  `[discarded-trailing-error]`, 2 warnings. That decides how a build gate can roll out.

| # | Gap | Repro | Root cause | Fix | Code, severity | Effort |
|---|---|---|---|---|---|---|
| 1 | Other packages' struct literals not checked | confirmed | sema checks only bare-identifier literal types and has no field facts for `.goal`-only siblings; the typed stage checks only its own package | check `pkg.T{…}` against goal-authored facts; the typed stage covers elided and generic foreign literals | `[unsafe-zero]` error (existing) | M |
| 2 | Field types declared in another file are missed | confirmed, wider | a per-file declaration table feeds `ZeroSafety` | one package-wide, qualified type table on `sema.Info` | `[unsafe-zero]`, `[unsafe-default]` (existing) | S |
| 3 | A non-exhaustive `match` passes `goal build` | confirmed, also for sealed interfaces | build, run and test never run sema; the backend lowers the missing arm to `panic` | build runs sema on the facts the backend already has; `Option`/`Result` arms checked in sema | `[non-exhaustive-match]` error (existing) | S–M, then S |
| 4 | `goal check` exits 0 on warnings | confirmed | exit status counts only errors | `--strict` | none new | XS–S |
| 5a | A positional literal is reported as omitting fields | confirmed | `litKeys` ignores unkeyed elements | treat a positional struct literal as complete | — | XS |
| 5b | False `[go-type-error]` for elided values in another package's named map | confirmed | the depth importer cannot load `.goal`-only siblings; resolution is cwd-relative; the cascade error escapes the filter | a goal-aware, cwd-independent depth importer | removes the false error | M |
| 6 | Explicit `nil` and `var` bypass the rule | confirmed, plus `new`, named results, nested structs, `nil` enums | the rule is syntactic and literal-only, by recorded decision | sum-type rules first (they block no legitimate code), a narrow nil-map-write rule, and `Option` for pointers only with sign-off | `[unsafe-zero]` (extended), `[nil-sum-type]`, `[nil-map-write]` errors | S–M per rule |
| 7 | Enums do not survive JSON or YAML | confirmed; YAML panics | an enum lowers to a Go interface, which cannot be decoded into or carry methods | now an `[enum-encoding]` error; later, as its own decision, a boxed enum lowering with generated codecs | `[enum-encoding]` error (new) | S–M now; L–XL lowering |

Four shared fixes carry most of the work (§10):

- **A. One qualified type table on `sema.Info`.** Gaps 1 and 2, A.9, and the
  `...defaults` lowering bug.
- **B. A goal-aware, cwd-independent importer for the depth stage.** Gap 5b, the typed
  half of gap 1, and every typed check that crosses a package.
- **C. `goal build`/`run`/`test` run sema** over the facts the backend already
  computes. Gap 3, and later every sema rule, including those for gaps 6 and 7.
- **D. A per-run import-resolution cache.** Sema's 2.9 s on morse-code is almost all
  foreign enrichment (`go list` plus parsing; without it sema takes 12.6 ms). A naive
  second sema pass in `goal build` would pay it again.

**Top three recommendations:**

1. Fix C, with the `Option`/`Result` arm checks moved into sema (gap 3).
2. Fix A (gaps 1 and 2).
3. Fix B (gap 5b and the cross-package blind spot).

`--strict` (gap 4) is the cheapest win and can land first. The full order is in §11.

---

## 1. Method

- **Toolchain.** Built from this checkout with `go build -o <tmp>/goal ./cmd/goal`. It
  prints `goal dev (commit none, built unknown)`, like the installed binary, so the
  header pins the commit instead.
- **Probes.** Each gap was reproduced in a throwaway module outside the repo; the
  sources are in Appendix A. Run every probe from its module root. §7.2 shows that the
  working directory changes the result.
- **Timing.** A test file supplied through `go test -overlay` timed each stage per
  package, writing nothing to the repo. Single runs, so read them as ±20 %. Appendix B.
- **Patched binaries.** Two candidate fixes for the working-directory problem were tried
  by building `goal` with `go build -overlay` into a temp directory (§7.2). Nothing in the
  repo changed.
- **Line references** point to `.goal` sources at `2e31a69`, never to the generated
  `.go`. References into `$GOROOT` are to Go 1.26.5.

## 2. Where the guarantees run today

| Stage | Entry point | What it reads | Run by |
|---|---|---|---|
| syntax | `packageSyntaxDiags` (`cmd/goal/main.go:1433`) | parse errors | `goal check`, `goal build` |
| sema | `sema.AnalyzePackageInDir` (`internal/sema/package.goal:35`) → `sema.Check` (`internal/sema/check.goal:73`) | the goal AST, plus name-keyed facts merged across the package (`ResolvePackage`, `internal/sema/resolve.goal:27`) and enriched from imports (`EnrichForeign`, `internal/sema/foreign.goal:60`) | `goal check`, the LSP, `goalc` (single-file `sema.Analyze`, `cmd/goalc/main.go:75`); **not** `goal build/run/test` |
| backend | `backend.TranspilePackage` (`internal/backend/package.goal:37`) | the same facts; it runs `ResolvePackage` and `EnrichForeign` itself (`package.goal:47-48`) | every command |
| depth | `typecheck.GoTypesChecker.Check` (`internal/typecheck/checker.goal:38`) | the lowered Go, in `go/types`, through a source importer (`internal/typecheck/typecheck.goal:78-81`) | `goal check`, the LSP |

`checkPackage` (`cmd/goal/main.go:1251`) merges the sema and depth findings. A depth
finding suppresses a sema finding with the same file basename, line and feature
(`main.go:1285-1304`). `goal check` exits 1 only when an Error is reported
(`main.go:1206-1211`).

---

## 3. Gap 1 — literals of another package's struct type are not checked

### 3.1 Current behaviour

Probe module `probe` (A.1), run from its root:

```
$ goal check ./...
holder/holder.goal:11:30: error: [unsafe-zero] struct literal `holder{…}` omits field `local` of type `Local`: a nil interface has no safe zero — set it explicitly
holder/holder.goal:14:12: error: [unsafe-zero] struct literal `holder{…}` omits field `m` of type `map[string]int`: a nil map panics on write — set it explicitly (e.g. `map[string]int{}`)
holder/holder.goal:14:12: error: [unsafe-zero] struct literal `holder{…}` omits field `local` of type `Local`: a nil interface has no safe zero — set it explicitly
other/other.goal:8:27: error: [unsafe-zero] struct literal `Def{…}` omits field `Resources` of type `map[string]string`: a nil map panics on write — set it explicitly (e.g. `map[string]string{}`)
verdict/verdict.goal:8:0: error: [go-type-error] missing type in composite literal
verdict/verdict.goal:12:0: error: [go-type-error] missing type in composite literal
goal: 6 checker error(s)
```

`other.Local` (`other.goal:8`) is flagged. The identical literal in another package,
`return other.Def{Name: "x"}` (`verdict.goal:5`), is not. The `holder` lines belong to
gaps 2 and 5a, the `verdict` lines to gap 5b.

Three more cross-package forms go unchecked or fail:

- **Elided values.** `other.Catalog{"a": {Name: "x"}}` also omits `Resources`. It stays
  silent once the gap 5b false error is gone. With `other.go` emitted and the check run
  from the root, only the `holder` and `other` findings remain.
- **`...defaults`.** `other.Def{Name: "x", ...defaults}` fails `goal build` with exit 3
  and no position (A.12): ``goal: use.goal: backend: `...defaults` is not inside a
  named struct literal``. `goal check` reports it as `[depth-transpile]` at `1:1`.
- **Foreign field types in local literals** are misclassified (A.9; §3.2, point 3).

### 3.2 Root cause

Four layers, each enough on its own to cause the miss:

1. **Sema checks only bare-identifier types.** `checkStructLit` returns before any
   lookup unless the literal's type is an `*ast.Ident` (`internal/sema/fields.goal:63-67`;
   `identName` at `:275-280`). `checkUnsafeDefaults` has the same guard (`:185-189`).
   The doc comment calls `pkg.T{…}` "not this check's to assert" (`:59-62`).
2. **Sema has no field facts for goal siblings.**
   - `EnrichForeign` stores foreign struct fields under `alias.Type` (`foreign.goal:52`,
     `:108-110`). It reads them only from a generated `.go` beside the source
     (`foreignDecls`, `foreign.goal:187-226`).
   - The `.goal`-source path projects only enums and sealed sets. Its doc says struct
     facts "are out of scope (the .go path covers them once a package is generated)"
     (`foreign.goal:324-333`).
   - morse-code commits no generated Go: its 33 `.go` files are all `_test.go`. So these
     facts never exist there.
3. **`ZeroSafety` resolves by bare name.**
   - `zeroBaseType` strips the qualifier (`internal/sema/zerosafety.goal:105-111`).
   - The stripped name is then looked up in `info.Enums`/`info.Sealed` and in the local
     `decls` (`:52-67`). Foreign enums are keyed `alias.Enum`, so they are never found,
     and an unknown name defaults to safe (`:68-69`).
   - In A.9, a local struct that omits `k other.Kind` and `r other.Reader` is not
     flagged. Omitting `c other.Cfg`, a struct, *is* flagged as "a nil interface",
     because the local package declares an interface named `Cfg`.
4. **The typed stage stops at the package boundary, by design.**
   - `litClassOf` considers only elided and generic literals; "qualified is out of
     package" (`internal/typecheck/nozero.goal:62-75`).
   - `isGoalDeclared` requires `obj.Pkg() == p.Types` (`:231-237`).
   - For a `.goal`-only sibling the type does not even resolve (gap 5b).

The backend's `defaultEntries` likewise accepts only an `*ast.Ident` type and otherwise
calls `e.fail` (`internal/backend/emit.goal:1967-1971`). `cmdBuild` classifies every
transpile failure as internal, exit 3 (`cmd/goal/main.go:1115-1117`).

### 3.3 Proposed change

**Scope rule.**

- Apply feature 08 to a literal of another package's type only when that package is
  goal-authored, meaning its directory holds `.goal` files.
- Plain-Go structs stay out of scope, as `nozero.goal:28-30` already intends: "an
  imported Go struct carries no such promise". Without this rule,
  `http.Server{Addr: ":80"}` would be flagged for omitting `Handler`.
- Check **exported fields only**. A literal outside the declaring package cannot set an
  unexported field, so guarding that field is the declaring package's job. Flagging it
  would add guarded-hazard noise that the literal's author cannot fix (§12, question 2).

**Sema half** (depends on shared fix A, §10.1):

- **Facts.** `goalForeignDecls` (`foreign.goal:335`) also projects exported struct field
  sets and named-type kinds from `.goal` source, qualified with `qualifyForeignType`
  (`:420`). `.goal` facts win over a possibly stale generated `.go`, as enums do since
  US-020 (`:245-261`). That block's comment records why structs stayed `.go`-derived:
  `qualifyForeignType` and `goTypeString` can spell the same type differently
  (`:252-253`). Use one renderer for both sources, or fall back to `.go` facts when both
  exist, so a key never forks.
- **Goal-authored marker.** `EnrichForeign` records which aliases are goal-authored
  (`Info.GoalPackages[alias]`). `foreignDecls` already separates `.go` from `.goal` files
  (`:160-175`).
- **Checks.** `checkStructLit` and `checkUnsafeDefaults` accept an `*ast.SelectorExpr`
  whose `X` is a goal-authored import alias. They key the facts by `alias.T` and name
  the type in full: ``struct literal `other.Def{…}` omits field `Resources` …``.
- **Backend.** `defaultEntries` (`emit.goal:1967`) resolves `alias.T` from the same
  facts. `other.Def{…, ...defaults}` then lowers, or fails with a located
  `[unsafe-default]`, instead of exiting 3.

**Typed half** (depends on shared fix B, §10.2). This covers elided and generic
literals, such as `[]other.Def{{Name: "x"}}`:

- `isGoalDeclared` accepts any type whose declaring object lives in a `.goal` file. The
  goal-aware importer type-checks siblings from their transpiled Go, so the `//line`
  test it already uses still holds. Only the `obj.Pkg() == p.Types` clause goes.
- `missingStructFields` (`nozero.goal:263`) skips the unexported fields of a type from
  another package.
- `goalFieldType` (`:195`) reads the field's goal type from the sibling's own
  `sema.Info`, which the importer keeps per import path. A foreign `Option[T]` field
  therefore still counts as a safe `None`.
- `litClassOf` stays as it is. Sema owns `T{…}` and `pkg.T{…}`; the typed stage owns
  the elided and generic forms.

**Diagnostics.** `[unsafe-zero]` and `[unsafe-default]`, Error. The catalog entries do
not change.

### 3.4 Tests

- **Sema, cross-package.** A new Go test in `internal/corpus`, in the style of
  `staledep_test.go`. It drives `sema.AnalyzePackageInDirWith` through a fake
  `DirResolver`, over a `.goal`-only fixture under `internal/corpus/testdata/`. Cases:
  - `dep.Def{Name: "x"}` reports `[unsafe-zero]` naming `dep.Def` and `Resources`;
  - the same literal with every exported unsafe field set is clean;
  - an unexported unsafe field in `dep.Def` stays clean;
  - `dep.Def{Name: "x", ...defaults}` reports `[unsafe-default]`;
  - a plain-Go dependency (only `.go` files, a struct with an interface field) stays
    clean;
  - A.9 as a regression: `k dep.Kind` and `r dep.Reader` are flagged; `c dep.Cfg`
    beside a local interface `Cfg` is clean.
- **CLI.** A `goalModule` test in `cmd/goal` with two packages and **no emitted Go**.
  `goal check .` reports `[unsafe-zero]` in the consumer, and `goal build` of
  `other.Def{…, ...defaults}` exits 0. Once B lands, add `[]other.Def{{Name: "x"}}`,
  which should report the elided form.
- Single-file `testdata/check` fixtures cannot express any of this: the corpus walker
  indexes each file alone (`internal/corpus/staledep_test.go:9-13`).

### 3.5 Compatibility and performance

- **New errors** appear wherever a package builds another package's goal struct without
  setting its exported unsafe fields. In morse-code that is `cmd/morsed`, which builds
  `skills.Definition`, `plans.Compiler`, `plans.Executor` and `tools.MCP`. Run the
  patched checker over morse-code before release.
- **No flag.** This applies the documented rule uniformly. If the count is large, ship
  it as a Warning for one release.
- **Performance** is close to zero. The `.goal` siblings are already parsed for their
  enums (`foreign.goal:256`); projecting structs from the same parse adds one walk over
  their declarations.

### 3.6 Effort

M: about 2 days for the sema half and `...defaults`, plus about 1 day for the typed half
once B exists.

---

## 4. Gap 2 — field types declared in another file of the package

### 4.1 Current behaviour

The brief's repro (A.1, `holder`) flags `local` and misses `remote`. A.2 widens it: five
unsafe named types in `types.goal`, with the literal in `holder.goal`. One is reported:

```
h/holder.goal:13:12: error: [unsafe-zero] struct literal `holder{…}` omits field `mode` of type `Mode`: a sum type has no valid zero variant — set it explicitly
```

Moving the same declarations into `holder.goal` reports all five:

- `remote Reader` (interface);
- `mode Mode` (enum);
- `idx Index` (`map[string]int`);
- `hook Hook` (`func()`);
- `p Ptr` (`= *int`).

The backend shares the blind spot (A.3). With `Reader` and `Index` in a sibling file,
`holder{n: 1, ...defaults}` gets no `[unsafe-default]`. It lowers to
`holder{n: 1, remote: Reader{}, idx: Index{}}`, so:

- the user sees a raw Go error, `[go-type-error] invalid composite literal type Reader`
  from `goal check` and `[go-build]` from `goal build`;
- the named map is silently made non-nil.

### 4.2 Root cause

- **Per-file table.** `CheckFields` and `CheckUnsafeDefaults` build their declaration
  table one file at a time: `decls := buildDeclKinds(file)`
  (`internal/sema/fields.goal:38`, `:168`; built at `:241-270`). `ZeroSafety` resolves
  named types only through that table and treats anything unknown as safe
  (`zerosafety.goal:56-69`).
- **Why enums are caught.** `ZeroSafety` consults `info.Enums` (`:53`), which `Merge`
  unions across files (`resolve.goal:44-59`). `Merge` also unions `Interfaces`, but
  `fields.goal` never reads it. No merged table holds named map, func or pointer types
  at all.
- **Backend mirror.** The backend builds the same per-file table:
  `e.typeDecls = e.buildTypeDecls(f)` (`internal/backend/emit.goal:214`; built at
  `:1891-1919`). The shape matches, but the alias text is rendered differently: sema
  uses `typeString` (`fields.goal:264`), the backend `e.exprText` (`emit.goal:1914`). A
  single table must pick one renderer. It feeds `ZeroSafety` and `zeroLit` (`internal/backend/lower.goal:419`)
  inside `defaultEntries`.

### 4.3 Proposed change

Shared fix A (§10.1): a package-wide `Info.TypeDecls`, filled in `Resolve` and unioned in
`Merge`, with foreign entries keyed `alias.T`. Replace both per-file builders with it. The
result is one table with three consumers: `CheckFields`, `CheckUnsafeDefaults`, and the
backend's `...defaults`.

**Diagnostics.** No change: `[unsafe-zero]` and `[unsafe-default]`, Error.

### 4.4 Tests

- **Sema.** A Go test in `internal/corpus` that runs `sema.AnalyzePackageInDirWith` over
  two in-memory sources, `types.goal` and `holder.goal`. One case per kind (interface,
  enum, named map, named func, pointer alias), each positive (omitted, so reported) and
  negative (all set, so clean).
- **CLI.** A `goalModule` test: the two-file `...defaults` case reports
  ``[unsafe-default] … field `remote` of type `Reader` `` instead of `[go-type-error]`.
- **Regression.** The existing single-file fixtures (`testdata/check/08-no-zero-value/*`)
  stay green, unchanged.

### 4.5 Compatibility and performance

- **New errors** in multi-file packages that omit an interface, map or func field
  declared in a sibling file. morse-code's `skills.Executor` constructor was this case
  (it now names its four collaborators explicitly). Re-run `goal check ./internal` too:
  the compiler's packages span many files.
- **Behaviour change.** `...defaults` over a sibling-file named map now errors instead of
  silently allocating `Index{}`, which matches what the same code does in a single file.
- **Performance.** A map union per package; negligible.

### 4.6 Effort

S, about 1 day including the backend switch.

---

## 5. Gap 3 — a non-exhaustive `match` passes `goal build`

### 5.1 Current behaviour

A.4:

```
$ goal check ./...
matchp/matchp.goal:10:12: error: [non-exhaustive-match] non-exhaustive `match` on enum `Kind`: missing variant `Kind.C` — handle it, or add a `_` rest-arm to dismiss the rest
matchp/matchp.goal:18:5: error: [non-exhaustive-match] non-exhaustive `match` on enum `Kind`: missing variant `Kind.C` — handle it, or add a `_` rest-arm to dismiss the rest
goal: 2 checker error(s)
$ goal build ./...          # exit 0
$ goal run ./cmd/m3
panic: unreachable: non-exhaustive Kind (compiler invariant violated)

goroutine 1 [running]:
probe3/matchp.Name(...)
	matchp.goal:16
```

- **Wrong line.** The panic is misattributed: the match is at line 10, and line 16 is
  `func Stmt(…)`. The `default:` arm carries no `//line` directive, so Go keeps counting
  from the last one.
- **Sealed interfaces behave the same** (A.11). `goal check` reports
  ``missing implementor `*Square` ``, and `goal build` exits 0.
- **`Option` and `Result`** matches missing an arm do fail `goal build`, but as internal
  errors with exit 3 and no position:
  ```
  goal: optp.goal: backend: Option match must have both Option.Some and Option.None arms
  goal: resp.goal: backend: Result match must have both Result.Ok and Result.Err arms
  ```
  `goal check` reports each as `[depth-transpile]` at `1:1`. So `Option` is not yet the
  model to copy.
- **A `_` rest-arm** on an `Option` or `Result` match fails the same way, with exit 3
  (A.13), although `_` is the documented way to close an enum match.
- **Zero enums.** An *exhaustive* match still reaches the panicking arm when the enum is a
  zero value (A.10: `var j Job; label(j.K)`), and the message wrongly says
  "non-exhaustive".

### 5.2 Root cause

- **Build never runs sema.** `cmdBuild` runs the syntax pass, then `transpileAll`, then
  `go build` (`cmd/goal/main.go:1089-1124`). `cmdTest` (`:1133-1142`) and `cmdRun`
  (`:1144`) skip even the syntax pass and go straight to `transpileAll`.
- **Only sema knows.** `[non-exhaustive-match]` comes only from `sema.CheckExhaustive`
  (`internal/sema/check.goal:186-196` for enums, `:275` for sealed interfaces). That
  runs in `goal check`, the LSP, and `goalc`, which rejects on `HasErrors`
  (`cmd/goalc/main.go:74-100`).
- **The docs promise otherwise.** `README.md:185-186` says the checker is "gating
  `goal build`/`run` and `goalc` unless `-nocheck` is given". `docs/ai/diagnostics.md:2-3`
  says an Error "rejects the program before lowering". The spec relies on it: "By
  transpile time the Go+ checker has **proven** exhaustiveness …"
  (`docs/goal-design-spec.md:789`), and errors belong to goal's front end, never to the
  generated code (`:81-92`).
- **The backend papers over it.** It lowers a missing variant to
  `default: panic("unreachable: …")` (`internal/backend/emit.goal:3476-3481`; sealed at
  `:3629-3634`).
- **`Option`/`Result` are skipped in sema.** Sema skips them on purpose
  (`check.goal:156-161`); only the backend checks their arms, through `e.fail`
  (`emit.goal:3679`, `:3707`, `:3742`). `cmdBuild` and `cmdTest` map every transpile
  failure to `internalErr`, exit 3 (`main.go:1115-1117`, `:1136-1138`). `cmdRun` returns
  the same failure untagged, exit 1 (`:1145-1148`).
- **`_` is not lowered for `Option`/`Result`.** `armByVariant`
  (`emit.goal:3777-3784`) matches only named variant patterns. A `_` arm therefore leaves
  `None` (or `Err`) unfound and reaches the same `e.fail`.

### 5.3 Proposed change

1. **Gate build, run and test on sema (shared fix C, §10.3).**
   - After `enrichForeign` (`backend/package.goal:48`), run `sema.Check` over each file
     with the Info the backend already built, and return the diagnostics alongside the
     output.
   - `cmdBuild`, `cmdRun` and `cmdTest` render Error-severity findings in the shared
     `file:line:col: error: [code] …` format. They return a plain error (exit 1) before
     writing the overlay.
   - `goal check` and the LSP keep the non-gating path, so the depth stage still loads
     programs that have sema errors.
   - Do **not** call `sema.AnalyzePackageInDir` a second time. That repeats the foreign
     enrichment, about 2.9 s on morse-code (§5.5).
2. **Roll the gate out in two steps.**
   - **Step 1.** Block only on `[non-exhaustive-match]`: enum, sealed, and point 3 below.
     The compiler has none of these today, so `task generate`, `verify-generated` and
     `bootstrap` are unaffected (all three run `goal build --emit ./internal`).
   - **Step 2.** Block on every sema Error, as the docs promise, with `--nocheck` as the
     escape hatch (`goalc` and the docs spell it `-nocheck`; Go-style flag parsing
     accepts both). First fix the
     compiler's own four findings: `[unsafe-zero]` at `internal/backend/emit.goal:190`
     and `:1852` (twice), and `[discarded-trailing-error]` at
     `internal/sema/foreign.goal:256`.
3. **Check `Option` and `Result` arms in sema, and lower `_` in the backend.**
   - Replace the skip at `check.goal:159` with closed sets: `Option` {Some, None} and
     `Result` {Ok, Err}. A missing arm becomes a located `[non-exhaustive-match]`; a `_`
     arm covers the rest, as it does for enums.
   - Make `armByVariant` (`emit.goal:3777-3784`) fall back to the `_` arm for the variant
     the match does not name, so that `Option.Some(v) => …; _ => …` lowers instead of
     failing with exit 3. Rejecting `_` on these types with a located error would also
     work, but it would make `Option` and `Result` the only sum types where `_` is
     invalid.
   - Only with both changes is the backend's `e.fail` unreachable from user code; it can
     then stay as an internal assertion.
4. **Keep the `default:` arm, but make it truthful.** It stays reachable through a zero
   enum (A.10) and through Go callers.
   - Emit a `//line` directive for the match's own line before the panic.
   - Change the message to something like
     `goal: nil Kind reached match at matchp.goal:10 (enum value never set)`.
   - Do the same for the sealed and `Result` match defaults (`emit.goal:3633`,
     `:3733`), and for the default of the closed-E `?` lowering (`unwrapClosed`,
     `:2988`), anchored at the `?` site, since that one is not a `match`.

**Diagnostics.** `[non-exhaustive-match]`, Error. Update its catalog meaning
(`internal/guide/catalog.goal:30`) to cover sealed interfaces, `Option` and `Result`.
`--nocheck` is a flag, not a code.

### 5.4 Tests

- **CLI** (`cmd/goal/main_test.go`, `goalModule`):
  - `goal build` on a non-exhaustive enum match exits 1, reports
    `[non-exhaustive-match]` at the match's `file:line:col`, and writes nothing;
  - the same for a sealed match, and for `goal run` and `goal test`;
  - an `Option` match missing `None` exits 1, located, no longer 3;
  - `Option` and `Result` matches closed with `_` build and run (exit 0);
  - a `build-non-exhaustive` row in `TestExitCodeClassification` (`:1151`) expects 1;
  - at Step 2, `goal build --nocheck` still builds a program with an `[unsafe-zero]`.
- **Corpus.** New `testdata/check/02-match/option_missing_none.goal` and
  `result_missing_err.goal`, each marked `// want "missing variant"`, plus a clean
  `option_rest_arm.goal`. `result_match_ignored.goal` stays a clean negative. Regenerate
  the manifest with `task corpus-gen`.
- **Goldens.** The new default-arm message changes the match goldens under
  `features/02-match/examples` and `testdata`; regenerate them with
  `task update-goldens`.

### 5.5 Compatibility and performance

- **Step 1** breaks only programs that `goal check` already rejects. Each of those
  panics at run time as soon as the missing variant arrives, so nothing legitimate
  depends on it.
- **Step 2** breaks the self-host build until the four findings above are fixed. It also
  breaks any user code that tolerates sema errors today. `--nocheck` covers emergencies.
- **Performance** (Appendix B). On morse-code, sema costs 2.89 s with foreign enrichment
  and 12.6 ms without; on the compiler's 24,576 lines, 32 ms without. Reusing the
  backend's enriched Info therefore adds tens of milliseconds to a build, where a second,
  independent sema pass would add about 3 s. If reuse proves awkward, shared fix D makes
  the second pass cheap instead.

### 5.6 Effort

- Step 1 with points 3 and 4, including the `_` lowering: S–M, 1–2 days.
- Step 2: S for the gate and `--nocheck`, plus S to fix the four findings.

---

## 6. Gap 4 — `goal check` exits 0 when it reports only warnings

### 6.1 Current behaviour

A.5, an exported `Option[int]` field never read in its own package:

```
$ goal check ./...
warnp/warnp.goal:4:0: warning: [unresolved-dropped-field] exported field `Box.Val` holds a Option but is never read in this package; cannot prove it is consulted elsewhere
ok
$ echo $?
0
```

`goal check --json` prints the warning in its JSON array and also exits 0.

Two "nothing was checked" cases print nothing a gate could catch:

- On a single-file target, "depth stage unavailable" is only a stderr note
  (`main.go:1271`), not a diagnostic.
- A failed import at the depth stage is dropped without a trace
  (`internal/typecheck/gotypes.goal:41-43`). §7.2 shows this is the normal case in
  morse-code.

### 6.2 Root cause

- **Exit status.** `cmdCheck` counts only `sema.Severity_Error`
  (`cmd/goal/main.go:1206-1211`), then prints `ok` and returns nil (`:1238-1239`). JSON
  mode does the same (`:1225-1229`).
- **No flag.** `parseFlags` has no strictness flag (`:492-519`). Build-time warnings
  "never affect exit status" (`:1077-1087`).
- **Name clash.** `cmdCheck` already has a variable named `strict` (`:1185`), meaning "a
  directory target, so a transpile failure is a hard error". Rename it (for example
  `wholePackage`) before adding a flag of the same name.

### 6.3 Proposed change

- **`goal check --strict`** exits 1 when any Error **or Warning** is reported, in both
  text and `--json` modes. The summary reads
  `goal: 0 checker error(s), 1 warning(s) (--strict)`, and `ok` prints only when nothing
  was reported.
- **Under `--strict`, the two silent cases become findings:**
  - the single-file depth note becomes a `[depth-unavailable]` Error, emitted in
    `cmd/goal` like `[depth-transpile]` today;
  - a **module-local goal** import that the depth stage could not load becomes a
    `[depth-import]` Warning, emitted in `internal/typecheck`, so it needs a catalog
    entry. Third-party failures, such as cgo packages, stay filtered. After fix B this
    is rare.
- **`goal build --strict`** follows once gap 3 Step 1 lands, so one gate covers
  everything.
- **Rejected alternative: fail on warnings by default.** That breaks every consumer that
  treats non-zero as failure, and some warnings have no in-package fix.
  `[unresolved-dropped-field]` on an exported field fires twice in the compiler itself.
  `Diagnostic.Fix` (`internal/sema/check.goal:55`) is read in another package, by goal
  code (`internal/lsp/codeaction.goal:86`) and by hand-written Go (`cmd/goal/main.go:1302`).
  `rpcResponse.Error` (`internal/lsp/jsonrpc.goal:31`) is read by nobody in goal: it is
  serialized by `encoding/json` (`internal/lsp/server.goal:291-298`). goal has no comment-directive mechanism today (no `//goal:`
  directives exist), so an "acknowledge this warning" escape would be new language
  surface (§12, question 5).

**Diagnostics.**

- `[depth-unavailable]`: emitted by the CLI, so outside the catalog parity scan
  (`internal/guidetest/catalog_parity_test.go:29-38`).
- `[depth-import]`: Warning, added to `internal/guide/catalog.goal`;
  `TestDiagnosticCatalogMatchesSource` enforces the entry.

### 6.4 Tests

All in `cmd/goal/main_test.go`:

- A.5 with `--strict` exits 1; without it, prints `ok` and exits 0;
- `--strict --json` prints the JSON array and exits 1;
- a clean module with `--strict` prints `ok`;
- `TestParseFlags` (`:922`) accepts `--strict`, and `build --strict` is rejected until
  gap 3 lands;
- if `[depth-import]` lands: a `goalModule` whose sibling cannot load, run under
  `t.Chdir` so the result does not depend on the repo's working directory.

If the catalog text changes what `goal ai` prints, regenerate `AI-KNOWLEDGE-BOOTSTRAP.md`
and `cmd/goal/testdata/ai-features.golden` (`cmd/goal/ai_test.go:107-137`).

### 6.5 Compatibility and performance

- **Opt-in**, so nothing breaks.
- **morse-code** can drop its `: warning: ` grep at once. This checkout's toolchain, run
  as `goal check ./...` from morse-code's root, prints `ok` with no errors or warnings
  (41.9 s).
- **The compiler** cannot adopt `--strict` until its own two warnings are resolved.
- **Performance:** no cost.

### 6.6 Effort

XS–S: half a day for the flag, one day with `[depth-import]`.

---

## 7. Gap 5 — two false errors

### 7.1 A positional literal that sets every field

**Current behaviour.** `holder{map[string]int{}, r, l}` (A.1, `holder.goal:14`) reports
`[unsafe-zero]` for both `m` and `local`.

**Root cause.**

- `litKeys` counts only `*ast.KeyValueExpr` elements
  (`internal/sema/fields.goal:284-296`). A positional literal therefore leaves `present`
  empty, and every unsafe field is reported (`:95-111`).
- The typed stage gets this right: `litFieldKeys` returns `keyed=false`, and `litDiag`
  skips the literal because "Go itself requires every field"
  (`internal/typecheck/nozero.goal:91-94`, `:244-258`).
- But the typed stage never sees a plain `T{…}` (`litClassOf`, `:66-75`). So
  `checkPackage` has no typed finding to suppress the sema one with (`main.go:1285-1304`).

**Proposed change.**

- In `checkStructLit` (and `checkUnsafeDefaults`, for symmetry), return no findings when
  any element is neither a key-value pair nor a spread. Go rejects a positional struct
  literal with too few values, so it is complete by construction.
- Correct `features/08-no-zero-value/SYNTAX.md:50-52`. It says positional literals "are
  **not** part of the goal surface" and that this is "a checker rule", but no rule
  enforces it.
- The alternative, a new `[positional-literal]` error, would reject plain Go for no
  safety gain (§12, question 3).

**Tests.** `testdata/check/08-no-zero-value/positional_complete.goal`, a clean negative
with no markers. It is single-file, so it fits the corpus; then run `task corpus-gen`.

**Risk.** It only removes false positives: 7 of morse-code's 8.

**Effort.** XS.

### 7.2 Elided values in another package's named map type

**Current behaviour.** In A.1, both literals below report
`[go-type-error] missing type in composite literal`, at column 0, while
`goal build ./...` exits 0:

- `other.Catalog{"a": {Name: "x"}}` (`verdict.goal:8`);
- `other.Catalog{"b": {Name: "y", Resources: map[string]string{}}}` (`:12`), which sets
  every field.

Spelling out the element type (`other.Def{…}`, `:16`) is clean.

Emitting the sibling's Go (`goal build --emit ./other`) removes the false error, but only
when run from the module root:

```
$ cd probe && goal check ./verdict                # ok
$ cd <goal repo> && goal check <probe>/verdict    # the two [go-type-error] again
$ cd / && goal check <probe>/verdict              # the two [go-type-error] again
```

**Root cause.**

- **The importer reads only committed Go.** The depth stage type-checks the lowered Go
  with `importer.ForCompiler(fset, "source", nil)` (`internal/typecheck/typecheck.goal:78-81`),
  which builds a package from the `.go` files in its directory. A goal sibling with no
  generated `.go` cannot be imported. That is why the cross-package CLI test emits first
  (`cmd/goal/gotypeerror_crosspkg_test.go:40-46`).
- **The filter catches the import error but not its cascade.** `goTypeDiags` drops
  messages that start with "could not import" (`gotypes.goal:41-43`). go/types then
  reports the elided element `{Name: "x"}` as "missing type in composite literal",
  because its enclosing map type is invalid and there is no element type to infer. That
  message survives the filter.
- **Resolution depends on the working directory.**
  - `importer.ForCompiler(fset, "source", nil)` hard-codes `build.Default`
    (`$GOROOT/src/go/importer/importer.go:72`).
  - In module mode, go/build finds a package by running `go list`, and sets the command's
    directory only when `Context.Dir` is non-empty (`$GOROOT/src/go/build/build.go:1234-1238`).
    `build.Default.Dir` is empty, so `go list` runs in the process's working directory.
  - So, run from anywhere but the module root, imports resolve in the wrong module, or in
    none at all.
  - It is not the file-relative source directory go/types passes along
    (`$GOROOT/src/go/types/resolver.go:259`, `"."` for the bare names `Load` parses under,
    `typecheck.goal:124-125`). A patched binary that parsed the generated files under
    absolute names still failed from `/`. A patched binary that set `build.Default.Dir`
    to the module root before type-checking passed from `/` and from the goal repo
    (Appendix B).
- **The blind spot is wider than one false error.** Here are the depth-stage import
  failures per morse-code package, run from its root (Appendix B):

  | Package | Sibling imports that failed |
  |---|---|
  | `cmd/morsed` | all 7: adk, engineering, plans, runs, service, skills, tools |
  | `internal/adk` | skills, tools |
  | `internal/engineering` | plans, tools |
  | `internal/plans` | runs, skills, tools |
  | `internal/skills` | runs, tools |
  | `internal/runs`, `internal/service`, `internal/tools` | none (they import no siblings) |

  Every sibling import fails, while the third-party ones (ADK, genai) load. In
  morse-code, no typed check ever sees a type from another of its own packages:
  implements, must-use, the elided and generic nozero forms, and `[go-type-error]` alike.
  `ok` does not say so.

**Proposed change.**

- **Shared fix B (§10.2).** Pin the importer's `go list` to the module root, which removes
  the working-directory dependence (verified with a patched binary). Add a goal-aware
  importer that loads module-local goal packages from their transpiled Go. Pinning alone
  leaves the false error in place when no generated Go exists (also verified).
- **Backstop** for imports that still fail (a third-party cgo package, for example): drop
  a "missing type in composite literal" error whose enclosing composite literal has an
  invalid type (`p.Info.Types[outer].Type` is `Typ[Invalid]`). In that position the error
  is always a cascade.

**Tests.**

- A `goalModule` CLI test with two packages and **no emit step**: the
  `other.Catalog{"a": {Name: "x", Resources: …}}` case passes `goal check`.
- `TestCheckSurfacesCrossPackageGoTypeError` without its `build --emit` step:
  `mathx.Double("not an int")` is reported with no generated Go on disk.
- Working-directory independence: after `t.Chdir(t.TempDir())`,
  `goal check <abs module>` gives the same findings as from the root.
- A unit test for the backstop, with a deliberately unresolvable import.

**Compatibility and performance.**

- **Removes** the false errors, but also **surfaces** real cross-package type errors and
  typed findings that are hidden today. Run it over morse-code before landing, and expect
  new, genuine findings.
- **Cost.** Each module-local sibling is transpiled once per run and cached. On
  morse-code, transpiling costs about 2.9 s, almost all of it foreign enrichment, which
  shared fix D removes. go/types over the siblings should be small beside the roughly
  35 s of go/types time on morse-code, most of it presumably spent reading ADK and genai
  from source (Appendix B, §10.4).

**Effort.** M, 2–3 days. The working-directory fix alone is XS and can land first; the
patched binary needed one assignment plus a module-root lookup.

---

## 8. Gap 6 — explicit `nil`, `var` and friends bypass the rule

### 8.1 Current behaviour

In A.6 only `ViaEmpty` (`Step{}`, `bypass.goal:23`) is reported. All of these pass with
no finding:

- `Step{ID: "a", Inputs: nil, Failure: nil}`: explicit `nil`;
- `var s Step; return s`: a `var` zero;
- `new(Step)`: a `new` zero;
- `s.Inputs["k"] = "v"`: a write to a possibly nil map;
- `s.Failure.ID`: a dereference of a possibly nil pointer.

A.11 widens the list. These pass too:

- `Job{Name: "x", K: nil}`: an explicit `nil` for an **enum** field;
- `var k Kind; return k`;
- `Outer{Label: "x"}`, whose omitted `S Step` carries a nil map;
- a named result: `func NamedResult() (s Step) { return }`;
- `make([]Step, 3)`.

A.10 shows the cost: `var j Job` passes `goal check`, and the exhaustive `match` on
`j.K` then panics at run time.

### 8.2 Root cause

This is by design, and the design is on record.

- **Only literals are checked.** `CheckFields` walks only composite literals and variant
  constructions (`internal/sema/fields.goal:37-53`). `var`, `new`, named results, `make`
  and decode targets never reach it.
- **Presence is syntactic.** A keyed field counts as set whatever its value
  (`fields.goal:96-98`; `litKeys` at `:284-296`).
- **Structs are opaque.** `ZeroSafety` calls every struct safe without looking inside
  it (`zerosafety.goal:58-60`).
- **The recorded decisions behind this:**
  - "an author who writes a field explicitly — even `fallback: nil` — has made a
    deliberate choice and is taken at their word"
    (`features/08-no-zero-value/SYNTAX.md:134-137`); `docs/DECISIONS.md:749` says the
    same;
  - the 08-revision refused "global bare-zero rejection" as far too broad
    (`DECISIONS.md:3666-3670`);
  - the spec defers "full nil-elimination across all pointer types"
    (`docs/goal-design-spec.md:726`);
  - the `...defaults` decision record quotes the user's own aim: "reject anything unsafe;
    all zero-valued pointers should be rejected" (`DECISIONS.md:757`).

### 8.3 Options, scored against the morse-code evidence

The evidence report counted 87 findings: 79 guarded hazards, 8 false positives and
**0 live bugs**. 58 of the fixes named an absent value, and 9 used a `var` placeholder. A
new rule earns its place by catching what guards cannot, not by re-flagging guarded code.

| Rule | Catches | Legitimate code it blocks | Recommendation |
|---|---|---|---|
| **R1**: `nil` used as a sum-type value (`K: nil`, `return nil` from an enum-returning func, `var k Kind = nil`) | A.11's `ExplicitNilEnum` | none: `nil` is never a variant | do now |
| **R2**: `var x T`, `new(T)` or a named result, where T is a sum type or a goal struct holding one (directly or through nested goal structs), read before it is assigned | A.10's `var j Job`, A.11's `VarEnum` | without exemptions: the zero value returned beside an error (`return j, err`, or a bare `return` with named results), and decode targets (`json.Unmarshal(b, &x)`). §8.4 exempts both | do now, in the narrowed form of §8.4 |
| **R3**: R2 extended to every unsafe-zero field (maps, pointers, funcs, interfaces) | A.6's `ViaVar` and `ViaNew` | the 9 morse-code `var` placeholders, each guarded | after sign-off, or only under `--strict` |
| **R4**: a narrow `[nil-map-write]`: a write `x.F[k] = v` (or `op=`, `++`) to an **unexported** map field that no code in the package ever sets to a non-nil value | a write that must panic | none in the unexported form. An exported field can be filled by JSON/YAML decoding or by another package, neither of which is a syntactic store, so it is out of scope | do now, unexported only |
| **(b) as briefed**: an explicit nil map plus any write to the field | — | it would fire on guarded code only. The report says every flagged write follows an assignment. The compiler's lazily initialized `hoisted` map is the canonical case: its literals leave it nil (`emit.goal:190`, `:1852`), `hoistStmt` creates it (`:1430-1431`), and `hoistExpr`, another function, writes it (`:1498`). Writing `hoisted: nil`, the usual way to clear those two `[unsafe-zero]` findings, would make (b) fire on a guarded map | reject |
| **R5**: `ZeroSafety` looks inside goal structs, so an `Outer{}` hiding a nil map is unsafe | A.11's `NestedZero` | nested config structs that are filled after construction | together with R3 |
| **(a)**: require `Option[T]` for explicitly nil pointer fields, or a marked justification | `Failure: nil` | the 58 explicit-nil sites would become `Option` migrations (27 reads of `.Gate`, 19 of `.Progress`, 11 of `.Review`, …) or markers. `Option[map]` and `Option[func]` lower to `*map` and `*func`, so this suits pointers only, and no justification syntax exists | needs sign-off: it reverses `SYNTAX.md:134-137` and is the spec's deferred §5 decision |

### 8.4 Proposed change

- **R1 `[nil-sum-type]`**, Error, feature 01-enums, in sema. It flags a literal `nil`
  that is:
  - keyed to an enum or sealed field (`info.Structs`, `info.Enums`, `info.Sealed`);
  - returned from a function whose result is a sum type (`info.FuncSignatures`);
  - the initializer of a sum-typed `var`.

  Every other assignment and call argument needs go/types context (an untyped `nil`
  stays untyped in `types.Info`), so leave those for later.
- **R2** extends `[unsafe-zero]`, Error, reported at the declaration:
  ``var `j` of type `Job` leaves `K` (enum `Kind`) nil and is read at main.goal:25
  before it is assigned``.
  - It is an intraprocedural pass in source order: report when the variable's first use
    is a read. Source order, rather than definite assignment, keeps loop-carried
    variables (`var last Job; for … { last = x }; use(last)`) quiet.
  - Each of these counts as assignment: `x = …`, field assignments covering every
    sum-typed field, and `&x` passed to a call.
  - **Exempt the zero-value-with-error idiom.** A read that is returned beside an error
    (`return j, err` with a non-`nil` error expression) is not reported, and neither is a
    bare `return` with named results in a function whose last result is `error`. goal's
    own answer is `Result[T, error]`, but native `(T, error)` returns are legal goal, and
    without this exemption R2 would block them.
  - It lives in sema. The binder planned in `LSP-NAVIGATION-ARCHITECTURE.md` (§7, Slice 1)
    would simplify the local-variable tracking, but this rule need not wait for it.
- **R4 `[nil-map-write]`**, Error, feature 08, a typed check beside `consultedFields`
  (`internal/typecheck/mustuse.goal:207-217`).
  - It applies to **unexported** map fields only. Decoders and other packages cannot
    set those, so every store is visible in the package.
  - Per field object, collect the sites that store a value into it (a non-nil literal
    value, `x.F = …` with anything but `nil`, or `&x.F` passed to a call) and the writes
    `x.F[k] = …`.
  - When a field has writes but no store, report each write.
- **R3, R5 and (a)** wait for the questions in §12.

### 8.5 Tests

- **Corpus**, single-file. These fit `testdata/check/08-no-zero-value`, with R1 under
  `01-enums`:
  - positive, marked `// want`: `nil_enum_field.goal` (`K: nil`),
    `nil_enum_return.goal`, `var_enum_read.goal`, `var_struct_with_enum.goal` (A.10's
    shape), `named_result_enum.goal`;
  - negative, no markers: `var_assigned_before_use.goal` and `var_decode_target.goal`
    (`json.Unmarshal(b, &x)`).
- **Corpus, for R2's exemption:** `var_zero_with_error.goal` (`return j, err`), a clean
  negative.
- **CLI, for R4:**
  - a write to an unexported map field that only explicit `nil` ever sets reports
    `[nil-map-write]`;
  - a lazily initialized map (`if s.m == nil { s.m = map… }`), a constructor-built map,
    a map filled through `&s.m`, and an exported map field all stay clean.
- **Catalog.** Add both new codes to `internal/guide/catalog.goal`, as
  `TestDiagnosticCatalogMatchesSource` requires. Then run `task corpus-gen` and
  regenerate the AI bootstrap golden.

### 8.6 Compatibility and performance

- **R1, R2 and R4** should not fire on guarded code. Their counts were not measured by a
  checker, so run the patched checker over morse-code and `./internal` before release.
- **A grep of morse-code for R2** finds nothing to fire on:
  - morse-code's three enums (`gateKind`, `verdict`, `outcome`) are unexported in
    `plans`;
  - the only struct holding one is `plans.judgment`, which is never `var`-declared,
    `new`-allocated or used as a named result;
  - the 9 `var` placeholders are `runs.Run` values, and `runs` cannot hold a `plans`
    enum, because `plans` imports `runs`.
- **R3** re-flags the 9 morse-code placeholders. **(a)** touches the 58 explicit-nil
  sites and the reads behind them.
- **Performance.** R1 and R2 are AST walks costing milliseconds. R4 reuses the typed
  stage's `Selections` and costs little next to go/types itself.

### 8.7 Effort

- R1: XS–S.
- R2: M, for the assigned-before-read pass and its exemptions.
- R4: S.
- R3 and R5: S each, once agreed.
- (a): M, plus the migration.

---

## 9. Gap 7 — enums do not survive `encoding/json` or YAML

### 9.1 Current behaviour

A.7 is a struct holding a unit enum `K`, a payload enum `S` and an `Option[int]` `O`, all
with `json`/`yaml` tags:

```
json.Marshal  -> {"k":{},"s":{"R":2},"o":3} err=<nil>
json.Unmarshal -> err=json: cannot unmarshal object into Go struct field holder.k of type main.kind
yaml.Marshal  -> "k: {}\ns:\n    r: 2\no: 3\n" err=<nil>
panic: reflect.Set: value of type map[string]interface {} is not assignable to type main.kind [recovered, repanicked]
```

- **Unit enum.** It marshals as `{}` and cannot be read back.
- **YAML (`gopkg.in/yaml.v3` v3.0.1).** Decoding panics inside yaml.v3, which re-panics
  anything that is not a YAML error. The process crashes unless the caller recovers.
- **Payload variant.** `{"R":2}` carries no discriminator, so `Circle` and `Square`
  cannot be told apart. It also uses the Go field name `R`, not goal's `r`.
- **`Option[int]`** lowers to `*int`, keeps its tags, and round-trips as `3`.
- **`goal check`** reports none of this, only the `[unresolved-dropped-field]` warning
  for `O`.

### 9.2 Root cause

- **The §8.1 encoding.** An enum lowers to a marker interface plus one struct per
  variant (`internal/backend/emit.goal:340-371`, `internal/backend/lower.goal:347-376`).
  Payload fields become exported Go fields with no struct tags (`lower.goal:369`).
- **Decoding needs a concrete type.** `encoding/json` and yaml can marshal whatever
  concrete struct sits in the interface, which yields `{}`. They cannot decode into an
  interface-typed field, because there is no concrete type to allocate.
- **The enum type cannot carry the fix.** Go forbids methods on interface types. goal
  lowers enum methods by adding them to the marker interface and forwarding from each
  variant (A.8), and it rejects pointer receivers on sum types
  (`[sum-type-pointer-receiver]`, `internal/sema/enums.goal:97`).

### 9.3 Options

**Option 1: generate `MarshalText`/`UnmarshalText` for unit-only enums. Infeasible as
stated.** Under the interface lowering the methods can only sit on the variant structs. A
Go experiment (A.14, variant A) confirms that marshalling then works (`{"k":"Beta"}`) but
decoding still fails:

- JSON: `cannot unmarshal string into Go struct field holderA.k of type main.kindA`;
- YAML: a panic.

It becomes feasible only with a lowering change.

**1b. A boxed enum — the form to choose if a lowering change is approved.** The enum
lowers to `type kind struct{ v kindVariant }`, with the variant interface inside it.

- **Generated methods.**
  - Unit-only enums: `MarshalText` and `(*kind).UnmarshalText`, by variant name.
  - Payload enums: `MarshalJSON`/`UnmarshalJSON`, plus `MarshalYAML() (interface{}, error)`
    and the legacy `UnmarshalYAML(func(interface{}) error) error`, which yaml.v3 still
    honours. Neither YAML method needs a yaml import, so goal stays dependency-free.
- **Experiment results.** Variants B and C of A.14 round-trip both kinds of enum through
  JSON and yaml.v3, including behind a pointer (the `Option` lowering), in slices and in
  maps. Marshalling a zero enum returns an error ("no variant (zero value)"), and an
  unknown variant name on decode is an error, not garbage.
- **A.14 is single-package, and its shape does not work across packages.** Another
  package cannot construct `kindB{v: …}`, because `v` is unexported, and a positional
  `kindB{…}` is rejected for the same reason. The compiler constructs `sema.Severity` and
  `sema.Mode` from other packages, so the box's field must be exported. A follow-up
  prototype with `type Kind struct{ Variant interface{ isKind() } }`, built across two
  packages, passed construction, `==`, match with a payload binding, map keys and
  values, `*Kind`, and JSON, yaml.v3 and yaml.v2 round-trips.
- **Payload wire format.** Externally tagged, with unit variants as bare strings:
  `{"s":{"Circle":{"r":2}},"s2":"Square"}`. This matches serde's default and keeps
  unit-only enums as plain strings. Variant structs get `json:"<goal name>"
  yaml:"<goal name>"` tags.
- **Cost.** Everything that depends on today's shape changes:
  - enum construction and declaration lowering;
  - `match` lowering (`switch k.v.(type)`), and the method forwarders, which become real
    methods;
  - foreign-enum reconstruction (`markerEnumName` and `reconstructForeignEnums`,
    `foreign.goal:271-322`);
  - the typed stage's interface fallback (`nozero.goal:174-181`);
  - 11 hand-written Go sites in 5 files that type-assert or construct variants (a regex
    count): `cmd/goal/main.go` (4), `cmd/goalc/main.go` (2),
    `internal/corpus/check_runner.go` (1), `cmd/goal-wasm/main_wasm.go` (1),
    `internal/interp/value_test.go` (3);
  - 10 sites in the compiler's own `.goal` source that type-assert a variant struct
    directly, leaking today's lowering into goal code: `internal/interp/interp.goal`
    (2), `internal/interp/eval.goal` (3), `internal/fix/fix.goal` (3),
    `internal/lsp/diagnostics.goal` (2). They must become `match` or `==` before the
    lowering flips, or the second bootstrap stage does not compile;
  - about 20 of the 82 `.go.expected` goldens;
  - the self-host fixpoint, which covers the compiler's 5 enums (`ast.ChanDir`,
    `ast.FuncMod`, `sema.Mode`, `sema.Severity`, `interp.Value`).
- **Size:** L–XL.

**1c. A scalar tag for unit-only enums** (`type kind struct{ tag uint8 }`). Cheaper per
value, but it forks the lowering into two encodings for construction, `match` and foreign
reconstruction. Payload enums still need 1b.

**1d. Generated `MarshalJSON` on the containing struct.** Rejected:

- it collides with user-defined methods;
- Go's method promotion lets it hijack the encoding of any struct that embeds the type;
- it misses enums at the top level and in slices;
- YAML would need an import.

**Option 2: report enum fields in encoded structs. Feasible now.** A new `[enum-encoding]`
Error, feature 01-enums, in two parts:

- **Sema part.** Flag a field of a goal struct that carries any `json:` or `yaml:` tag
  when its type contains a sum type: an enum, a sealed interface or a closed-E `Result`.
  Containment counts directly or through `[]`, `[N]`, `map[K]V` (either side), `*`,
  `Option[…]`, or a nested goal struct. Struct tags are already on the AST
  (`fields.goal:20`). Message: ``field `holder.K` holds enum `kind`, which encoding/json
  and yaml cannot decode (it marshals as `{}`, and decoding fails or panics); store the
  variant name or another plain value and convert``. A field tagged `json:"-"` (or
  `yaml:"-"`) is skipped by that codec, so it is exempt.
- **Typed part.** The original repro was untagged (`{"K":{}}`), so the sema part alone
  would miss it. The typed part flags a call whose argument's type (after dereference)
  contains a sum type in an exported field or element. The calls are:
  - `encoding/json`: `Marshal`, `MarshalIndent`, `Unmarshal`, `(*json.Encoder).Encode`,
    `(*json.Decoder).Decode`;
  - the matching `gopkg.in/yaml.v2`/`v3` functions.

  It stops at types that implement `json.Marshaler` or `encoding.TextMarshaler`, so the
  rule retires itself for enums once 1b generates codecs.

**Enums with payloads.** Option 2 rejects them in encoded structs, exactly like unit
enums. Option 1b gives them the externally tagged format above. There is no unit-only
shortcut for them.

### 9.4 Proposed change

Ship option 2 now. Treat 1b as its own language decision (§12, question 6); variants B and
C of A.14 are its prototype. Until then, the morse-code advice stands: keep enums out of
persisted types.

### 9.5 Tests

- **Corpus** (`testdata/check/01-enums`):
  - positive, marked `// want "enum-encoding"`: `enum_json_tag.goal`, plus slice, map,
    `Option` and nested-struct variants;
  - negative: an enum field in an untagged struct that is never encoded, and an enum
    field tagged `json:"-"`.
- **Catalog.** Add `[enum-encoding]` (feature 01-enums, error) to
  `internal/guide/catalog.goal`; `TestDiagnosticCatalogMatchesSource` fails without it.
- **CLI, for the typed part.** `json.Marshal(h)` with an untagged enum field reports
  `[enum-encoding]` at the call. For YAML, the temp module uses
  `replace gopkg.in/yaml.v3 => ./yamlstub`, a stub exposing `Marshal` and `Unmarshal`,
  so the test needs no network.
- **For 1b, later.** A behavioural round-trip test in `internal/backendtest`, in the style
  of `enum_method_test.go` (stdlib JSON only), followed by golden updates.

### 9.6 Compatibility and performance

- **Option 2** breaks only programs that already lose data or crash. morse-code keeps
  enums out of persisted types, so expect few or no findings; check before landing. Its
  cost is one AST walk, plus a scan of call expressions in the typed stage.
- **1b** changes the Go shape of every enum, and breaks hand-written Go that type-asserts
  variants.

### 9.7 Effort

- Option 2: S–M (S for the sema part, S for the typed part).
- 1b: L–XL.

---

## 10. Shared fixes

### 10.1 A — one qualified type table on `sema.Info` (gaps 1, 2; A.9; `...defaults`)

- **The table.** Add `TypeDecls map[string]string` to `sema.Info`. Each value is
  `"struct"`, `"interface"`, or the underlying type text, exactly as `buildDeclKinds`
  produces today.
  - Fill it in `Resolve`, next to `resolveTypeDecl` (`resolve.goal:213`), and union it in
    `Merge` (`resolve.goal:44-59`).
  - Key foreign entries `alias.T`, qualified with `qualifyForeignType`.
  - Add `GoalPackages map[string]bool` for the aliases whose package is goal-authored.
- **`ZeroSafety`** reads that table and keeps the qualifier when it looks a name up. It
  still strips `*`, but no longer the `pkg.` prefix (`zerosafety.goal:105-111`). Foreign
  enums, already keyed `alias.Enum`, then resolve.
- **Aliases.** `EnrichForeign` dedupes imports by path and keeps the first alias it
  meets (`foreign.goal:83-96`), so a second file that imports the same package under
  another name gets no `alias.T` keys. Key foreign facts by import path, and resolve each
  file's alias through that file's own imports.
- **Consumers.**
  - `CheckFields` and `CheckUnsafeDefaults` (`fields.goal:38`, `:168`);
  - the backend's `e.typeDecls` and `zeroLit` (`emit.goal:214`, `lower.goal:419`);
  - the typed stage's `sema.ZeroSafety(gt, nil, p.Sema, 0)` (`nozero.goal:106`), which
    today passes no declarations at all.
- **Relationship to the binder.** `LSP-NAVIGATION-ARCHITECTURE.md` plans a located
  `Object`/`Scope` binder in `internal/sema` (§3.1, §7), with cross-package resolution in
  Slice 2 (§8). Its open question 2 recommends that the LSP adopt the binder first and the
  checker "opportunistically".
  - This table is the package-scope *type* subset of that model, without positions, keyed
    the way Slice 2 resolves `pkg.Sym`.
  - Build it now as a narrow interim, shaped so the binder's package index can fill it
    later without changing its consumers. It does not need to wait for the binder.

### 10.2 B — a goal-aware, cwd-independent importer for the depth stage (gaps 5b, 1)

- **Goal-aware.** `typecheck.Importers` gets a `types.ImporterFrom`.
  - For a module-local path whose directory holds `.goal` files, it transpiles that
    package (`backend.TranspilePackage`) and parses the output under the sibling's
    absolute file names, so positions point at its `.goal` files. It type-checks the
    result with the same importer and caches it per run, together with the sibling's
    `sema.Info`, which gap 1 needs.
  - Every other path goes to the source importer.
- **Independent of the working directory.** Before the run, set `build.Default.Dir` to
  the module root of the package being checked (§7.2). A patched binary with exactly this
  change passed from `/` and from the goal repo.
  - `build.Default` is process-global. That suits the CLI. The LSP should set it once per
    workspace root, not per request.
  - The cleaner long-term form removes the global: the goal-aware importer above resolves
    every path itself, running `go list` in the module root.
- **Export data, an option worth testing.** Instead of type-checking dependencies from
  source, run one `go list -overlay <overlay> -export -deps` in the module root and
  import everything through `importer.ForCompiler(fset, "gc", lookup)`. The overlay holds
  the transpiled closure, which `goal build` already writes (`writeOverlay`,
  `main.go:1585`). It should also remove most of the roughly 35 s of go/types time on
  morse-code, presumably spent reading ADK and genai from source. It is untested here:
  first confirm that export-data positions keep the `.goal` names from the `//line`
  directives, which `isGoalDeclared` depends on.
- **Source over stale Go.** Prefer transpiled `.goal` over a committed generated `.go`,
  as US-020 does for enums. For the compiler's own tree the two are identical whenever
  `verify-generated` passes.
- **Shared plumbing.** `cmd/goal` already discovers this closure for `goal build`
  (`discoverClosure`, `main.go:892`). The LSP design's unified module model (§3.3, §8.1)
  is the natural home for the "import path → directory" mapping.

### 10.3 C — `goal build`/`run`/`test` run sema (gap 3; enforcement for 1, 2, 5a, 6, 7)

Specified in §5.3:

- run sema over the facts the backend already holds;
- Step 1: gate on `[non-exhaustive-match]`;
- Step 2: gate on every sema Error, with `--nocheck` as the escape hatch.

Once Step 2 lands, the sema rules from gaps 1, 2, 6 and 7 block builds too.

### 10.4 D — a per-run import-resolution cache (performance of C and B)

- **The cost.** `DefaultResolver` runs `go list` for every import that is not
  module-local, stdlib included, in every package (`foreign.goal:575-580`, `:629-637`).
  Sema and the backend each enrich separately, so `goal check` pays twice.
- **The fix.** Cache the "import path → directory" mapping and the parsed foreign facts
  per process, and reuse them across packages and stages. This also speeds up
  `goal check` itself.
- **Out of scope here:** the remaining roughly 35 s of morse-code's check. By inference
  it is go/types reading ADK and genai from source (Appendix B). Export data
  (`go list -export`, §10.2) would address it; see item 9 of the evidence report.

### 10.5 Where the gaps meet

- **Gaps 1 and 2 are one fault:** struct and type facts resolved per file and by bare
  name. Fix A closes both, plus A.9 and the `Reader{}` bug.
- **Gaps 1 and 5b share fix B.** A cross-package literal in elided or generic form cannot
  be checked until the typed stage can see the sibling.
- **Gap 3 and gap 6 (R2) meet at the `default:` arm.** Once build enforces
  exhaustiveness, a zero enum is the only way to reach that panic, and R2 closes most of
  those.
- **Fix C turns every sema rule into a build gate,** including those for gaps 1, 2, 5a, 6
  and 7. That is why Step 2 waits until the compiler's own tree is clean.

---

## 11. Recommended order of work

| Step | Work | Size | Depends on | Why here |
|---|---|---|---|---|
| 1 | Gap 4: `--strict` (rename the internal `strict` variable first) | XS–S | — | morse-code can drop its grep at once |
| 2 | Gap 3 Step 1: build/run/test run sema on the backend's Info; block `[non-exhaustive-match]`; move `Option`/`Result` arms into sema and lower their `_` arms; make the default arm truthful | S–M | — | turns exhaustiveness from a gate into a guarantee, and restores the documented contract |
| 3 | Gap 5a: credit positional literals; correct `SYNTAX.md:50-52` | XS | — | removes 7 of morse-code's 8 false positives |
| 4 | Fix A, then gap 2, A.9 and the backend's `...defaults` | S | — | the foundation for gap 1, and small |
| 5 | Fix B: the working-directory fix first (XS), then the goal-aware importer; gap 5b | M | — | exposes the cross-package blind spot; run it over morse-code before merging |
| 6 | Gap 1: the sema half, then the typed half | M | step 4; step 5 for the typed half | the largest coverage gain for morse-code (`cmd/morsed`) |
| 7 | Gap 7 option 2: `[enum-encoding]` | S–M | — (Step 2 of gap 3 makes it block builds) | independent; move it earlier if enums are about to enter persisted types |
| 8 | Gap 6: R1 and R4, then R2, in the narrowed forms of §8.4 | S, S, M | — | the rules that block no legitimate code |
| 9 | Gap 3 Step 2: fix the compiler's four findings, gate on every sema error, add `--nocheck` | S + S | step 2, and ideally steps 4–8, so the gate carries the new rules | the docs' contract, without breaking self-hosting |
| 10 | Fix D: the resolver cache | S–M | — | required if step 2 is built as a second sema pass; otherwise a speed-up |
| 11 | Gap 7 option 1b: boxed enum lowering with codecs | L–XL | sign-off | a language change; its prototype is A.14 |

Steps 1, 3 and 7 are independent and can run in parallel with anything else. R3, R5, gap 6
option (a) and gap 7 option 1b wait for the decisions in §12.

---

## 12. Decisions needed

1. **Build-gate scope (gap 3).** Step 1 now and Step 2 later (recommended)? Or go straight
   to gating on every error with `--nocheck`, fixing the compiler's four findings first?
2. **Unexported fields in cross-package literals (gap 1).** Check exported fields only
   (recommended)? Or also flag unexported unsafe fields, with "use a constructor from
   `other`"?
3. **Positional literals (gap 5a).** Credit them and correct `SYNTAX.md:50-52`
   (recommended)? Or enforce that paragraph with a new `[positional-literal]` error?
4. **Explicit `nil` (gap 6).** Keep "taken at their word" for maps, funcs and interfaces
   and add only R1, R2 and R4 (recommended)? Or reopen the deferred §5 decision for
   pointers (option (a)) and for `var` of any unsafe struct (R3, R5)?
5. **Warnings with no in-package fix (gap 4).** Accept that `--strict` fails on them? Or
   add an acknowledgement mechanism, such as a comment directive, which would be new
   surface?
6. **Enum lowering (gap 7).** Adopt the boxed lowering with generated codecs (option 1b)?
   Or keep `[enum-encoding]` as the permanent answer?

---

## Appendix A — probe sources

Each probe is a separate module, run from its root with the toolchain built from this
checkout. Every `go.mod` reads `module <name>` and `go 1.26`; A.7 also requires
`gopkg.in/yaml.v3 v3.0.1` (run `go mod tidy` first).

### A.1 `probe` — gaps 1, 2, 5a and 5b

`other/other.goal`:

```goal
package other

type Def struct {
    Name      string
    Resources map[string]string
}

func Local() Def { return Def{Name: "x"} }

type Catalog map[string]Def
```

`verdict/verdict.goal`:

```goal
package verdict

import "probe/other"

func remote() other.Def { return other.Def{Name: "x"} }

func named() other.Catalog {
    return other.Catalog{"a": {Name: "x"}}
}

func namedFull() other.Catalog {
    return other.Catalog{"b": {Name: "y", Resources: map[string]string{}}}
}

func explicitElem() other.Catalog {
    return other.Catalog{"c": other.Def{Name: "z", Resources: map[string]string{}}}
}
```

`holder/types.goal`:

```goal
package holder

type Reader interface { Read() string }
```

`holder/holder.goal`:

```goal
package holder

type Local interface { Write(string) }

type holder struct {
    m      map[string]int
    remote Reader
    local  Local
}

func omits() holder { return holder{m: map[string]int{}} }

func positional(r Reader, l Local) holder {
    return holder{map[string]int{}, r, l}
}
```

- `goal check ./...` prints the six findings in §3.1 and exits 1.
- `goal build ./...` exits 0.
- For §7.2, run `goal build --emit ./other`, then `goal check ./verdict` from the root
  and from elsewhere.

### A.2 `probe2b` — gap 2, every kind of named type

`h/types.goal`:

```goal
package h

type Reader interface { Read() string }

enum Mode {
    On
    Off
}

type Index map[string]int

type Hook func()

type Ptr = *int
```

`h/holder.goal`:

```goal
package h

type holder struct {
    remote Reader
    mode   Mode
    idx    Index
    hook   Hook
    p      Ptr
    n      int
}

func omits() holder {
    return holder{n: 1}
}
```

This reports only `mode`. Append the declarations from `types.goal` to `holder.goal`
(leaving `types.goal` as just `package h`), and all five fields are reported.

### A.3 `probe2c` — gap 2 through `...defaults`

`h/types.goal`:

```goal
package h

type Reader interface { Read() string }

type Index map[string]int
```

`h/holder.goal`:

```goal
package h

type holder struct {
    remote Reader
    idx    Index
    n      int
}

func viaDefaults() holder {
    return holder{n: 1, ...defaults}
}
```

The output:

```
$ goal check ./...
h/holder.goal:10:0: error: [go-type-error] invalid composite literal type Reader
$ goal build ./...
h/holder.goal:10:1: error: [go-build] invalid composite literal type Reader
$ goal build --emit=<dir> ./...   # emitted: return holder{n: 1, remote: Reader{}, idx: Index{}}
```

### A.4 `probe3` — gap 3

`matchp/matchp.goal`:

```goal
package matchp

enum Kind {
    A
    B
    C
}

func Name(k Kind) string {
    return match k {
        Kind.A => "a"
        Kind.B => "b"
    }
}

func Stmt(k Kind) int {
    n := 0
    match k {
        Kind.A => { n = 1 }
        Kind.B => { n = 2 }
    }
    return n
}

func MakeC() Kind {
    return Kind.C
}
```

`cmd/m3/main.goal`:

```goal
package main

import (
    "fmt"

    "probe3/matchp"
)

func main() {
    fmt.Println(matchp.Name(matchp.MakeC()))
}
```

`optp/optp.goal`:

```goal
package optp

func Get(o Option[int]) int {
    n := 0
    match o {
        Option.Some(v) => { n = v }
    }
    return n
}
```

`resp/resp.goal`:

```goal
package resp

import "errors"

func parse(s string) Result[int, error] {
    if s == "" {
        return Result.Err(errors.New("empty"))
    }
    return Result.Ok(1)
}

func Use(s string) int {
    n := 0
    match parse(s) {
        Result.Ok(v) => { n = v }
    }
    return n
}
```

To reproduce §5.1:

- `goal check ./matchp` exits 1, and `goal build ./matchp` exits 0.
- `goal run ./cmd/m3` panics.
- `goal build ./optp` and `goal build ./resp` each exit 3.

### A.5 `probe4` — gap 4

`warnp/warnp.goal`:

```goal
package warnp

type Box struct {
    Val Option[int]
}

func Make() Box {
    return Box{Val: Option.None}
}
```

### A.6 `probe6` — gap 6

`bypass/bypass.goal`:

```goal
package bypass

type Step struct {
    ID      string
    Inputs  map[string]string
    Failure *Step
}

func Explicit() Step {
    return Step{ID: "a", Inputs: nil, Failure: nil}
}

func ViaVar() Step {
    var s Step
    return s
}

func ViaNew() *Step {
    return new(Step)
}

func ViaEmpty() Step {
    return Step{}
}

func Write(s Step) {
    s.Inputs["k"] = "v"
}

func Deref(s Step) string {
    return s.Failure.ID
}
```

Only `bypass.goal:23` (`ViaEmpty`) is reported, once for `Inputs` and once for
`Failure`.

### A.7 `probe7` — gap 7

`cmd/enc/main.goal`:

```goal
package main

import (
    "encoding/json"
    "fmt"

    "gopkg.in/yaml.v3"
)

enum kind {
    Alpha
    Beta
}

enum shape {
    Circle { r: float64 }
    Square { side: float64 }
}

type holder struct {
    K kind  `json:"k" yaml:"k"`
    S shape `json:"s" yaml:"s"`
    O Option[int] `json:"o,omitempty" yaml:"o,omitempty"`
}

func main() {
    h := holder{K: kind.Beta, S: shape.Circle(r: 2), O: Option.Some(3)}
    b, err := json.Marshal(h)
    fmt.Printf("json.Marshal  -> %s err=%v\n", b, err)
    var back holder
    err = json.Unmarshal(b, &back)
    fmt.Printf("json.Unmarshal -> err=%v\n", err)
    y, err := yaml.Marshal(h)
    fmt.Printf("yaml.Marshal  -> %q err=%v\n", y, err)
    var yback holder
    err = yaml.Unmarshal(y, &yback)
    fmt.Printf("yaml.Unmarshal -> err=%v\n", err)
}
```

`goal run ./cmd/enc` prints the lines in §9.1 and then panics.

### A.8 `probe7b` — how enum methods lower today

`em/em.goal`:

```goal
package em

enum kind {
    Alpha
    Beta
}

func (k kind) Name() string {
    return match k {
        kind.Alpha => "Alpha"
        kind.Beta => "Beta"
    }
}
```

`goal build --emit` gives
`type kind interface { Name() string; iskind() }`, a free function
`kind_Name(k kind)`, and a forwarding `Name()` method on each of `kind_Alpha` and
`kind_Beta`.

### A.9 `probe8` — qualifier stripping in `ZeroSafety`

`other/other.goal`:

```goal
package other

enum Kind {
    A
    B
}

type Reader interface { Read() string }

type Cfg struct { N int }

func MakeKind() Kind {
    return Kind.A
}
```

`user/user.goal`:

```goal
package user

import "probe8/other"

// Cfg is a LOCAL interface that shares a name with other.Cfg (a struct).
type Cfg interface { M() }

type local struct {
    k other.Kind
    r other.Reader
    c other.Cfg
    n int
}

func mk() local {
    return local{n: 1}
}
```

The output, which misses `k` and `r` and wrongly flags `c`:

```
user/user.goal:16:12: error: [unsafe-zero] struct literal `local{…}` omits field `c` of type `other.Cfg`: a nil interface has no safe zero — set it explicitly
```

### A.10 `probe9` — a zero enum reaches the default arm of an exhaustive match

`main.goal`:

```goal
package main

import "fmt"

enum Kind {
    A
    B
}

type Job struct {
    Name string
    K    Kind
}

func label(k Kind) string {
    return match k {
        Kind.A => "a"
        Kind.B => "b"
    }
}

func main() {
    var j Job
    fmt.Println(label(j.K))
}
```

`goal check .` prints `ok`. `goal run .` panics with
`unreachable: non-exhaustive Kind (compiler invariant violated)` at `main.goal:22`, which
is the line of `func main`, not the match.

### A.11 `probe10` — a sealed match, and gap 6 edge cases

`sealedp/sealedp.goal`:

```goal
package sealedp

type Circle struct implements Shape {
    R float64
}

type Square struct implements Shape {
    Side float64
}

sealed interface Shape {}

func Area(s Shape) float64 {
    return match s {
        *Circle(c) => c.R * c.R * 3
    }
}
```

`g6/g6.goal`:

```goal
package g6

enum Kind {
    A
    B
}

type Job struct {
    Name string
    K    Kind
}

type Step struct {
    ID     string
    Inputs map[string]string
}

type Outer struct {
    Label string
    S     Step
}

func ExplicitNilEnum() Job {
    return Job{Name: "x", K: nil}
}

func VarEnum() Kind {
    var k Kind
    return k
}

func NestedZero() Outer {
    return Outer{Label: "x"}
}

func NamedResult() (s Step) {
    return
}

func SliceOfZero() []Step {
    return make([]Step, 3)
}
```

- `goal check ./...` reports only ``sealedp.goal:14:12 … missing implementor `*Square` ``.
- `goal build ./...` exits 0.

### A.12 `probe11` — `...defaults` on another package's type

Use `other/other.goal` from A.1, plus `use/use.goal`:

```goal
package use

import "probe11/other"

func viaDefaults() other.Def {
    return other.Def{Name: "x", ...defaults}
}
```

`goal build ./...` exits 3 with ``goal: use.goal: backend: `...defaults` is not inside a
named struct literal``. `goal check` reports the same failure as `[depth-transpile]` at
`use/use.goal:1:1`.

### A.13 `probe12` — a `_` rest-arm on `Option` and `Result`

`rest/rest.goal`, with `parse` as in A.4:

```goal
func OptRest(o Option[int]) int {
    n := 0
    match o {
        Option.Some(v) => { n = v }
        _ => { n = -1 }
    }
    return n
}

func ResRest(s string) int {
    n := 0
    match parse(s) {
        Result.Ok(v) => { n = v }
        _ => { n = -1 }
    }
    return n
}
```

- `goal build ./...` exits 3 with `Option match must have both Option.Some and
  Option.None arms`.
- With `OptRest` removed, it exits 3 with `Result match must have both Result.Ok and
  Result.Err arms`.

### A.14 Encoding experiment (plain Go, `gopkg.in/yaml.v3` v3.0.1)

Variant A keeps today's interface lowering and puts text methods on the variant structs.
Variants B and C use the boxed lowering proposed as option 1b.

<details>
<summary><code>main.go</code></summary>

```go
package main

import (
	"encoding/json"
	"fmt"

	"gopkg.in/yaml.v3"
)

// (A) today's lowering + MarshalText/UnmarshalText on each variant struct.
type kindA interface{ iskindA() }
type kindA_Alpha struct{}
type kindA_Beta struct{}

func (kindA_Alpha) iskindA()                     {}
func (kindA_Beta) iskindA()                      {}
func (kindA_Alpha) MarshalText() ([]byte, error) { return []byte("Alpha"), nil }
func (kindA_Beta) MarshalText() ([]byte, error)  { return []byte("Beta"), nil }
func (*kindA_Alpha) UnmarshalText([]byte) error  { return nil }
func (*kindA_Beta) UnmarshalText([]byte) error   { return nil }

type holderA struct {
	K kindA `json:"k" yaml:"k"`
}

// (B) boxed lowering: the enum is a struct wrapping the variant interface, so it can carry methods.
type kindBv interface{ iskindB() }
type kindB struct{ v kindBv }
type kindB_Alpha struct{}
type kindB_Beta struct{}

func (kindB_Alpha) iskindB() {}
func (kindB_Beta) iskindB()  {}
func (k kindB) MarshalText() ([]byte, error) {
	switch k.v.(type) {
	case kindB_Alpha:
		return []byte("Alpha"), nil
	case kindB_Beta:
		return []byte("Beta"), nil
	}
	return nil, fmt.Errorf("kindB: no variant (zero value)")
}
func (k *kindB) UnmarshalText(b []byte) error {
	switch string(b) {
	case "Alpha":
		k.v = kindB_Alpha{}
	case "Beta":
		k.v = kindB_Beta{}
	default:
		return fmt.Errorf("kindB: unknown variant %q", b)
	}
	return nil
}

// (C) boxed payload enum, externally tagged; YAML hooks spelled without importing yaml.
type shapeCv interface{ isshapeC() }
type shapeC struct{ v shapeCv }
type shapeC_Circle struct {
	R float64 `json:"r" yaml:"r"`
}
type shapeC_Square struct{}

func (shapeC_Circle) isshapeC() {}
func (shapeC_Square) isshapeC() {}
func (s shapeC) encodable() (any, error) {
	switch v := s.v.(type) {
	case shapeC_Circle:
		return map[string]any{"Circle": v}, nil
	case shapeC_Square:
		return "Square", nil
	}
	return nil, fmt.Errorf("shapeC: no variant (zero value)")
}
func (s shapeC) MarshalJSON() ([]byte, error) {
	x, err := s.encodable()
	if err != nil {
		return nil, err
	}
	return json.Marshal(x)
}
func (s *shapeC) UnmarshalJSON(b []byte) error {
	var name string
	if json.Unmarshal(b, &name) == nil {
		if name == "Square" {
			s.v = shapeC_Square{}
			return nil
		}
		return fmt.Errorf("shapeC: unknown unit variant %q", name)
	}
	var tagged map[string]json.RawMessage
	if err := json.Unmarshal(b, &tagged); err != nil || len(tagged) != 1 {
		return fmt.Errorf("shapeC: want a variant name or a one-key object")
	}
	if raw, ok := tagged["Circle"]; ok {
		var c shapeC_Circle
		if err := json.Unmarshal(raw, &c); err != nil {
			return err
		}
		s.v = c
		return nil
	}
	return fmt.Errorf("shapeC: unknown variant")
}
func (s shapeC) MarshalYAML() (interface{}, error) { return s.encodable() }
func (s *shapeC) UnmarshalYAML(unmarshal func(interface{}) error) error {
	var name string
	if unmarshal(&name) == nil {
		if name == "Square" {
			s.v = shapeC_Square{}
			return nil
		}
		return fmt.Errorf("shapeC: unknown unit variant %q", name)
	}
	var tagged struct {
		Circle *shapeC_Circle `yaml:"Circle"`
	}
	if err := unmarshal(&tagged); err != nil {
		return err
	}
	if tagged.Circle != nil {
		s.v = *tagged.Circle
		return nil
	}
	return fmt.Errorf("shapeC: unknown variant")
}

type holderBC struct {
	K  kindB            `json:"k" yaml:"k"`
	S  shapeC           `json:"s" yaml:"s"`
	S2 shapeC           `json:"s2" yaml:"s2"`
	OK *kindB           `json:"ok,omitempty" yaml:"ok,omitempty"`
	L  []kindB          `json:"l" yaml:"l"`
	M  map[string]kindB `json:"m" yaml:"m"`
}

func try(name string, f func() error) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Printf("%-28s PANIC: %v\n", name, r)
		}
	}()
	if err := f(); err != nil {
		fmt.Printf("%-28s err: %v\n", name, err)
		return
	}
	fmt.Printf("%-28s ok\n", name)
}

func main() {
	a := holderA{K: kindA_Beta{}}
	ja, _ := json.Marshal(a)
	ya, _ := yaml.Marshal(a)
	fmt.Printf("A json=%s yaml=%q\n", ja, ya)
	try("A json.Unmarshal", func() error { var b holderA; return json.Unmarshal(ja, &b) })
	try("A yaml.Unmarshal", func() error { var b holderA; return yaml.Unmarshal(ya, &b) })

	ok := kindB{v: kindB_Alpha{}}
	h := holderBC{K: kindB{v: kindB_Beta{}}, S: shapeC{v: shapeC_Circle{R: 2}}, S2: shapeC{v: shapeC_Square{}}, OK: &ok,
		L: []kindB{{v: kindB_Alpha{}}}, M: map[string]kindB{"x": {v: kindB_Beta{}}}}
	jb, err := json.Marshal(h)
	fmt.Printf("BC json=%s err=%v\n", jb, err)
	yb, err := yaml.Marshal(h)
	fmt.Printf("BC yaml=%q err=%v\n", yb, err)
	check := func(back holderBC) error {
		if back.K.v != (kindB_Beta{}) || back.S.v != (shapeC_Circle{R: 2}) || back.S2.v != (shapeC_Square{}) ||
			back.OK.v != (kindB_Alpha{}) || back.L[0].v != (kindB_Alpha{}) || back.M["x"].v != (kindB_Beta{}) {
			return fmt.Errorf("mismatch %+v", back)
		}
		return nil
	}
	try("BC json round-trip", func() error {
		var back holderBC
		if err := json.Unmarshal(jb, &back); err != nil {
			return err
		}
		return check(back)
	})
	try("BC yaml round-trip", func() error {
		var back holderBC
		if err := yaml.Unmarshal(yb, &back); err != nil {
			return err
		}
		return check(back)
	})
	try("BC zero-value json.Marshal", func() error { _, err := json.Marshal(holderBC{}); return err })
	try("BC unknown variant", func() error { var b holderBC; return json.Unmarshal([]byte(`{"k":"Gamma"}`), &b) })
}
```

</details>

The output:

```
A json={"k":"Beta"} yaml="k: Beta\n"
A json.Unmarshal             err: json: cannot unmarshal string into Go struct field holderA.k of type main.kindA
A yaml.Unmarshal             PANIC: reflect.Set: value of type string is not assignable to type main.kindA
BC json={"k":"Beta","s":{"Circle":{"r":2}},"s2":"Square","ok":"Alpha","l":["Alpha"],"m":{"x":"Beta"}} err=<nil>
BC yaml="k: Beta\ns:\n    Circle:\n        r: 2\ns2: Square\nok: Alpha\nl:\n    - Alpha\nm:\n    x: Beta\n" err=<nil>
BC json round-trip           ok
BC yaml round-trip           ok
BC zero-value json.Marshal   err: json: error calling MarshalText for type main.kindB: kindB: no variant (zero value)
BC unknown variant           err: kindB: unknown variant "Gamma"
```

---

## Appendix B — measurements

The harness is a `_test.go` in `internal/corpus`, supplied through `go test -overlay`. Per
package it times:

- `sema.AnalyzePackageInDir`;
- `sema.AnalyzePackageInDirWith` with a resolver that always fails, which is sema without
  foreign enrichment;
- `backend.TranspilePackage`;
- `typecheck.GoTypesChecker{Shared: typecheck.NewImporters()}.Check`.

`t.Chdir` sets the working directory. Each figure is a single run.

| Tree | Working directory | Packages | Lines | sema | sema without enrichment | transpile | depth (incl. its own transpile) |
|---|---|---:|---:|---:|---:|---:|---:|
| goal `./internal` | goal repo | 17 | 24,576 | 1.24 s | 32 ms | 1.50 s | 3.07 s |
| morse-code | morse-code root | 8 | 6,367 | 2.89 s | 12.6 ms | 2.88 s | 38.0 s |
| morse-code | goal repo | 8 | 6,367 | 2.80 s | — | 2.82 s | 3.83 s |

What the table shows:

- **Sema's cost is foreign enrichment.** Sema without enrichment takes 12.6 ms and 32 ms.
  The rest is enrichment, which runs `go list` per non-local import and package
  (`foreign.goal:575-637`) and is repeated per package (fix D).
- **The depth stage's 38 s** is, by inference, go/types reading ADK and genai from
  source. The harness did not split it per dependency. It matches the evidence report's
  41 s, and this checkout's `goal check ./...` over morse-code, run from its root, took
  41.9 s and printed `ok`.
- **The third row is, by inference, the cwd effect from §7.2.** From the goal repo,
  `go list` cannot resolve morse-code's third-party imports, so they fail silently and
  the depth stage "finishes" ten times faster, having checked less. The harness did not
  record that run's failed imports. The per-package failure table in §7.2 comes from a
  separate run from morse-code's root.

**Patched-binary experiments** (§7.2), both built with `go build -overlay` replacing
`internal/typecheck/typecheck.go`, and run against A.1 with `other.go` emitted:

| Patch | From the module root | From `/` | From the goal repo |
|---|---|---|---|
| none (`2e31a69`) | `ok` | 2 false `[go-type-error]` | 2 false `[go-type-error]` |
| parse generated files under absolute names | `ok` | 2 false `[go-type-error]` | 2 false `[go-type-error]` |
| `build.Default.Dir` = module root, set in `Load` | `ok` | `ok` | `ok` |

With the third patch and **no** emitted Go, the two false errors remain. That is the
goal-aware half of fix B.

**`goal check ./internal` at `2e31a69`** exits 1 with four errors and two warnings:

- `[unsafe-zero]`: `internal/backend/emit.goal:190` (`hoisted`), and `:1852` (twice:
  `hoisted`, `resolvedMatchTypes`);
- `[discarded-trailing-error]`: `internal/sema/foreign.goal:256`;
- `[unresolved-dropped-field]` warnings: `internal/lsp/jsonrpc.goal:31` and
  `internal/sema/check.goal:55`.

---

## 13. Implementation record (2026-12-20)

§12's questions 2–5 took the recommended options. Question 1 went further than recommended:
both steps of the build gate landed, since the compiler's own findings were fixed in the same
work. Question 6 was answered by the user: enums must round-trip JSON, so option 1b landed.
R3, R5 and gap 6 option (a) were left out, as §8.4 holds them for sign-off, and so was the
untested export-data importer (§10.2).

### 13.1 Audit corrections

All 13 probes in Appendix A reproduced exactly. About 140 line citations were checked; all
were within ±3 lines. These claims were wrong and are corrected in place above:

- §2: `goalc` runs the single-file `sema.Analyze`, not `AnalyzePackageInDir`.
- §5.2: `cmdTest` and `cmdRun` skip even the syntax pass, and `cmdTest` also exits 3 on a
  transpile failure.
- §5.3 point 4: `emit.goal:2988` is the closed-E `?` lowering's default, not a match default.
- §6.3: `Diagnostic.Fix` is read by goal code in `internal/lsp`, and `rpcResponse.Error` by
  `encoding/json`, not by hand-written Go.
- §9.3: the 1b cost list missed `internal/interp/value_test.go` (11 Go sites in 5 files, not
  8 in 4) and 10 sites in the compiler's own `.goal` source that type-asserted enum
  variants. A.14's prototype was single-package: its unexported box field cannot be
  constructed from another package.
- §4.2: sema and the backend rendered alias text with different functions.

The implementation surfaced one more:

- **R1's "blocks no legitimate code" (§8.3) does not hold for sealed interfaces.** The
  compiler's AST uses a nil sealed-interface child (`ast.Stmt`, `ast.Expr`) to mean
  "absent". R1 therefore covers enums only, where `nil` is not even valid Go any more.

### 13.2 What landed

| Gap / fix | Landed as | Departure from the proposal |
|---|---|---|
| 7, option 1b | Enums lower to `type E struct{ Variant interface{ isE() } }`. A unit-only enum gets `MarshalText`/`UnmarshalText`; a payload enum gets externally tagged `MarshalJSON`/`UnmarshalJSON` plus the yaml.v2-style YAML hooks. The codecs go in `goal_enums.go` per package, or are appended to the file in single-file mode. Enum methods are real methods on the box. | The box field is the exported `Variant`, so another package can construct the enum. `Variant` and the codec names are reserved on an enum (`[enum-reserved-method]`), so the variant name is the fixed wire format. `goal ai` and `docs/by-example.md` elide the codecs (`backend.ElideEnumCodecs`); the playground manifest keeps them. |
| 7, option 2 | `[sum-type-encoding]`, Error: a sema half for tagged fields and a typed half at json/yaml calls. | Covers sealed interfaces and `Result`, since enums now decode — including one inside an enum's payload, which the enum's codecs cannot decode either; hence the name. |
| 4 | `goal check --strict`; `[depth-unavailable]` (CLI) and `[depth-import]` (Warning, catalogued). | `goal build --strict` landed too. |
| 3 | Build, run and test run sema on the backend's own enriched facts (`backend.AnalyzePackage` / `EmitAnalyzed`), and block on every AST-stage Error (step 2). `--nocheck` skips the gate; `--strict` also blocks warnings. `Option`/`Result` arms are checked in sema; `_` lowers for them; the default arm names the zero value at the match's own line. | A missing `Option`/`Result` arm lowers to a located panic rather than failing the transpile, so `goal check` reports only the sema error. Run and test now also run the syntax pass. |
| 5a | Positional literals are credited; `SYNTAX.md` corrected. | — |
| A, 2 | `Info.TypeDecls`, `Info.GoalPackages` and `Info.GoalStructs`, keyed with qualifiers. Imports are loaded per (path, alias). | Foreign types come only from goal-authored imports: a plain-Go type stays unknown, hence safe. `GoalStructs` holds goal-level field types, apart from the `.go`-derived `Structs`, so an `Option` field is not misread as `*T`. |
| 1 | The sema half checks `pkg.T{…}` and `...defaults` for goal-authored imports, exported fields only. The typed half covers elided and generic forms through fix B. | — |
| B, 5b | A goal-aware `types.ImporterFrom` transpiles module-local goal siblings, keeping their Info, and pins `build.Default.Dir` to the module root. A cascade backstop drops "missing type in composite literal". | Falls back to a sibling's committed Go when it does not transpile. |
| 6 | R1 `[nil-sum-type]`, R2 (extends `[unsafe-zero]`), R4 `[nil-map-write]`. | R1 and R2 judge enums, not sealed interfaces (§13.1). |
| D | A process-wide cache of `go list` results and of the parsed facts of packages outside the module. | Module-local packages are never cached, so the LSP sees edits. |

Also fixed along the way:

- `...defaults` over an `Option` field emitted `Option[int]{}`; it now emits `nil`. An
  unknown foreign type now gets `*new(T)`, which is valid for any type.
- After a `var` statement the next statement's `/*line*/` directive was stranded on its own
  line, shifting that statement's reported line by one.

### 13.3 Effects to know

- **morse-code.** `goal check ./...` now reports **38 `[unsafe-zero]` errors**, all from
  gap 1: cross-package literals such as `runs.Result{…}`, `runs.Submission{…}` and
  `skills.Definition{…}` that leave exported maps, pointers or interfaces unset. They are
  AST-stage errors, so under step 2 of the gate **`goal build ./...` now fails** there too
  (exit 1) until they are fixed, or built with `--nocheck`. Shipping this as a Warning for
  one release (§3.5) was considered and declined: it stays an Error. With them fixed, its enums need
  no change. Its check time fell from 50.5 s to 38.5 s.
- **The compiler.** Gap 1 surfaced about 80 such literals in its own tree, mostly
  parser-built AST nodes. They now name absent children with an explicit `nil` and set
  `Mode: sema.Mode.ModeNone`. `goal check ./internal` reports no errors and one warning,
  and runs in 2.4 s instead of 5.4 s.
- **`%v` of an enum** prints one more level of braces (`{{3}}` rather than `{3}`).
