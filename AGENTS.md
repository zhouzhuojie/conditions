# Repository Guidelines

## Project Overview

Go library **`github.com/zhouzhuojie/conditions`**: **parse once, evaluate many** — boolean DSL → immutable `Expr` AST, then zero-allocation `Evaluate(expr, map[string]interface{})`. JSON/FBP-friendly; stdlib-only at runtime (`testify` tests only). No `main` or CLI.

- Docs: `README.md` · CI: `.github/workflows/ci.yml` (branch `master`)
- Formal spec: `formal/Spec.lean` (Lean 4, zero external deps)

## Architecture & Data Flow

**Single package `conditions` at repo root** — 5 production `.go` files (no `src/`, `internal/`, `cmd/`):

- `ast.go` — `Token`, `DataType`, AST nodes, `Quote`/`QuoteIdent`, `Walk`/`WalkFunc`, `Variables`
- `parser.go` — hand-written byte lexer & recursive-descent parser
- `evaluator.go` — `Evaluate`, stack-value evaluation, and parse-time `compileBinary` specializations
- `operators.go` — float epsilon equality & sorted binary search, `regexCache` & RE2-equivalent `fastRegex`, membership/equality operators
- `resolve.go` — stack-allocated `evalVal`, `resolveVar*`, `resolvePath*`, `toFloat64Fast`

**Public API:** `Parse`, `NewParser`, `Evaluate`, `Variables`, `Walk`/`WalkFunc`, `SetDefaultEpsilon` (before concurrent eval), `Quote`/`QuoteIdent`, `InspectDataType`.

**Variables in expressions:** `{key}` flat; `{a.b}` / `{users[0]}` nested (`resolve.go`); `{foo}{bar}` → `foo.bar`. Parsed AST is immutable and goroutine-safe; set epsilon early if needed.

## Development Commands

```bash
go test -v -race -cover ./...   # CI
go test ./...
go fmt ./...
golangci-lint run ./...         # CI lint
go test -bench=. -benchmem ./...
lean formal/Spec.lean           # Machine-checked Lean 4 proofs
```

Go **1.24** (`go.mod`). Format with `go fmt`; no Makefile/npm/Docker.

## Code Conventions & Patterns

- Errors via `(T, error)`; no panics on user data.
- `AND`/`OR` short-circuit in `evaluator.go`; parse-time specializations in `compileBinary` must remain strictly equivalent to `evalBinarySlow`.
- Zero-allocation evaluation via stack-allocated `evalVal`; runtime slices are scanned in-place without building temporary maps/slices.
- Syntax/precedence changes: `parser.go`, `ast.go`, `operators.go` + tests.
- Binding/coercion changes: `resolve.go` + `evaluator_test.go` / `resolve_test.go` / `formal_verify_test.go`.
- Table-driven tests; README examples in `TestReadme*` (`evaluator_test.go`); structural tests in `structural_test.go`; differential equivalence & fuzz targets in `formal_verify_test.go`.

## Testing & QA

Colocated `*_test.go`; benchmarks in `parser_bench_test.go`. CI: race + cover + golangci-lint. Extend table tests, differential equivalence tests, and Lean 4 proofs when evaluator semantics or optimizations change.
