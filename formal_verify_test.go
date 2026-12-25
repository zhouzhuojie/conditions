package conditions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"text/scanner"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ============================================================================
// Reference Specification Oracle (exact original AST-reducing evaluator)
// ============================================================================

func refEvaluate(expr Expr, args map[string]interface{}) (bool, error) {
	if expr == nil {
		return false, fmt.Errorf("provided expression is nil")
	}
	res, err := refEvalNode(expr, args)
	if err != nil {
		return false, err
	}
	b, ok := res.(*BooleanLiteral)
	if !ok {
		return false, fmt.Errorf("unexpected result of root: %#v", res)
	}
	return b.Val, nil
}

func refEvalNode(expr Expr, args map[string]interface{}) (Expr, error) {
	switch n := expr.(type) {
	case *ParenExpr:
		return refEvalNode(n.Expr, args)
	case *VarRef:
		v, ok := args[n.Val]
		if !ok {
			return falseExpr, fmt.Errorf("argument: %v not found", n.Val)
		}
		if v == nil {
			return falseExpr, fmt.Errorf("unsupported argument nil type for %s", n.Val)
		}
		return refValueToExpr(v)
	case *PathRef:
		v, err := resolvePathRaw(n, args)
		if err != nil {
			return falseExpr, err
		}
		return refValueToExpr(v)
	case *BinaryExpr:
		if n.Op == AND {
			lv, err := refEvalNode(n.LHS, args)
			if err != nil {
				return falseExpr, err
			}
			lb, err := getBoolean(lv)
			if err != nil {
				return nil, err
			}
			if !lb {
				return falseExpr, nil
			}
			rv, err := refEvalNode(n.RHS, args)
			if err != nil {
				return falseExpr, err
			}
			rb, err := getBoolean(rv)
			if err != nil {
				return nil, err
			}
			return boolExpr(rb), nil
		}
		if n.Op == OR {
			lv, err := refEvalNode(n.LHS, args)
			if err != nil {
				return falseExpr, err
			}
			lb, err := getBoolean(lv)
			if err != nil {
				return nil, err
			}
			if lb {
				return trueExpr, nil
			}
			rv, err := refEvalNode(n.RHS, args)
			if err != nil {
				return falseExpr, err
			}
			rb, err := getBoolean(rv)
			if err != nil {
				return nil, err
			}
			return boolExpr(rb), nil
		}
		lv, err := refEvalNode(n.LHS, args)
		if err != nil {
			return falseExpr, err
		}
		rv, err := refEvalNode(n.RHS, args)
		if err != nil {
			return falseExpr, err
		}
		return applyOperator(n.Op, lv, rv)
	default:
		return expr, nil
	}
}

func refValueToExpr(val interface{}) (Expr, error) {
	if val == nil {
		return falseExpr, fmt.Errorf("unsupported nil type")
	}
	switch v := val.(type) {
	case int:
		return &NumberLiteral{Val: float64(v)}, nil
	case int8:
		return &NumberLiteral{Val: float64(v)}, nil
	case int16:
		return &NumberLiteral{Val: float64(v)}, nil
	case int32:
		return &NumberLiteral{Val: float64(v)}, nil
	case int64:
		return &NumberLiteral{Val: float64(v)}, nil
	case uint:
		return &NumberLiteral{Val: float64(v)}, nil
	case uint8:
		return &NumberLiteral{Val: float64(v)}, nil
	case uint16:
		return &NumberLiteral{Val: float64(v)}, nil
	case uint32:
		return &NumberLiteral{Val: float64(v)}, nil
	case uint64:
		return &NumberLiteral{Val: float64(v)}, nil
	case float32:
		return &NumberLiteral{Val: float64(v)}, nil
	case float64:
		return &NumberLiteral{Val: v}, nil
	case string:
		return &StringLiteral{Val: v}, nil
	case bool:
		return boolExpr(v), nil
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return falseExpr, fmt.Errorf("unsupported JSON Number %v: %s", val, err)
		}
		return &NumberLiteral{Val: f}, nil
	case []string:
		return NewSliceStringLiteral(v), nil
	case []float64:
		return NewSliceNumberLiteral(v), nil
	case []int:
		return NewSliceNumberLiteral(toFloat64Slice(v)), nil
	case []int32:
		return NewSliceNumberLiteral(toFloat64Slice(v)), nil
	case []int64:
		return NewSliceNumberLiteral(toFloat64Slice(v)), nil
	case []float32:
		return NewSliceNumberLiteral(toFloat64Slice(v)), nil
	case []json.Number:
		return convertJSONNumberSlice(v)
	case []interface{}:
		return convertInterfaceSlice(v)
	}
	return falseExpr, fmt.Errorf("unsupported type: %T", val)
}

func assertEvalEquivalence(t *testing.T, cond string, args map[string]interface{}) {
	t.Helper()
	expr, err := Parse(cond)
	require.NoError(t, err, "parse failed for %q", cond)

	fastRes, fastErr := Evaluate(expr, args)
	refRes, refErr := refEvaluate(expr, args)

	assert.Equal(t, refErr != nil, fastErr != nil,
		"error status mismatch for %q with args=%#v: fast=(%v, %v) ref=(%v, %v)",
		cond, args, fastRes, fastErr, refRes, refErr)
	if refErr == nil && fastErr == nil {
		assert.Equal(t, refRes, fastRes,
			"boolean result mismatch for %q with args=%#v", cond, args)
	}
}

// ============================================================================
// 1. Bounded Exhaustive Differential Equivalence (FastEval ≡ RefEval)
// ============================================================================

func TestFormalExhaustiveEvalEquivalence(t *testing.T) {
	// Representative domain covering every Go type, edge case, and error condition.
	values := []interface{}{
		nil,
		true,
		false,
		int(0), int(10), int(150), int(-5),
		int8(10), int16(10), int32(10), int64(10),
		uint(10), uint8(10), uint16(10), uint32(10), uint64(10),
		float32(10.0), float64(10.0), float64(10.0000001), float64(150.0),
		math.NaN(), math.Inf(1), math.Inf(-1),
		json.Number("10"), json.Number("150"), json.Number("not_a_num"),
		"", "hello", "500", "404", "gamma", "item_20",
		[]string{}, []string{"a", "hello", "c"},
		[]float64{1, 10, 150},
		[]int{1, 10, 150},
		[]int32{1, 10},
		[]int64{1, 10},
		[]float32{1, 10},
		[]json.Number{"1", "10"},
		[]json.Number{"10", "bad"},
		[]interface{}{},
		[]interface{}{"a", "hello"},
		[]interface{}{"hello", 123},
		[]interface{}{1.0, 10.0},
		[]interface{}{10.0, "bad"},
		[]interface{}{json.Number("10"), json.Number("20")},
		[]interface{}{json.Number("10"), "bad"},
		[]interface{}{json.Number("10"), json.Number("bad")},
		[]interface{}{true, false},
		struct{}{},
	}

	expressions := []string{
		`{x}`,
		`{x} == "hello"`,
		`{x} != "hello"`,
		`{x} == 10`,
		`{x} != 10`,
		`{x} == true`,
		`{x} != true`,
		`{x} > 10`,
		`{x} >= 10`,
		`{x} < 10`,
		`{x} <= 10`,
		`{x} > 100 AND {x} < 200`,
		`{x} >= 10 AND {x} <= 150`,
		`{x} < 100 AND {x} > 200`,
		`{x} IN ["alpha", "beta", "gamma"]`,
		`{x} NOT IN ["alpha", "beta", "gamma"]`,
		`{x} IN ["item_0","item_1","item_2","item_3","item_4","item_5","item_6","item_7","item_8","item_9","item_10","item_20"]`,
		`{x} NOT IN ["item_0","item_1","item_2","item_3","item_4","item_5","item_6","item_7","item_8","item_9","item_10","item_20"]`,
		`{x} IN [1, 2, 3, 10, 150]`,
		`{x} NOT IN [1, 2, 3, 10, 150]`,
		`{x} IN [1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,150]`,
		`{x} NOT IN [1,2,3,4,5,6,7,8,9,10,11,12,13,14,15,16,17,18,19,20,150]`,
		`{x} CONTAINS "hello"`,
		`{x} NOT CONTAINS "hello"`,
		`{x} CONTAINS 10`,
		`{x} NOT CONTAINS 10`,
		`{x} =~ /^5\d\d/`,
		`{x} !~ /^5\d\d/`,
		`{x} =~ /^5\d\d$/`,
		`{x} =~ /hello/`,
		`{x} =~ /^hel/`,
		`{x} =~ /llo$/`,
		`{x} =~ /^hello$/`,
		`{x} =~ /(500|404)/`,
		`false AND {x} > 10`,
		`true OR {x} > 10`,
		`({x} == true) XOR false`,
		`({x} == true) NAND true`,
	}

	// Test missing key environment
	for _, cond := range expressions {
		assertEvalEquivalence(t, cond, map[string]interface{}{})
	}

	// Exhaustive product: every expression × every value in domain
	for _, cond := range expressions {
		for _, v := range values {
			assertEvalEquivalence(t, cond, map[string]interface{}{"x": v})
		}
	}

	// Exhaustive path expressions
	pathExprs := []string{
		`{p.k} == "hello"`,
		`{p.k} != "hello"`,
		`{p.k} == 10`,
		`{p.k} != 10`,
		`{p.k} > 10`,
		`{p.k} >= 10`,
		`{p.k} < 10`,
		`{p.k} <= 10`,
		`{p.k}`,
		`{a[0]} == 10`,
		`{a[-1]} == 10`,
		`{a[0].k} == "hello"`,
	}
	for _, cond := range pathExprs {
		for _, v := range values {
			assertEvalEquivalence(t, cond, map[string]interface{}{
				"p": map[string]interface{}{"k": v},
				"a": []interface{}{map[string]interface{}{"k": v}, v},
			})
			assertEvalEquivalence(t, cond, map[string]interface{}{
				"p": v,
				"a": []interface{}{v},
			})
		}
	}
}

// ============================================================================
// 2. Fast Regex Matcher ≡ Go RE2 Formal Equivalence
// ============================================================================

func TestFormalFastRegexEquivalence(t *testing.T) {
	patterns := []string{
		``,
		`foo`,
		`^foo`,
		`foo$`,
		`^foo$`,
		`^5\d\d`,
		`^5\d\d$`,
		`^\d\d\d\d-\d\d-\d\d$`,
		`\.json$`,
		`^a\.b$`,
		`a\$b`,
		`a\\b`,
		`^a\\$`,
		`^5\d\d\d`,
		`^\d`,
		`^\d$`,
		`^A`,
		`^https://`,
		`\.com$`,
		`\d+`,
		`[0-9]+`,
		`(foo|bar)`,
		`^foo.*bar$`,
		`(?i)foo`,
		`^café$`,
		`^café\d$`,
	}

	inputs := []string{
		"",
		"foo",
		"foobar",
		"barfoo",
		"barfoobar",
		"foo\nbar",
		"bar\nfoo",
		"500",
		"5000",
		"50",
		"50a",
		"400",
		"x500",
		"500\n",
		"\n500",
		"2026-12-25",
		"2026-12-25x",
		"file.json",
		"filexjson",
		"file.json\n",
		"a.b",
		"axb",
		"a$b",
		`a\b`,
		`a\`,
		"A",
		"Active",
		"active",
		"https://example.com",
		"http://example.com",
		"0",
		"9",
		"00",
		"/",
		"café",
		"café5",
		"café\u0660", // Arabic-Indic digit (must NOT match RE2 \d)
		"5\u0660\u0660",
	}

	for _, pat := range patterns {
		fr, err := compileFastRegex(pat)
		require.NoError(t, err, "compileFastRegex(%q)", pat)
		re := regexp.MustCompile(pat)

		for _, s := range inputs {
			got := fr.matchString(s)
			want := re.MatchString(s)
			assert.Equal(t, want, got, "fastRegex mismatch for pattern=%q input=%q (kind=%d)", pat, s, fr.kind)
		}
	}
}

// ============================================================================
// 3. Sorted Numeric Binary-Search ≡ Linear Scan Equivalence
// ============================================================================

func TestFormalSortedNumSliceEquivalence(t *testing.T) {
	defer SetDefaultEpsilon(1e-6)

	linearIn := func(n float64, sl []float64) bool {
		for _, e := range sl {
			if float64Equal(n, e) {
				return true
			}
		}
		return false
	}

	epsilons := []float64{1e-6, 1e-3, 1e-9, 0, -1e-6}
	rng := rand.New(rand.NewSource(42))

	for _, eps := range epsilons {
		SetDefaultEpsilon(eps)

		// Build a 100-element slice with negatives, zero, duplicates, large values, ±Inf
		vals := make([]float64, 0, 100)
		vals = append(vals, -1e9, -100, -1, -1e-7, 0, 0, 1e-7, 0.1, 1, 1, 42, 1e6, math.Inf(-1), math.Inf(1))
		for len(vals) < 100 {
			vals = append(vals, (rng.Float64()-0.5)*200)
		}
		snl := NewSliceNumberLiteral(vals)
		require.NotNil(t, snl.sorted)

		// Probe exact values, near-epsilon boundaries, misses, NaN, ±Inf
		probes := []float64{math.NaN(), math.Inf(1), math.Inf(-1), 0, math.Copysign(0, -1), 1e-20, -1e-20, 999999}
		absEps := math.Abs(eps)
		if absEps == 0 {
			absEps = 1e-6
		}
		for _, v := range vals {
			if !math.IsInf(v, 0) {
				probes = append(probes, v, v+absEps*0.5, v-absEps*0.5, v+absEps*1.5, v-absEps*1.5)
			}
		}

		for _, p := range probes {
			got := float64InSorted(p, snl.sorted)
			want := linearIn(p, vals)
			assert.Equal(t, want, got, "sorted vs linear mismatch for eps=%g probe=%g", eps, p)
		}
	}
}

// ============================================================================
// 4. Algebraic & Semantic Laws
// ============================================================================

func TestFormalAlgebraicLaws(t *testing.T) {
	// Boolean algebra truth-table exhaustion for all 2^3 = 8 assignments.
	for _, a := range []bool{false, true} {
		for _, b := range []bool{false, true} {
			for _, c := range []bool{false, true} {
				env := map[string]interface{}{"a": a, "b": b, "c": c}

				eval := func(s string) bool {
					expr, err := Parse(s)
					require.NoError(t, err)
					res, err := Evaluate(expr, env)
					require.NoError(t, err)
					return res
				}

				// Commutativity
				assert.Equal(t, eval("{a} AND {b}"), eval("{b} AND {a}"))
				assert.Equal(t, eval("{a} OR {b}"), eval("{b} OR {a}"))
				assert.Equal(t, eval("{a} XOR {b}"), eval("{b} XOR {a}"))
				assert.Equal(t, eval("{a} NAND {b}"), eval("{b} NAND {a}"))

				// Idempotence
				assert.Equal(t, a, eval("{a} AND {a}"))
				assert.Equal(t, a, eval("{a} OR {a}"))

				// Associativity
				assert.Equal(t, eval("({a} AND {b}) AND {c}"), eval("{a} AND ({b} AND {c})"))
				assert.Equal(t, eval("({a} OR {b}) OR {c}"), eval("{a} OR ({b} OR {c})"))
				assert.Equal(t, eval("({a} XOR {b}) XOR {c}"), eval("{a} XOR ({b} XOR {c})"))

				// Distributivity
				assert.Equal(t, eval("{a} AND ({b} OR {c})"), eval("({a} AND {b}) OR ({a} AND {c})"))

				// NAND / XOR definitions
				assert.Equal(t, !a || !b, eval("{a} NAND {b}"))
				assert.Equal(t, a != b, eval("{a} XOR {b}"))
			}
		}
	}

	// Operator duality laws
	dualityCases := []struct {
		pos  string
		neg  string
		args map[string]interface{}
	}{
		{`{x} == "a"`, `{x} != "a"`, map[string]interface{}{"x": "a"}},
		{`{x} == "a"`, `{x} != "a"`, map[string]interface{}{"x": "b"}},
		{`{x} == 42`, `{x} != 42`, map[string]interface{}{"x": 42}},
		{`{x} == 42`, `{x} != 42`, map[string]interface{}{"x": 43}},
		{`{x} IN ["a", "b"]`, `{x} NOT IN ["a", "b"]`, map[string]interface{}{"x": "a"}},
		{`{x} IN ["a", "b"]`, `{x} NOT IN ["a", "b"]`, map[string]interface{}{"x": "c"}},
		{`{x} IN [1, 2, 3]`, `{x} NOT IN [1, 2, 3]`, map[string]interface{}{"x": 2}},
		{`{x} CONTAINS "a"`, `{x} NOT CONTAINS "a"`, map[string]interface{}{"x": []string{"a", "b"}}},
		{`{x} CONTAINS "z"`, `{x} NOT CONTAINS "z"`, map[string]interface{}{"x": []string{"a", "b"}}},
		{`{x} =~ /^5\d\d/`, `{x} !~ /^5\d\d/`, map[string]interface{}{"x": "500"}},
		{`{x} =~ /^5\d\d/`, `{x} !~ /^5\d\d/`, map[string]interface{}{"x": "200"}},
	}
	for _, tc := range dualityCases {
		e1, err := Parse(tc.pos)
		require.NoError(t, err)
		e2, err := Parse(tc.neg)
		require.NoError(t, err)
		r1, err1 := Evaluate(e1, tc.args)
		r2, err2 := Evaluate(e2, tc.args)
		require.NoError(t, err1)
		require.NoError(t, err2)
		assert.Equal(t, !r1, r2, "duality violated for %q vs %q", tc.pos, tc.neg)
	}

	// CONTAINS / IN symmetry: ({s} CONTAINS {x}) == ({x} IN {s})
	symArgs := []map[string]interface{}{
		{"s": []string{"a", "b"}, "x": "a"},
		{"s": []string{"a", "b"}, "x": "z"},
		{"s": []int{1, 2, 3}, "x": 2},
		{"s": []int{1, 2, 3}, "x": 9},
	}
	eContains, _ := Parse(`{s} CONTAINS {x}`)
	eIn, _ := Parse(`{x} IN {s}`)
	for _, a := range symArgs {
		r1, err1 := Evaluate(eContains, a)
		r2, err2 := Evaluate(eIn, a)
		require.NoError(t, err1)
		require.NoError(t, err2)
		assert.Equal(t, r1, r2)
	}
}

// ============================================================================
// 5. Concurrent Immutability & Race-Free Safety
// ============================================================================

func TestFormalConcurrentEvaluateSafety(t *testing.T) {
	expr, err := Parse(`({age} > 18 AND {age} < 65) AND ({status} =~ /^active/) AND ({role} IN ["admin","user"]) AND ({tags} CONTAINS "vip")`)
	require.NoError(t, err)

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				age := 15 + (id+i)%60
				args := map[string]interface{}{
					"age":    age,
					"status": "active_ok",
					"role":   "admin",
					"tags":   []string{"basic", "vip"},
				}
				got, err := Evaluate(expr, args)
				assert.NoError(t, err)
				assert.Equal(t, age > 18 && age < 65, got)
			}
		}(g)
	}
	wg.Wait()
}

// ============================================================================
// 6. Native Go Fuzz Targets (No-Panic + Equivalence)
// ============================================================================

func FuzzParseNoPanic(f *testing.F) {
	seeds := []string{
		"",
		"true",
		`{a} == "hello"`,
		`{a.b[0].c} > -10.5e2`,
		`{@env}{key} IN ["a", "b", "c"]`,
		`{x} =~ /^5\d\d/`,
		`{foo} in [1, 2, 3]`,
		`({a} AND {b}) OR {c}`,
		`{foo`,
		`[1, "a"`,
		`"unterminated`,
		`/unterminated`,
		`{a[`,
		`{a[]}`,
		`{a[-]}`,
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		expr, err := Parse(input)
		if err != nil {
			return
		}
		// Valid parsed AST must never panic on String, Variables, Walk, or Evaluate.
		_ = expr.String()
		_ = Variables(expr)
		WalkFunc(expr, func(Node) {})
		fastRes, fastErr := Evaluate(expr, map[string]interface{}{"a": 1, "b": "x", "c": true})
		refRes, refErr := refEvaluate(expr, map[string]interface{}{"a": 1, "b": "x", "c": true})
		if (fastErr != nil) != (refErr != nil) {
			t.Fatalf("error mismatch for %q: fast=(%v,%v) ref=(%v,%v)", input, fastRes, fastErr, refRes, refErr)
		}
		if fastErr == nil && fastRes != refRes {
			t.Fatalf("result mismatch for %q: fast=%v ref=%v", input, fastRes, refRes)
		}
	})
}

// FuzzFastRegexEquivalence fuzzes arbitrary (pattern, input) pairs to verify
// that compileFastRegex always agrees 100% with Go's standard regexp (RE2).
func FuzzFastRegexEquivalence(f *testing.F) {
	f.Add(`^5\d\d`, "500")
	f.Add(`^5\d\d$`, "500\n")
	f.Add(`\.json$`, "a.json")
	f.Add(`^$`, "")
	f.Add(`a\\$`, `a\`)
	f.Add(`a\$`, "a$")
	f.Add(`^café\d$`, "café5")
	f.Add(`foo`, "barfoobar")

	f.Fuzz(func(t *testing.T, pattern, input string) {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return
		}
		fr, err := compileFastRegex(pattern)
		if err != nil {
			t.Fatalf("compileFastRegex(%q) failed when regexp.Compile succeeded: %v", pattern, err)
		}
		got := fr.matchString(input)
		want := re.MatchString(input)
		if got != want {
			t.Fatalf("fastRegex(%q).matchString(%q) = %v, want %v (kind=%d)", pattern, input, got, want, fr.kind)
		}
	})
}

// FuzzArrayLiteralParse fuzzes array literal parsing inside IN expressions to
// catch escape, number, separator, or overflow edge cases.
func FuzzArrayLiteralParse(f *testing.F) {
	f.Add(`["a", "b", "c"]`, "b")
	f.Add(`["a\"b", "c\\d"]`, `a"b`)
	f.Add(`[1, -2.5, 3e2]`, "1")
	f.Add(`[]`, "")
	f.Add(`["unterminated`, "")

	f.Fuzz(func(t *testing.T, arrLit, probe string) {
		cond := "{x} IN " + arrLit
		expr, err := Parse(cond)
		if err != nil {
			return
		}
		for _, val := range []interface{}{probe, 1.0, -2.5, 0, true, nil} {
			args := map[string]interface{}{"x": val}
			fastRes, fastErr := Evaluate(expr, args)
			refRes, refErr := refEvaluate(expr, args)
			if (fastErr != nil) != (refErr != nil) {
				t.Fatalf("error mismatch for %q val=%#v: fast=(%v,%v) ref=(%v,%v)", cond, val, fastRes, fastErr, refRes, refErr)
			}
			if fastErr == nil && fastRes != refRes {
				t.Fatalf("result mismatch for %q val=%#v: fast=%v ref=%v", cond, val, fastRes, refRes)
			}
		}
	})
}

// FuzzEvalStructured generates structured expressions and arguments from fuzz
// inputs and verifies Evaluate ≡ refEvaluate across all combinations.
func FuzzEvalStructured(f *testing.F) {
	f.Add(uint8(0), uint8(1), 10.0, "hello", true)
	f.Add(uint8(5), uint8(2), -5.5, "500", false)
	f.Add(uint8(9), uint8(0), 150.0, "gamma", true)

	exprPool := []string{
		`{x} == 10`,
		`{x} != 10`,
		`{x} > 0 AND {x} < 100`,
		`{x} >= -10 AND {x} <= 10`,
		`{x} == "hello"`,
		`{x} != "hello"`,
		`{x} IN ["alpha", "gamma", "hello"]`,
		`{x} NOT IN ["alpha", "gamma", "hello"]`,
		`{x} IN [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 150]`,
		`{x} CONTAINS "hello"`,
		`{x} =~ /^5\d\d/`,
		`{x} !~ /^5\d\d$/`,
		`{p.x} == 10`,
		`{p.x} > 0`,
		`{p.x} == "hello"`,
		`({x} == true) XOR {b}`,
	}

	f.Fuzz(func(t *testing.T, exprIdx, valKindSel uint8, num float64, str string, flag bool) {
		cond := exprPool[int(exprIdx)%len(exprPool)]
		expr, err := Parse(cond)
		if err != nil {
			t.Fatalf("unexpected parse error for %q: %v", cond, err)
		}

		var xVal interface{}
		switch valKindSel % 7 {
		case 0:
			xVal = num
		case 1:
			xVal = str
		case 2:
			xVal = flag
		case 3:
			xVal = []string{str, "hello"}
		case 4:
			xVal = []float64{num, 10}
		case 5:
			xVal = nil
		case 6:
			xVal = []interface{}{str, "other"}
		}

		args := map[string]interface{}{
			"x": xVal,
			"b": flag,
			"p": map[string]interface{}{"x": xVal},
		}
		fastRes, fastErr := Evaluate(expr, args)
		refRes, refErr := refEvaluate(expr, args)
		if (fastErr != nil) != (refErr != nil) {
			t.Fatalf("error mismatch for %q args=%#v: fast=(%v,%v) ref=(%v,%v)", cond, args, fastRes, fastErr, refRes, refErr)
		}
		if fastErr == nil && fastRes != refRes {
			t.Fatalf("result mismatch for %q args=%#v: fast=%v ref=%v", cond, args, fastRes, refRes)
		}
	})
}

// ============================================================================
// 7. Reference text/scanner Parser Oracle & Differential Parser Verification
// ============================================================================

type refScannerParser struct {
	s   scanner.Scanner
	buf struct {
		tok rune
		tt  string
		n   int
	}
	pathBuf []PathStep
}

func refParse(cond string) (Expr, error) {
	p := &refScannerParser{}
	p.s.Init(strings.NewReader(cond))
	p.s.Mode = scanner.ScanIdents | scanner.ScanFloats | scanner.ScanStrings
	p.s.Error = func(*scanner.Scanner, string) {}
	return p.parseExpr()
}

func (p *refScannerParser) scan() (rune, string) {
	if p.buf.n != 0 {
		p.buf.n = 0
	} else {
		p.buf.tok, p.buf.tt = p.s.Scan(), p.s.TokenText()
	}
	return p.buf.tok, p.buf.tt
}

func (p *refScannerParser) unscan() { p.buf.n = 1 }

func (p *refScannerParser) scanWithMapping() (Token, string) {
	t, tt := p.scan()
	var tok Token
	switch t {
	case scanner.EOF:
		tok = EOF
	case '(':
		tok = LPAREN
	case ')':
		tok = RPAREN
	case '-':
		t, tt = p.scan()
		if t == scanner.Float || t == scanner.Int {
			tok, tt = NUMBER, "-"+tt
		} else {
			tok = ILLEGAL
		}
	case scanner.Float, scanner.Int:
		tok = NUMBER
	case '{':
		name, segs, err := p.scanArg()
		if err != nil {
			tok = ILLEGAL
		} else if len(segs) > 0 {
			tok, tt, p.pathBuf = PATH, name, segs
		} else {
			tok, tt = IDENT, name
		}
	case '[':
		var b strings.Builder
		ok := false
		for i := 0; i < maxArrayLen; i++ {
			ct, ctTxt := p.scan()
			if ct == scanner.EOF {
				break
			}
			if ct == ']' {
				ok = true
				break
			}
			b.WriteString(ctTxt)
		}
		if ok {
			tok, tt = ARRAY, b.String()
		} else {
			tok = ILLEGAL
		}
	case '!':
		t, tt = p.scan()
		switch t {
		case '=':
			tok, tt = NEQ, "!="
		case '~':
			tok, tt = NEREG, "!~"
		default:
			tok = ILLEGAL
		}
	case '>':
		if t, _ = p.scan(); t == '=' {
			tok, tt = GTE, ">="
		} else {
			tok, tt = GT, ">"
			p.unscan()
		}
	case '<':
		if t, _ = p.scan(); t == '=' {
			tok, tt = LTE, "<="
		} else {
			tok, tt = LT, "<"
			p.unscan()
		}
	case '=':
		t, tt = p.scan()
		switch t {
		case '=':
			tok, tt = EQ, "=="
		case '~':
			tok, tt = EREG, "=~"
		default:
			tok = ILLEGAL
		}
	case '/':
		var b strings.Builder
		b.WriteByte('/')
		for {
			ct, ctTxt := p.scan()
			if ct == scanner.EOF {
				return ILLEGAL, ""
			}
			b.WriteString(ctTxt)
			if ct == '/' {
				tok = STRING
				break
			}
		}
		tt = b.String()
	case scanner.String:
		tok = STRING
	case scanner.Ident:
		switch strings.ToUpper(tt) {
		case "AND":
			tok = AND
		case "OR":
			tok = OR
		case "XOR":
			tok = XOR
		case "NAND":
			tok = NAND
		case "IN":
			tok = IN
		case "NOT":
			_, tmp := p.scan()
			switch strings.ToUpper(tmp) {
			case "IN":
				tok, tt = NOTIN, "NOT IN"
			case "CONTAINS":
				tok, tt = NOTCONTAINS, "NOT CONTAINS"
			default:
				p.unscan()
				tok = ILLEGAL
			}
		case "TRUE":
			tok = TRUE
		case "FALSE":
			tok = FALSE
		case "CONTAINS":
			tok = CONTAINS
		default:
			tok = ILLEGAL
		}
	}
	return tok, tt
}

func (p *refScannerParser) parseExpr() (Expr, error) {
	expr, err := p.parseUnaryExpr()
	if err != nil {
		return nil, err
	}
	for {
		op, tx := p.scanWithMapping()
		if op == ILLEGAL {
			return nil, fmt.Errorf("ILLEGAL %s", tx)
		}
		if !op.isOperator() {
			p.unscan()
			return expr, nil
		}
		rhs, err := p.parseUnaryExpr()
		if err != nil {
			return nil, err
		}
		if lhs, ok := expr.(*BinaryExpr); ok && lhs.Op.Precedence() <= op.Precedence() {
			expr = &BinaryExpr{LHS: lhs.LHS, RHS: &BinaryExpr{LHS: lhs.RHS, RHS: rhs, Op: op}, Op: lhs.Op}
		} else {
			expr = &BinaryExpr{LHS: expr, RHS: rhs, Op: op}
		}
	}
}

func (p *refScannerParser) parseUnaryExpr() (Expr, error) {
	tok, lit := p.scanWithMapping()
	if tok == LPAREN {
		expr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if tok, _ := p.scanWithMapping(); tok != RPAREN {
			return nil, fmt.Errorf("missing )")
		}
		return &ParenExpr{Expr: expr}, nil
	}
	switch tok {
	case IDENT:
		return &VarRef{Val: lit}, nil
	case PATH:
		ref := &PathRef{Root: lit, Steps: p.pathBuf}
		p.pathBuf = nil
		return ref, nil
	case STRING:
		if len(lit) < 2 {
			return nil, fmt.Errorf("invalid string literal: %s", lit)
		}
		if lit[0] == '"' && lit[len(lit)-1] == '"' {
			if unquoted, err := strconv.Unquote(lit); err == nil {
				return &StringLiteral{Val: unquoted}, nil
			}
			return &StringLiteral{Val: lit[1 : len(lit)-1]}, nil
		}
		return &StringLiteral{Val: lit[1 : len(lit)-1]}, nil
	case NUMBER:
		v, err := strconv.ParseFloat(lit, 64)
		if err != nil {
			return nil, err
		}
		return &NumberLiteral{Val: v}, nil
	case TRUE, FALSE:
		return &BooleanLiteral{Val: tok == TRUE}, nil
	case ARRAY:
		var raw []interface{}
		if err := json.Unmarshal([]byte("["+lit+"]"), &raw); err != nil {
			return nil, err
		}
		if len(raw) == 0 {
			return nil, fmt.Errorf("empty slice")
		}
		switch raw[0].(type) {
		case string:
			vals := make([]string, 0, len(raw))
			for _, v := range raw {
				s, ok := v.(string)
				if !ok {
					return nil, fmt.Errorf("mixed")
				}
				vals = append(vals, s)
			}
			return NewSliceStringLiteral(vals), nil
		case float64:
			vals := make([]float64, 0, len(raw))
			for _, v := range raw {
				f, ok := v.(float64)
				if !ok {
					return nil, fmt.Errorf("mixed")
				}
				vals = append(vals, f)
			}
			return NewSliceNumberLiteral(vals), nil
		default:
			return nil, fmt.Errorf("unknown slice type")
		}
	}
	return nil, fmt.Errorf("parse error")
}

func (p *refScannerParser) scanArg() (string, []PathStep, error) {
	var b strings.Builder
	sep, first := "", true
	for {
		t, tt := p.scan()
		if t == scanner.EOF {
			return b.String(), nil, fmt.Errorf("eof")
		}
		b.WriteString(sep)
		b.WriteString(tt)
		if t == '@' {
			continue
		}
		t, _ = p.scan()
		if t == scanner.EOF {
			return b.String(), nil, fmt.Errorf("eof")
		}
		if first && (t == '.' || t == '[') {
			segs, err := p.scanPathSegments(t)
			return b.String(), segs, err
		}
		first = false
		if t == '-' {
			sep = "-"
			continue
		}
		if t == '}' {
			if ti, _ := p.scan(); ti == '{' {
				sep = "."
				continue
			}
			p.unscan()
			return b.String(), nil, nil
		}
		return b.String(), nil, fmt.Errorf("args error")
	}
}

func (p *refScannerParser) scanPathSegments(delim rune) ([]PathStep, error) {
	var segs []PathStep
	addStep := func(d rune) error {
		if d == '.' {
			tk, key := p.scan()
			if tk != scanner.Ident {
				return fmt.Errorf("expected ident")
			}
			segs = append(segs, PathStep{Key: key})
			return nil
		}
		var idxStr strings.Builder
		for {
			ti, part := p.scan()
			if ti == scanner.EOF {
				return fmt.Errorf("eof")
			}
			if ti == ']' {
				break
			}
			idxStr.WriteString(part)
		}
		if idxStr.Len() == 0 {
			return fmt.Errorf("empty")
		}
		idx, err := strconv.Atoi(idxStr.String())
		if err != nil {
			return err
		}
		segs = append(segs, PathStep{IsIndex: true, Index: idx})
		return nil
	}
	if err := addStep(delim); err != nil {
		return nil, err
	}
	for {
		t, _ := p.scan()
		switch t {
		case '.', '[':
			if err := addStep(t); err != nil {
				return nil, err
			}
		case '}':
			return segs, nil
		default:
			return nil, fmt.Errorf("unexpected")
		}
	}
}

func TestFormalParserDifferential(t *testing.T) {
	corpus := []string{
		`true`,
		`false`,
		`{foo} == "hello"`,
		`{foo} != "world"`,
		`{foo} > 10 AND {foo} < 20`,
		`{foo} >= -10.5 OR {bar} <= 1e3`,
		`({a} AND {b}) XOR ({c} NAND {d})`,
		`{user}{name} == "Alice"`,
		`{user}{name}{first} == "Alice"`,
		`{@env}{key} == "prod"`,
		`{@@test} == "CA"`,
		`{@@env.key} == "prod"`,
		`{var5-type-2} == 1`,
		`{user.name} == "Alice"`,
		`{users[0]} == 42`,
		`{users[-1].tags[2]} == "vip"`,
		`{user . name} == "Alice"`,
		`{users[ 0 ]} == 42`,
		`{x} IN ["a", "b", "c"]`,
		`{x} NOT IN ["a\"b", "c\\d"]`,
		`{x} IN [1, -2.5, 3e2]`,
		`{x} CONTAINS "admin"`,
		`{x} NOT CONTAINS "spam"`,
		`{status} =~ /^5\d\d/`,
		`{status} !~ /\.json$/`,
		`{s} == "he said \"hi\"\n"`,
		`{s} =~ "\d+"`,
		// Invalid expressions
		``,
		`A`,
		`{var0} == DEMO`,
		`!{var0}`,
		`{foo} in []`,
		`{foo} in [1, "2"]`,
		`{foo} in [foobar]`,
		`{foo} in ["unterminated`,
		`{foo`,
		`({foo} == 1`,
		`{a[]}`,
		`{a[abc]}`,
		`{a.123}`,
		`{x} not foo`,
	}

	for _, cond := range corpus {
		t.Run(cond, func(t *testing.T) {
			fastExpr, fastErr := Parse(cond)
			refExpr, refErr := refParse(cond)
			assert.Equal(t, refErr != nil, fastErr != nil,
				"parse error mismatch for %q: fast=%v ref=%v", cond, fastErr, refErr)
			if fastErr == nil && refErr == nil {
				assert.Equal(t, refExpr.String(), fastExpr.String(), "AST mismatch for %q", cond)
				assert.ElementsMatch(t, Variables(refExpr), Variables(fastExpr), "Variables mismatch for %q", cond)
			}
		})
	}
}

// FuzzParserDifferential compares our custom byte parser against the original
// text/scanner reference parser on generated DSL expressions.
func FuzzParserDifferential(f *testing.F) {
	seeds := []string{
		`{a} == 1 AND {b} != "x"`,
		`{user.name} IN ["Alice", "Bob"]`,
		`{data[0].val} >= -3.14 OR ({flag} XOR false)`,
		`{@env}{key} =~ /^prod/`,
		`{a-1}{b-2} CONTAINS "ok"`,
		`{x} IN [1, 2, 3]`,
		`({a} > 10 AND {a} < 20) NAND {b}`,
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		// Skip intentional improvements over text/scanner:
		// - whitespace inside /.../ regexes (byte parser preserves spaces; text/scanner stripped them)
		// - Go hex/octal literals (0x/0o/0b) or raw backtick strings or char literals
		// - extreme paren nesting (>maxParenDepth)
		if !utf8.ValidString(input) || strings.ContainsAny(input, "`'\x00") || len(input) > 256 {
			return
		}
		fastExpr, fastErr := Parse(input)
		refExpr, refErr := refParse(input)
		if fastErr == nil && refErr == nil {
			// When both succeed, ASTs must agree unless regex had whitespace stripped by text/scanner.
			if !strings.Contains(input, "/") && fastExpr.String() != refExpr.String() {
				t.Fatalf("AST mismatch for %q:\nfast: %s\nref:  %s", input, fastExpr.String(), refExpr.String())
			}
		}
	})
}

// ============================================================================
// 8. Structural Tests (AST Shapes, Readers, Edge Cases, Hand-Built ASTs)
// ============================================================================

func TestStructuralASTShapes(t *testing.T) {
	t.Run("composed key produces flat VarRef", func(t *testing.T) {
		expr, err := Parse(`{a}{b}{c} == 1`)
		require.NoError(t, err)
		be, ok := expr.(*BinaryExpr)
		require.True(t, ok)
		vr, ok := be.LHS.(*VarRef)
		require.True(t, ok)
		assert.Equal(t, "a.b.c", vr.Val)
	})

	t.Run("dotted and indexed produces PathRef", func(t *testing.T) {
		expr, err := Parse(`{a.b[0].c[-1]} == 1`)
		require.NoError(t, err)
		be, ok := expr.(*BinaryExpr)
		require.True(t, ok)
		pr, ok := be.LHS.(*PathRef)
		require.True(t, ok)
		assert.Equal(t, "a", pr.Root)
		assert.Equal(t, []PathStep{
			{Key: "b"},
			{IsIndex: true, Index: 0},
			{Key: "c"},
			{IsIndex: true, Index: -1},
		}, pr.Steps)
	})

	t.Run("at-prefix with space inside braces", func(t *testing.T) {
		expr, err := Parse(`{@ env} == "prod"`)
		require.NoError(t, err)
		r, err := Evaluate(expr, map[string]interface{}{"@env": "prod"})
		require.NoError(t, err)
		assert.True(t, r)
	})

	t.Run("at-prefix in composed tail", func(t *testing.T) {
		expr, err := Parse(`{a}{@b} == 1`)
		require.NoError(t, err)
		r, err := Evaluate(expr, map[string]interface{}{"a.@b": 1})
		require.NoError(t, err)
		assert.True(t, r)
	})

	t.Run("unicode identifiers in var and path", func(t *testing.T) {
		expr, err := Parse(`{café.naïve_1} == "ok" AND {αβ} == 2`)
		require.NoError(t, err)
		r, err := Evaluate(expr, map[string]interface{}{
			"café": map[string]interface{}{"naïve_1": "ok"},
			"αβ":   2,
		})
		require.NoError(t, err)
		assert.True(t, r)
	})

	t.Run("SliceNumberLiteral skips sort when NaN present", func(t *testing.T) {
		vals := make([]float64, 20)
		for i := range vals {
			vals[i] = float64(i)
		}
		vals[10] = math.NaN()
		snl := NewSliceNumberLiteral(vals)
		assert.Nil(t, snl.sorted)
		assert.True(t, numInLiteral(5, snl))
		assert.False(t, numInLiteral(math.NaN(), snl))
	})
}

func TestStructuralParserReaders(t *testing.T) {
	longExpr := strings.Repeat(" ", 600) + `{x} == 1`

	t.Run("empty strings.Reader", func(t *testing.T) {
		_, err := NewParser(strings.NewReader("")).Parse()
		assert.Error(t, err)
	})
	t.Run("large strings.Reader (>512 bytes)", func(t *testing.T) {
		expr, err := NewParser(strings.NewReader(longExpr)).Parse()
		require.NoError(t, err)
		r, err := Evaluate(expr, map[string]interface{}{"x": 1})
		require.NoError(t, err)
		assert.True(t, r)
	})
	t.Run("small generic io.Reader", func(t *testing.T) {
		expr, err := NewParser(bytes.NewBufferString(`{x} == 1`)).Parse()
		require.NoError(t, err)
		r, err := Evaluate(expr, map[string]interface{}{"x": 1})
		require.NoError(t, err)
		assert.True(t, r)
	})
	t.Run("large generic io.Reader (>512 bytes)", func(t *testing.T) {
		expr, err := NewParser(bytes.NewBufferString(longExpr)).Parse()
		require.NoError(t, err)
		r, err := Evaluate(expr, map[string]interface{}{"x": 1})
		require.NoError(t, err)
		assert.True(t, r)
	})
	t.Run("erroring io.Reader", func(t *testing.T) {
		_, err := NewParser(iotest.ErrReader(errors.New("boom"))).Parse()
		assert.Error(t, err)
	})
	t.Run("nil io.Reader does not panic", func(t *testing.T) {
		_, err := NewParser(nil).Parse()
		assert.Error(t, err)
	})
}

func TestStructuralParserEdgeCases(t *testing.T) {
	t.Run("max parenthesis nesting depth guard", func(t *testing.T) {
		deep := strings.Repeat("(", maxParenDepth+1) + "true" + strings.Repeat(")", maxParenDepth+1)
		_, err := Parse(deep)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "depth")
	})

	t.Run("array index overflow and malformed indices", func(t *testing.T) {
		badIndices := []string{
			`{a[99999999999999999999999999]} == 1`,
			`{a[-99999999999999999999999999]} == 1`,
			`{a[]} == 1`,
			`{a[abc]} == 1`,
			`{a[0} == 1`,
			`{a[0x]} == 1`,
			`{a[`,
			`{a.`,
			`{a.123} == 1`,
			`{a.b!}`,
			`{a.b`,
		}
		for _, cond := range badIndices {
			_, err := Parse(cond)
			assert.Error(t, err, "expected parse error for %q", cond)
		}
	})

	t.Run("escaped strings and negative/scientific numbers in arrays", func(t *testing.T) {
		expr, err := Parse(`{s} IN ["a\"b", "c\\d", "\n"]`)
		require.NoError(t, err)
		r, err := Evaluate(expr, map[string]interface{}{"s": `a"b`})
		require.NoError(t, err)
		assert.True(t, r)

		expr2, err := Parse(`{n} IN [-1, -2.5, 1e3, 0]`)
		require.NoError(t, err)
		r2, err := Evaluate(expr2, map[string]interface{}{"n": -2.5})
		require.NoError(t, err)
		assert.True(t, r2)
	})

	t.Run("malformed arrays, numbers, strings, regexes, operators", func(t *testing.T) {
		badExprs := []string{
			`{x} IN ["a", "b"`,
			`{x} IN ["a" "b"]`,
			`{x} IN ["unterminated`,
			`{x} IN ["bad\z"]`,
			`{x} IN [1, 2,`,
			`{x} IN [1 2]`,
			`{x} IN [1, -]`,
			`{x} IN [`,
			`{x} == "unterminated`,
			"{x} == \"line1\nline2\"",
			`{x} =~ /unterminated`,
			`{x} =`,
			`{x} !`,
			`{x} = 1`,
			`{x} ! 1`,
			`{x} not foo`,
			`{x} not`,
			`{x} == -`,
			`{x} == 1e+`,
			`({x} == 1`,
			`{x`,
			`{`,
			`{123}`,
			`{a-`,
			`{a-!}`,
			`{a}{`,
			`{a}{!}`,
			`{a?}`,
		}
		for _, cond := range badExprs {
			_, err := Parse(cond)
			assert.Error(t, err, "expected parse error for %q", cond)
		}
	})

	t.Run("valid edge syntax: leading dot float, spaced negative, scientific", func(t *testing.T) {
		expr, err := Parse(`{x} == .5 AND {y} == - 2 AND ({z} == 1e-2)`)
		require.NoError(t, err)
		r, err := Evaluate(expr, map[string]interface{}{"x": 0.5, "y": -2.0, "z": 0.01})
		require.NoError(t, err)
		assert.True(t, r)
	})
}

func TestStructuralHandBuiltASTs(t *testing.T) {
	env := map[string]interface{}{
		"a": 10, "b": 20, "s": "hello", "p": "^hel",
		"t": true, "f": false,
		"l": []string{"hello", "world"}, "n": []int{10, 20},
	}

	cases := []struct {
		name string
		expr Expr
		want bool
	}{
		{"AND", &BinaryExpr{Op: AND, LHS: &VarRef{Val: "t"}, RHS: &VarRef{Val: "f"}}, false},
		{"OR", &BinaryExpr{Op: OR, LHS: &VarRef{Val: "f"}, RHS: &VarRef{Val: "t"}}, true},
		{"XOR", &BinaryExpr{Op: XOR, LHS: &VarRef{Val: "t"}, RHS: &VarRef{Val: "f"}}, true},
		{"NAND", &BinaryExpr{Op: NAND, LHS: &VarRef{Val: "t"}, RHS: &VarRef{Val: "t"}}, false},
		{"EQ", &BinaryExpr{Op: EQ, LHS: &VarRef{Val: "a"}, RHS: &NumberLiteral{Val: 10}}, true},
		{"NEQ", &BinaryExpr{Op: NEQ, LHS: &VarRef{Val: "a"}, RHS: &VarRef{Val: "b"}}, true},
		{"GT", &BinaryExpr{Op: GT, LHS: &VarRef{Val: "b"}, RHS: &VarRef{Val: "a"}}, true},
		{"GTE", &BinaryExpr{Op: GTE, LHS: &VarRef{Val: "a"}, RHS: &VarRef{Val: "a"}}, true},
		{"LT", &BinaryExpr{Op: LT, LHS: &VarRef{Val: "a"}, RHS: &VarRef{Val: "b"}}, true},
		{"LTE", &BinaryExpr{Op: LTE, LHS: &VarRef{Val: "a"}, RHS: &VarRef{Val: "b"}}, true},
		{"IN str", &BinaryExpr{Op: IN, LHS: &VarRef{Val: "s"}, RHS: &VarRef{Val: "l"}}, true},
		{"NOTIN str", &BinaryExpr{Op: NOTIN, LHS: &VarRef{Val: "s"}, RHS: &VarRef{Val: "l"}}, false},
		{"CONTAINS num", &BinaryExpr{Op: CONTAINS, LHS: &VarRef{Val: "n"}, RHS: &VarRef{Val: "a"}}, true},
		{"NOTCONTAINS num", &BinaryExpr{Op: NOTCONTAINS, LHS: &VarRef{Val: "n"}, RHS: &VarRef{Val: "a"}}, false},
		{"EREG dynamic", &BinaryExpr{Op: EREG, LHS: &VarRef{Val: "s"}, RHS: &VarRef{Val: "p"}}, true},
		{"NEREG dynamic", &BinaryExpr{Op: NEREG, LHS: &VarRef{Val: "s"}, RHS: &VarRef{Val: "p"}}, false},
		{"nested BinaryExpr in EQ", &BinaryExpr{
			Op:  EQ,
			LHS: &ParenExpr{Expr: &BinaryExpr{Op: LT, LHS: &VarRef{Val: "a"}, RHS: &VarRef{Val: "b"}}},
			RHS: &BooleanLiteral{Val: true},
		}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Evaluate(tc.expr, env)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	t.Run("unsupported operator and slow-path error propagation", func(t *testing.T) {
		_, err := Evaluate(&BinaryExpr{Op: Token(999), LHS: trueExpr, RHS: falseExpr}, env)
		assert.Error(t, err)
		_, err = Evaluate(&BinaryExpr{Op: GT, LHS: &VarRef{Val: "s"}, RHS: &VarRef{Val: "a"}}, env)
		assert.Error(t, err)
		_, err = Evaluate(&BinaryExpr{Op: EREG, LHS: &VarRef{Val: "a"}, RHS: &VarRef{Val: "p"}}, env)
		assert.Error(t, err)
		_, err = Evaluate(&BinaryExpr{Op: EREG, LHS: &VarRef{Val: "s"}, RHS: &StringLiteral{Val: "["}}, env)
		assert.Error(t, err)
		_, err = Evaluate(&BinaryExpr{Op: EQ, LHS: &VarRef{Val: "missing"}, RHS: &VarRef{Val: "a"}}, env)
		assert.Error(t, err)
		_, err = Evaluate(&BinaryExpr{Op: EQ, LHS: &VarRef{Val: "a"}, RHS: &VarRef{Val: "missing"}}, env)
		assert.Error(t, err)
	})
}

func TestStructuralVariablesLargeAndEmpty(t *testing.T) {
	t.Run("nil and constant expressions return nil", func(t *testing.T) {
		assert.Nil(t, Variables(nil))
		expr, err := Parse(`true AND false`)
		require.NoError(t, err)
		assert.Nil(t, Variables(expr))
	})

	t.Run("more than 16 unique variables with duplicates triggers map dedup", func(t *testing.T) {
		var parts []string
		for i := 0; i < 25; i++ {
			parts = append(parts, fmt.Sprintf("{v%d} == %d", i, i))
		}
		parts = append(parts, "{v0} == 0", "{v20} == 20", "{v24} == 24")
		expr, err := Parse(strings.Join(parts, " AND "))
		require.NoError(t, err)

		vars := Variables(expr)
		assert.Len(t, vars, 25)
		for i := 0; i < 25; i++ {
			assert.Contains(t, vars, fmt.Sprintf("v%d", i))
		}
	})
}

func TestStructuralCompiledFastPathFallbacks(t *testing.T) {
	badJSON := json.Number("not_a_num")
	tests := []struct {
		cond string
		args map[string]interface{}
	}{
		{`{x} > 1 AND {x} < 10`, map[string]interface{}{"x": badJSON}},
		{`{x} == 1`, map[string]interface{}{"x": badJSON}},
		{`{x} > 1`, map[string]interface{}{"x": badJSON}},
		{`{x} IN [1, 2]`, map[string]interface{}{"x": badJSON}},
		{`{p.k} == 1`, map[string]interface{}{"p": map[string]interface{}{"k": badJSON}}},
		{`{p.k} > 1`, map[string]interface{}{"p": map[string]interface{}{"k": badJSON}}},
		{`{p.k} =~ /^a/`, map[string]interface{}{"p": map[string]interface{}{"k": 123}}},
		{`{p.k} =~ /^a/`, map[string]interface{}{}},
		{`{p.k}`, map[string]interface{}{"p": map[string]interface{}{"k": "not_bool"}}},
	}
	for _, tt := range tests {
		t.Run(tt.cond, func(t *testing.T) {
			expr, err := Parse(tt.cond)
			require.NoError(t, err)
			_, err = Evaluate(expr, tt.args)
			assert.Error(t, err)
		})
	}
}
