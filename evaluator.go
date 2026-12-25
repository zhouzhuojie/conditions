package conditions

import "fmt"

type evalFunc func(args map[string]interface{}) (bool, error)

var (
	trueExpr  = &BooleanLiteral{Val: true}
	falseExpr = &BooleanLiteral{Val: false}
)

// Evaluate evaluates a parsed expression against args and returns the boolean result.
func Evaluate(expr Expr, args map[string]interface{}) (bool, error) {
	if expr == nil {
		return false, fmt.Errorf("provided expression is nil")
	}
	return evalBool(expr, args)
}

func evalBool(expr Expr, args map[string]interface{}) (bool, error) {
	switch n := expr.(type) {
	case *BinaryExpr:
		if n.eval != nil {
			return n.eval(args)
		}
		return evalBinarySlow(n, args)
	case *ParenExpr:
		return evalBool(n.Expr, args)
	case *BooleanLiteral:
		return n.Val, nil
	case *VarRef:
		return resolveVarBool(n.Val, args)
	case *PathRef:
		return resolvePathBool(n, args)
	}
	return false, fmt.Errorf("unexpected result of the root expression: %#v", expr)
}

func evalValue(expr Expr, args map[string]interface{}) (evalVal, error) {
	switch n := expr.(type) {
	case *VarRef:
		return resolveVarVal(n.Val, args)
	case *PathRef:
		return resolvePathVal(n, args)
	case *StringLiteral:
		return evalVal{kind: valStr, s: n.Val}, nil
	case *NumberLiteral:
		return evalVal{kind: valNum, n: n.Val}, nil
	case *BooleanLiteral:
		return evalVal{kind: valBool, b: n.Val}, nil
	case *SliceStringLiteral:
		return evalVal{kind: valStrSlice, raw: n}, nil
	case *SliceNumberLiteral:
		return evalVal{kind: valNumSlice, raw: n}, nil
	case *BinaryExpr:
		b, err := evalBool(n, args)
		return evalVal{kind: valBool, b: b}, err
	case *ParenExpr:
		return evalValue(n.Expr, args)
	}
	return evalVal{}, fmt.Errorf("unsupported expression type: %T", expr)
}

func cmpFloatOp(op Token, a, b float64) bool {
	switch op {
	case EQ:
		return float64Equal(a, b)
	case NEQ:
		return !float64Equal(a, b)
	case GT:
		return a > b
	case GTE:
		return a > b || float64Equal(a, b)
	case LT:
		return a < b
	default:
		return a < b || float64Equal(a, b)
	}
}

func evalBinarySlow(n *BinaryExpr, args map[string]interface{}) (bool, error) {
	switch n.Op {
	case AND, OR:
		lb, err := evalBool(n.LHS, args)
		if err != nil || (n.Op == AND && !lb) || (n.Op == OR && lb) {
			return lb && err == nil, err
		}
		return evalBool(n.RHS, args)
	case XOR, NAND:
		lb, err := evalBool(n.LHS, args)
		if err != nil {
			return false, err
		}
		rb, err := evalBool(n.RHS, args)
		if err != nil {
			return false, err
		}
		if n.Op == XOR {
			return lb != rb, nil
		}
		return !lb || !rb, nil
	case EQ, NEQ, GT, GTE, LT, LTE, IN, NOTIN, CONTAINS, NOTCONTAINS, EREG, NEREG:
		lv, err := evalValue(n.LHS, args)
		if err != nil {
			return false, err
		}
		rv, err := evalValue(n.RHS, args)
		if err != nil {
			return false, err
		}
		switch n.Op {
		case EQ, NEQ:
			eq, err := evalEQVal(lv, rv)
			return eq != (n.Op == NEQ), err
		case GT, GTE, LT, LTE:
			return evalCmpVal(n.Op, lv, rv)
		case IN, NOTIN:
			found, err := evalINVal(lv, rv)
			return found != (n.Op == NOTIN), err
		case CONTAINS, NOTCONTAINS:
			found, err := evalINVal(rv, lv)
			return found != (n.Op == NOTCONTAINS), err
		default:
			if lv.kind != valStr || rv.kind != valStr {
				return false, fmt.Errorf("regex match requires string operands")
			}
			re, err := getCompiledRegexp(rv.s)
			if err != nil {
				return false, fmt.Errorf("invalid regex pattern %q: %s", rv.s, err)
			}
			return re.MatchString(lv.s) != (n.Op == NEREG), nil
		}
	}
	return false, fmt.Errorf("unsupported operator: %s", n.Op)
}

func boolExpr(v bool) *BooleanLiteral {
	if v {
		return trueExpr
	}
	return falseExpr
}

func varFn(be *BinaryExpr, key string, match func(any) (bool, bool, error)) evalFunc {
	return func(args map[string]interface{}) (bool, error) {
		raw, ok := args[key]
		if !ok {
			return false, fmt.Errorf("argument: %v not found", key)
		}
		if res, handled, err := match(raw); handled || err != nil {
			return res, err
		}
		return evalBinarySlow(be, args)
	}
}

func pathFn(be *BinaryExpr, p *PathRef, match func(any) (bool, bool, error)) evalFunc {
	return func(args map[string]interface{}) (bool, error) {
		raw, err := resolvePathRaw(p, args)
		if err != nil {
			return false, err
		}
		if res, handled, err := match(raw); handled || err != nil {
			return res, err
		}
		return evalBinarySlow(be, args)
	}
}

func isNumericCmp(op Token) bool { return op == GT || op == GTE || op == LT || op == LTE }

func compileBinary(be *BinaryExpr) evalFunc {
	op, lhs, rhs := be.Op, be.LHS, be.RHS
	switch op {
	case AND:
		if bl, ok := lhs.(*BooleanLiteral); ok && !bl.Val {
			return func(map[string]interface{}) (bool, error) { return false, nil }
		}
		if lbe, ok := lhs.(*BinaryExpr); ok && isNumericCmp(lbe.Op) {
			if rbe, ok := rhs.(*BinaryExpr); ok && isNumericCmp(rbe.Op) {
				lv, lok := lbe.LHS.(*VarRef)
				rv, rok := rbe.LHS.(*VarRef)
				ln, lnk := lbe.RHS.(*NumberLiteral)
				rn, rnk := rbe.RHS.(*NumberLiteral)
				if lok && rok && lnk && rnk && lv.Val == rv.Val {
					op1, n1, op2, n2 := lbe.Op, ln.Val, rbe.Op, rn.Val
					return varFn(be, lv.Val, func(raw any) (bool, bool, error) {
						f, ok, err := toFloat64Fast(raw)
						return ok && cmpFloatOp(op1, f, n1) && cmpFloatOp(op2, f, n2), ok, err
					})
				}
			}
		}
	case OR:
		if bl, ok := lhs.(*BooleanLiteral); ok && bl.Val {
			return func(map[string]interface{}) (bool, error) { return true, nil }
		}
	case EREG, NEREG:
		if sr, ok := rhs.(*StringLiteral); ok {
			if fr, err := compileFastRegex(sr.Val); err == nil {
				inv := op == NEREG
				if vr, ok := lhs.(*VarRef); ok {
					return varFn(be, vr.Val, func(raw any) (bool, bool, error) {
						s, ok := raw.(string)
						return ok && fr.matchString(s) != inv, ok, nil
					})
				}
				return func(args map[string]interface{}) (bool, error) {
					lv, err := evalValue(lhs, args)
					if err != nil {
						return false, err
					}
					if lv.kind != valStr {
						return false, fmt.Errorf("regex match requires string operands")
					}
					return fr.matchString(lv.s) != inv, nil
				}
			}
		}
	case EQ, NEQ, GT, GTE, LT, LTE:
		inv := op == NEQ
		var match func(any) (bool, bool, error)
		switch r := rhs.(type) {
		case *NumberLiteral:
			match = func(raw any) (bool, bool, error) {
				f, ok, err := toFloat64Fast(raw)
				return ok && cmpFloatOp(op, f, r.Val), ok, err
			}
		case *StringLiteral:
			if op == EQ || op == NEQ {
				match = func(raw any) (bool, bool, error) { s, ok := raw.(string); return ok && (s == r.Val) != inv, ok, nil }
			}
		case *BooleanLiteral:
			if op == EQ || op == NEQ {
				match = func(raw any) (bool, bool, error) { b, ok := raw.(bool); return ok && (b == r.Val) != inv, ok, nil }
			}
		}
		if match != nil {
			if vr, ok := lhs.(*VarRef); ok {
				return varFn(be, vr.Val, match)
			}
			if pr, ok := lhs.(*PathRef); ok {
				return pathFn(be, pr, match)
			}
		}
	case IN, NOTIN:
		inv := op == NOTIN
		if vr, ok := lhs.(*VarRef); ok {
			switch r := rhs.(type) {
			case *SliceStringLiteral:
				return varFn(be, vr.Val, func(raw any) (bool, bool, error) {
					s, ok := raw.(string)
					return ok && strInLiteral(s, r) != inv, ok, nil
				})
			case *SliceNumberLiteral:
				return varFn(be, vr.Val, func(raw any) (bool, bool, error) {
					f, ok, err := toFloat64Fast(raw)
					return ok && numInLiteral(f, r) != inv, ok, err
				})
			}
		}
	case CONTAINS, NOTCONTAINS:
		if vr, ok := lhs.(*VarRef); ok {
			if sr, ok := rhs.(*StringLiteral); ok {
				inv := op == NOTCONTAINS
				return varFn(be, vr.Val, func(raw any) (bool, bool, error) {
					sl, ok := raw.([]string)
					return ok && strInSlice(sr.Val, sl) != inv, ok, nil
				})
			}
		}
	}
	return nil
}
