# conditions

A fast, zero-allocation, formally verified condition evaluator for Go. **Parse once, evaluate many times.**

```go
expr, _ := conditions.Parse(`{age} > 18 AND {status} == "active"`)
ok, _ := conditions.Evaluate(expr, map[string]interface{}{"age": 25, "status": "active"})
// ok == true
```

- **Zero runtime dependencies** — Go standard library only
- **Zero-allocation evaluation** — `0 B/op, 0 allocs/op` across all evaluation paths
- **Goroutine-safe** — parsed `Expr` ASTs are immutable and safe to share concurrently
- **JSON-native** — traverse nested `map[string]interface{}` and `[]interface{}` directly
- **Formally verified** — machine-checked Lean 4 soundness proofs (`formal/Spec.lean`) + exhaustive differential oracle & Go fuzzing

---

## Install

```bash
go get github.com/zhouzhuojie/conditions
```

---

## Quick Start

```go
package main

import (
	"fmt"
	"github.com/zhouzhuojie/conditions"
)

func main() {
	// Parse once — the AST is immutable and safe to reuse across goroutines
	expr, err := conditions.Parse(`{product.price} > 100 AND {product.in_stock}`)
	if err != nil {
		panic(err)
	}

	// Evaluate many times against flat or nested maps
	data := map[string]interface{}{
		"product": map[string]interface{}{
			"price":    150.00,
			"in_stock": true,
		},
	}

	ok, err := conditions.Evaluate(expr, data)
	fmt.Println(ok, err) // true <nil>
}
```

### Direct JSON Evaluation

Path syntax (`{user.name}`, `{user.tags[0]}`) matches what `json.Unmarshal` produces—no preprocessing required:

```go
var data map[string]interface{}
_ = json.Unmarshal([]byte(`{"user":{"name":"Alice","age":25,"tags":["admin","billing"]}}`), &data)

// Parentheses around CONTAINS are needed when chaining after AND due to parser precedence.
expr, _ := conditions.Parse(
	`{user.name} == "Alice" AND {user.age} > 18 AND ({user.tags} CONTAINS "admin")`,
)

ok, _ := conditions.Evaluate(expr, data) // true
```

---

## Syntax

### Literals

| Type | Examples |
|------|----------|
| Boolean | `true`, `false` |
| Number | `42`, `3.14`, `-100`, `1e-6` |
| String | `"hello"`, `"he said \"hi\""` |
| Regex | `/^5\d\d/`, `/\.json$/` |
| String array | `["a", "b", "c"]` |
| Number array | `[1, 2, 3]` |

### Variables

Variables look up values in the `args` map using `{curly braces}`:

| Style | Syntax | Lookup | Best For |
|---|---|---|---|
| **Simple** | `{status}` | `args["status"]` | Flat maps |
| **Composed keys** | `{user}{name}` | `args["user.name"]` | Flat namespaced maps |
| **Nested path** | `{user.name}`, `{users[0]}`, `{data[0].name}`, `{users[-1]}` | `args["user"]["name"]`, `args["users"][len-1]` | Nested JSON objects & arrays |
| **`@` prefix** | `{@env}{key}`, `{@env.name}` | `args["@env.key"]`, `args["@env"]["name"]` | Env-style keys |
| **Hyphens** | `{my-var}`, `{my-var}{sub-key}` | `args["my-var"]`, `args["my-var.sub-key"]` | Kebab-case keys |

Composed keys and nested paths can be freely mixed in the same expression:

```go
expr, _ := conditions.Parse(`{user}{age} > 18 AND ({user.tags} CONTAINS "admin")`)
```

### Operators

All keyword operators are case-insensitive (`AND`, `and`, `And`).

**Logical:**

| Operator | Description | Example |
|----------|-------------|---------|
| `AND` | Short-circuiting logical AND | `{a} AND {b}` |
| `OR` | Short-circuiting logical OR | `{a} OR {b}` |
| `XOR` | Exclusive OR | `{a} XOR {b}` |
| `NAND` | Not both true | `{a} NAND {b}` |

`AND` and `OR` short-circuit when the LHS determines the result, skipping RHS evaluation (including missing variables):

```go
expr, _ := conditions.Parse(`{enabled} AND {missing_var}`)
ok, err := conditions.Evaluate(expr, map[string]interface{}{"enabled": false})
// ok == false, err == nil
```

**Comparison:** `==`, `!=`, `>`, `>=`, `<`, `<=`

Numbers use epsilon-tolerant equality (default `1e-6`, configurable via `SetDefaultEpsilon` before concurrent evaluation).

**Pattern Matching:** `=~` (matches), `!~` (does not match)

Literal patterns are compiled once at parse time, cached thread-safely, and matched via RE2-equivalent byte-level fast paths for exact/prefix/suffix/contains/anchored-ASCII patterns.

**Membership:** `IN`, `NOT IN`, `CONTAINS`, `NOT CONTAINS`

- Parse-time string arrays (`> 8` items) use an O(1) hash set; small arrays (`<= 8`) use a linear scan.
- Parse-time number arrays (`> 16` items, no `NaN`) use an O(log N) binary search over a pre-sorted copy.
- Runtime slices (`[]string`, `[]int`, `[]float64`, `[]interface{}`, etc.) scan in-place with **0 allocations**.

**Precedence:** `OR`/`XOR` (1) < `AND`/`NAND` (2) < comparisons/membership/regex (3). Use parentheses `(...)` to group explicitly.

---

## Supported Go Types

| Go Type | Treated As |
|---|---|
| `int`, `int8`–`int64`, `uint`, `uint8`–`uint64`, `float32`, `float64`, `json.Number` | Number |
| `string` | String |
| `bool` | Boolean |
| `[]string` | String array |
| `[]int`, `[]int32`, `[]int64`, `[]float32`, `[]float64`, `[]json.Number` | Number array |
| `[]interface{}` | Auto-detected (from `json.Unmarshal`) |

---

## API

```go
// Parse a condition string into an immutable, goroutine-safe AST.
func Parse(condition string) (Expr, error)

// Parse from any io.Reader.
func NewParser(r io.Reader) *Parser
func (p *Parser) Parse() (Expr, error)

// Evaluate a parsed expression against args (0 allocs/op).
func Evaluate(expr Expr, args map[string]interface{}) (bool, error)

// Configure float equality tolerance (default: 1e-6). Call before concurrent Evaluate.
func SetDefaultEpsilon(ep float64)

// Return deduplicated root variable names referenced in an expression.
func Variables(expression Expr) []string

// Traverse the AST in depth-first order.
func Walk(v Visitor, node Node)
func WalkFunc(node Node, fn func(Node))
```

---

## Architecture

The runtime package is organized into 5 lean files with zero external dependencies:

| File | Role |
|---|---|
| `ast.go` | `Token`, `DataType`, AST nodes, `Quote`/`QuoteIdent`, `Walk`/`WalkFunc`, `Variables` |
| `parser.go` | Hand-written byte lexer and recursive-descent parser (with overflow-safe indexing and `maxParenDepth` guard) |
| `evaluator.go` | `Evaluate`, stack-value evaluation, and parse-time `BinaryExpr` specializations |
| `operators.go` | Float epsilon equality & sorted search, regex cache & RE2-equivalent fast matcher, membership & equality operators |
| `resolve.go` | Zero-allocation variable and nested path resolution into stack-allocated `evalVal` |

---

## Performance

Benchmarked on `windows/amd64` (AMD Ryzen 5 7500F, `go test -run='^$' -bench='.' -benchmem -benchtime=500ms ./...`):

| Operation | Time | Memory |
|---|---:|---:|
| Short-circuit (`false AND {foo} > 100`) | ~4 ns/op | 0 B/op, 0 allocs |
| Simple comparison (`{foo} == "hello"`) | ~18 ns/op | 0 B/op, 0 allocs |
| Numeric range (`{foo} > 100 AND {foo} < 200`) | ~19 ns/op | 0 B/op, 0 allocs |
| `CONTAINS` (`[]string` from `args`) | ~18 ns/op | 0 B/op, 0 allocs |
| String `IN` 5-element literal | ~21 ns/op | 0 B/op, 0 allocs |
| String `IN` 10,000-element literal | ~19 ns/op | 0 B/op, 0 allocs |
| Regex match (`{status} =~ /^5\d\d/`) | ~21 ns/op | 0 B/op, 0 allocs |
| Nested path (`{user.name} == "Alice"`) | ~28 ns/op | 0 B/op, 0 allocs |
| `Variables()` extraction | ~93 ns/op | 64 B/op, 1 alloc |
| Full expression `Parse()` | ~480 ns/op | 552 B/op |

**Key optimizations:**
- **Stack-allocated `evalVal` + parse-time specializations** — eliminates heap allocations during `Evaluate` and coalesces `{x} > a AND {x} < b` into a single map lookup
- **Zero-alloc `CONTAINS`/`IN` on runtime slices** — scans `[]string`/`[]int`/`[]interface{}` directly without per-call map or slice allocations
- **RE2-equivalent fast regex matcher** — precompiles regex literals at parse time and uses byte-level matching for exact/prefix/suffix/contains/anchored-ASCII patterns
- **O(log N) numeric `IN`** — pre-sorts large numeric array literals (`> 16` items)
- **Hand-written byte lexer** — replaces `text/scanner` and `json.Unmarshal` array parsing

---

## Formal Verification & Testing

Existing behavior tests serve as the specification, reinforced by three verification layers:

1. **Lean 4 Machine-Checked Proofs** (`formal/Spec.lean`, zero `sorry`, no external deps):
   - `fastEval_eq_refEval`: proves exact equivalence (boolean results and error outcomes) of the optimized evaluator (constant short-circuits, variable range coalescing, var-literal fast paths) against the reference AST-reducing evaluator.
   - Proves short-circuit error suppression, operator duality/symmetry, boolean algebra laws, linear membership equivalence, and negative-index bounds safety.
   ```bash
   lean formal/Spec.lean
   ```
2. **Bounded Exhaustive Differential & Structural Tests** (`formal_verify_test.go`):
   - Exhaustively compares `Evaluate` against a reference AST-reducing oracle across all operators, Go/JSON types, slices, paths, and error states.
   - Compares `Parse` against the original `text/scanner` reference parser (`TestFormalParserDifferential`, `FuzzParserDifferential`).
   - Verifies `compileFastRegex` against Go `regexp` (RE2) and `float64InSorted` against linear scan.
   - **98.0% statement coverage** under `go test -cover ./...`.
3. **Native Go Fuzzing** (`formal_verify_test.go`):
   ```bash
   go test -fuzz=FuzzParseNoPanic -fuzztime=10s ./...
   go test -fuzz=FuzzParserDifferential -fuzztime=10s ./...
   go test -fuzz=FuzzFastRegexEquivalence -fuzztime=10s ./...
   go test -fuzz=FuzzArrayLiteralParse -fuzztime=10s ./...
   go test -fuzz=FuzzEvalStructured -fuzztime=10s ./...
   ```

---

## Credit

Forked from [oleksandr/conditions](https://github.com/oleksandr/conditions).

Key additions and differences:
- Variable syntax `{foo}`, composed flat keys `{user}{name}`, and nested JSON paths `{user.name}`, `{users[0]}`, `{users[-1]}`
- `CONTAINS` / `NOT CONTAINS` operators and short-circuiting `AND` / `OR`
- Epsilon-tolerant float equality (`SetDefaultEpsilon`), `uint` and `json.Number` support
- Zero-allocation stack-value evaluator, parse-time specializations, fast byte lexer, and RE2-equivalent regex fast paths
- Machine-checked Lean 4 proofs (`formal/Spec.lean`), exhaustive differential equivalence suite, and Go fuzz targets
