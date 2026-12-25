package conditions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ============================================================================
// 1. AST Structure, Precedence & Literal Construction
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

// ============================================================================
// 2. Parser Boundary, Reader & Error-Path Structural Tests
// ============================================================================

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

// ============================================================================
// 3. Evaluator Slow-Path, Hand-Built ASTs & Variables(>16) Structural Tests
// ============================================================================

func TestStructuralHandBuiltASTs(t *testing.T) {
	// Hand-built BinaryExprs have eval == nil, directly exercising evalBinarySlow.
	env := map[string]interface{}{
		"a": 10,
		"b": 20,
		"s": "hello",
		"p": "^hel",
		"t": true,
		"f": false,
		"l": []string{"hello", "world"},
		"n": []int{10, 20},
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

	t.Run("unsupported operator on hand-built BinaryExpr", func(t *testing.T) {
		_, err := Evaluate(&BinaryExpr{Op: Token(999), LHS: trueExpr, RHS: falseExpr}, env)
		assert.Error(t, err)
	})

	t.Run("evalBinarySlow error propagation", func(t *testing.T) {
		_, err := Evaluate(&BinaryExpr{Op: GT, LHS: &VarRef{Val: "s"}, RHS: &VarRef{Val: "a"}}, env)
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
		// Add duplicates after threshold to exercise map lookup hit branch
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
	// Ensure compiled specializations return errors on invalid json.Number, missing keys, and wrong types.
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
