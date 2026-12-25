// Package conditions parses and evaluates boolean condition expressions against map arguments.
package conditions

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Token represents a lexical token in a condition expression.
type Token int

const (
	ILLEGAL Token = iota
	EOF
	literalBegin
	IDENT
	PATH
	NUMBER
	STRING
	ARRAY
	TRUE
	FALSE
	literalEnd
	operatorBegin
	AND
	OR
	EQ
	NEQ
	LT
	LTE
	GT
	GTE
	NAND
	XOR
	EREG
	NEREG
	IN
	NOTIN
	CONTAINS
	NOTCONTAINS
	operatorEnd
	LPAREN
	RPAREN
)

var tokens = []string{
	ILLEGAL: "ILLEGAL", EOF: "EOF", IDENT: "IDENT", PATH: "PATH", NUMBER: "NUMBER", STRING: "STRING", ARRAY: "ARRAY", TRUE: "TRUE", FALSE: "FALSE",
	AND: "AND", OR: "OR", EQ: "==", NEQ: "!=", LT: "<", LTE: "<=", GT: ">", GTE: ">=",
	NAND: "NAND", XOR: "XOR", EREG: "=~", NEREG: "!~", IN: "IN", NOTIN: "NOT IN", CONTAINS: "CONTAINS", NOTCONTAINS: "NOT CONTAINS",
	LPAREN: "(", RPAREN: ")",
}

// String returns the string representation of the token.
func (tok Token) String() string {
	if tok >= 0 && int(tok) < len(tokens) {
		return tokens[tok]
	}
	return ""
}

// Precedence returns the binary operator precedence (higher binds tighter).
func (tok Token) Precedence() int {
	switch tok {
	case OR, XOR:
		return 1
	case AND, NAND:
		return 2
	case EQ, NEQ, LT, LTE, GT, GTE, IN, NOTIN, EREG, NEREG, CONTAINS, NOTCONTAINS:
		return 3
	}
	return 0
}

func (tok Token) isOperator() bool { return tok > operatorBegin && tok < operatorEnd }

// DataType represents a primitive value type in the conditions DSL.
type DataType string

const (
	Unknown = DataType("")
	Number  = DataType("number")
	Boolean = DataType("boolean")
	String  = DataType("string")
)

// InspectDataType returns the DataType of a runtime value.
func InspectDataType(v interface{}) DataType {
	switch v.(type) {
	case float64:
		return Number
	case bool:
		return Boolean
	case string:
		return String
	}
	return Unknown
}

// Node represents any node in the conditions AST.
type Node interface {
	node()
	String() string
}

// Expr represents an evaluable expression node in the AST.
type Expr interface {
	Node
	expr()
	Args() []string
}

func (*VarRef) node()             {}
func (*PathRef) node()            {}
func (*NumberLiteral) node()      {}
func (*StringLiteral) node()      {}
func (*BooleanLiteral) node()     {}
func (*BinaryExpr) node()         {}
func (*ParenExpr) node()          {}
func (*SliceStringLiteral) node() {}
func (*SliceNumberLiteral) node() {}
func (*VarRef) expr()             {}
func (*PathRef) expr()            {}
func (*NumberLiteral) expr()      {}
func (*StringLiteral) expr()      {}
func (*BooleanLiteral) expr()     {}
func (*BinaryExpr) expr()         {}
func (*ParenExpr) expr()          {}
func (*SliceStringLiteral) expr() {}
func (*SliceNumberLiteral) expr() {}

type VarRef struct{ Val string }

func (r *VarRef) String() string { return QuoteIdent(r.Val) }
func (r *VarRef) Args() []string { return []string{r.Val} }

type PathStep struct {
	IsIndex bool
	Key     string
	Index   int
}

type PathRef struct {
	Root  string
	Steps []PathStep
}

func (r *PathRef) String() string {
	b := r.Root
	for _, s := range r.Steps {
		if s.IsIndex {
			b += fmt.Sprintf("[%d]", s.Index)
		} else {
			b += "." + s.Key
		}
	}
	return b
}
func (r *PathRef) Args() []string { return []string{r.Root} }

type NumberLiteral struct{ Val float64 }

func (l *NumberLiteral) String() string { return strconv.FormatFloat(l.Val, 'f', 3, 64) }
func (l *NumberLiteral) Args() []string { return nil }

type SliceStringLiteral struct {
	Val []string
	m   map[string]struct{}
}

func (l *SliceStringLiteral) String() string { return fmt.Sprint(l.Val) }
func (l *SliceStringLiteral) Args() []string { return nil }

type SliceNumberLiteral struct {
	Val    []float64
	sorted []float64
}

func (l *SliceNumberLiteral) String() string { return fmt.Sprint(l.Val) }
func (l *SliceNumberLiteral) Args() []string { return nil }

type BooleanLiteral struct{ Val bool }

func (l *BooleanLiteral) String() string { return strconv.FormatBool(l.Val) }
func (l *BooleanLiteral) Args() []string { return nil }

type StringLiteral struct{ Val string }

func (l *StringLiteral) String() string { return Quote(l.Val) }
func (l *StringLiteral) Args() []string { return nil }

type BinaryExpr struct {
	Op   Token
	LHS  Expr
	RHS  Expr
	eval evalFunc
}

func newBinaryExpr(op Token, lhs, rhs Expr) *BinaryExpr {
	be := &BinaryExpr{Op: op, LHS: lhs, RHS: rhs}
	be.eval = compileBinary(be)
	return be
}

func (e *BinaryExpr) String() string { return fmt.Sprintf("%s %s %s", e.LHS, e.Op, e.RHS) }
func (e *BinaryExpr) Args() []string { return append(e.LHS.Args(), e.RHS.Args()...) }

type ParenExpr struct{ Expr Expr }

func (e *ParenExpr) String() string { return "(" + e.Expr.String() + ")" }
func (p *ParenExpr) Args() []string { return p.Expr.Args() }

// NewSliceStringLiteral creates a string slice literal with an O(1) lookup set.
func NewSliceStringLiteral(val []string) *SliceStringLiteral {
	m := make(map[string]struct{}, len(val))
	for _, s := range val {
		m[s] = struct{}{}
	}
	return &SliceStringLiteral{Val: val, m: m}
}

// NewSliceNumberLiteral creates a numeric slice literal, pre-sorting slices larger than 16 items.
func NewSliceNumberLiteral(val []float64) *SliceNumberLiteral {
	snl := &SliceNumberLiteral{Val: val}
	if len(val) > 16 {
		for _, v := range val {
			if math.IsNaN(v) {
				return snl
			}
		}
		snl.sorted = append([]float64(nil), val...)
		sort.Float64s(snl.sorted)
	}
	return snl
}

var quoteReplacer = strings.NewReplacer("\n", `\n`, `\`, `\\`, `"`, `\"`)

// Quote returns a double-quoted, escaped string literal.
func Quote(s string) string { return `"` + quoteReplacer.Replace(s) + `"` }

// QuoteIdent quotes s only if it is empty or contains characters outside [a-zA-Z_.].
func QuoteIdent(s string) string {
	if s == "" {
		return `""`
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c != '_' && c != '.' {
			return Quote(s)
		}
	}
	return s
}

// Visitor is invoked for each node during a depth-first Walk.
type Visitor interface{ Visit(Node) Visitor }

// Walk traverses node in depth-first order.
func Walk(v Visitor, node Node) {
	if v = v.Visit(node); v == nil {
		return
	}
	switch n := node.(type) {
	case *BinaryExpr:
		Walk(v, n.LHS)
		Walk(v, n.RHS)
	case *ParenExpr:
		Walk(v, n.Expr)
	}
}

// WalkFunc traverses node in depth-first order, calling fn for each node.
func WalkFunc(node Node, fn func(Node)) { Walk(walkFuncVisitor(fn), node) }

type walkFuncVisitor func(Node)

func (fn walkFuncVisitor) Visit(n Node) Visitor { fn(n); return fn }

// Variables returns the deduplicated root variable names referenced in expression.
func Variables(expression Expr) []string {
	if expression == nil {
		return nil
	}
	list, _ := collectVarsFast(expression, make([]string, 0, 4), nil)
	if len(list) == 0 {
		return nil
	}
	return list
}

func collectVarsFast(n Node, list []string, seen map[string]struct{}) ([]string, map[string]struct{}) {
	switch node := n.(type) {
	case *VarRef:
		return addVarFast(node.Val, list, seen)
	case *PathRef:
		return addVarFast(node.Root, list, seen)
	case *BinaryExpr:
		list, seen = collectVarsFast(node.LHS, list, seen)
		return collectVarsFast(node.RHS, list, seen)
	case *ParenExpr:
		return collectVarsFast(node.Expr, list, seen)
	}
	return list, seen
}

func addVarFast(name string, list []string, seen map[string]struct{}) ([]string, map[string]struct{}) {
	if seen != nil {
		if _, ok := seen[name]; !ok {
			seen[name] = struct{}{}
			list = append(list, name)
		}
		return list, seen
	}
	for _, s := range list {
		if s == name {
			return list, nil
		}
	}
	if len(list) >= 16 {
		seen = make(map[string]struct{}, len(list)*2)
		for _, s := range list {
			seen[s] = struct{}{}
		}
		seen[name] = struct{}{}
	}
	return append(list, name), seen
}
