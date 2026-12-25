package conditions

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"regexp"
	"sync"
	"testing"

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
