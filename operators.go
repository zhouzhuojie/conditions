package conditions

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"sync"
)

type numeric interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~float32 | ~float64
}

var defaultEpsilon = 1e-6

// SetDefaultEpsilon sets the tolerance used for floating-point equality comparisons.
// Call before any concurrent Evaluate calls if a non-default value is needed.
func SetDefaultEpsilon(ep float64) { defaultEpsilon = ep }

func float64Equal(a, b float64) bool {
	if a == b {
		return true
	}
	diff := math.Abs(a - b)
	if diff > defaultEpsilon {
		return false
	}
	if a == 0 || b == 0 {
		return diff < defaultEpsilon*math.SmallestNonzeroFloat32
	}
	return diff/math.Max(math.Abs(a), math.Abs(b)) < defaultEpsilon
}

func float64InSorted(n float64, sorted []float64) bool {
	if math.IsNaN(n) {
		return false
	}
	loB, hiB := n, n
	if defaultEpsilon > 0 {
		loB, hiB = n-defaultEpsilon, n+defaultEpsilon
	}
	lo, hi := 0, len(sorted)
	for lo < hi {
		if mid := int(uint(lo+hi) >> 1); sorted[mid] < loB {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	for i := lo; i < len(sorted) && sorted[i] <= hiB; i++ {
		if float64Equal(n, sorted[i]) {
			return true
		}
	}
	return false
}

var regexCache = struct {
	sync.RWMutex
	m map[string]*regexp.Regexp
}{m: make(map[string]*regexp.Regexp)}

func getCompiledRegexp(pattern string) (*regexp.Regexp, error) {
	regexCache.RLock()
	re, ok := regexCache.m[pattern]
	regexCache.RUnlock()
	if ok {
		return re, nil
	}
	regexCache.Lock()
	defer regexCache.Unlock()
	if re, ok := regexCache.m[pattern]; ok {
		return re, nil
	}
	re, err := regexp.Compile(pattern)
	if err == nil {
		regexCache.m[pattern] = re
	}
	return re, err
}

type fastRegexKind uint8

const (
	fastReNone fastRegexKind = iota
	fastReExact
	fastRePrefix
	fastReSuffix
	fastReContains
	fastReAnchoredSeq
)

type reAtom struct {
	isDigit bool
	b       byte
}

type fastRegex struct {
	re        *regexp.Regexp
	kind      fastRegexKind
	lit       string
	atoms     []reAtom
	endAnchor bool
}

func compileFastRegex(pattern string) (*fastRegex, error) {
	re, err := getCompiledRegexp(pattern)
	if err != nil {
		return nil, err
	}
	fr := &fastRegex{re: re}
	fr.analyze(pattern)
	return fr, nil
}

func (fr *fastRegex) matchString(s string) bool {
	switch fr.kind {
	case fastReExact:
		return s == fr.lit
	case fastRePrefix:
		return strings.HasPrefix(s, fr.lit)
	case fastReSuffix:
		return strings.HasSuffix(s, fr.lit)
	case fastReContains:
		return strings.Contains(s, fr.lit)
	case fastReAnchoredSeq:
		if (fr.endAnchor && len(s) != len(fr.atoms)) || len(s) < len(fr.atoms) {
			return false
		}
		for i, a := range fr.atoms {
			if (a.isDigit && (s[i] < '0' || s[i] > '9')) || (!a.isDigit && s[i] != a.b) {
				return false
			}
		}
		return true
	}
	return fr.re.MatchString(s)
}

func isRegexMeta(c byte) bool { return strings.IndexByte(`.+*?()|[]{}^$\`, c) >= 0 }

func (fr *fastRegex) analyze(pattern string) {
	if pattern == "" {
		fr.kind = fastReContains
		return
	}
	startAnchor, body := pattern[0] == '^', pattern
	if startAnchor {
		body = body[1:]
	}
	endAnchor := false
	if len(body) > 0 && body[len(body)-1] == '$' {
		bs := 0
		for i := len(body) - 2; i >= 0 && body[i] == '\\'; i-- {
			bs++
		}
		if bs%2 == 0 {
			endAnchor, body = true, body[:len(body)-1]
		}
	}
	var litBuf []byte
	var atoms []reAtom
	hasDigit, pureASCII := false, true
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c >= 0x80 {
			pureASCII = false
		}
		if c == '\\' {
			if i+1 >= len(body) {
				return
			}
			i++
			if next := body[i]; next == 'd' && startAnchor {
				hasDigit, atoms = true, append(atoms, reAtom{isDigit: true})
			} else if isRegexMeta(next) {
				litBuf, atoms = append(litBuf, next), append(atoms, reAtom{b: next})
			} else {
				return
			}
			continue
		}
		if isRegexMeta(c) {
			return
		}
		litBuf, atoms = append(litBuf, c), append(atoms, reAtom{b: c})
	}
	if hasDigit {
		if pureASCII {
			fr.kind, fr.atoms, fr.endAnchor = fastReAnchoredSeq, atoms, endAnchor
		}
		return
	}
	fr.lit = string(litBuf)
	switch {
	case startAnchor && endAnchor:
		fr.kind = fastReExact
	case startAnchor:
		fr.kind = fastRePrefix
	case endAnchor:
		fr.kind = fastReSuffix
	default:
		fr.kind = fastReContains
	}
}

func evalEQVal(l, r evalVal) (bool, error) {
	switch l.kind {
	case valStr:
		if r.kind == valStr {
			return l.s == r.s, nil
		}
		return false, fmt.Errorf("cannot compare string with non-string")
	case valNum:
		if r.kind == valNum {
			return float64Equal(l.n, r.n), nil
		}
		return false, fmt.Errorf("cannot compare number with non-number")
	case valBool:
		if r.kind == valBool {
			return l.b == r.b, nil
		}
		return false, fmt.Errorf("cannot compare boolean with non-boolean")
	}
	return false, fmt.Errorf("unsupported equality comparison for types %d and %d", l.kind, r.kind)
}

func evalCmpVal(op Token, l, r evalVal) (bool, error) {
	if l.kind != valNum || r.kind != valNum {
		return false, fmt.Errorf("literal is not a number")
	}
	return cmpFloatOp(op, l.n, r.n), nil
}

func strInSlice(target string, sl []string) bool {
	for _, s := range sl {
		if s == target {
			return true
		}
	}
	return false
}

func strInLiteral(target string, sl *SliceStringLiteral) bool {
	if len(sl.Val) <= 8 || sl.m == nil {
		return strInSlice(target, sl.Val)
	}
	_, found := sl.m[target]
	return found
}

func inNumericSlice[E numeric](target float64, sl []E) bool {
	eps := defaultEpsilon
	for _, e := range sl {
		if f := float64(e); target == f || (math.Abs(target-f) <= eps && float64Equal(target, f)) {
			return true
		}
	}
	return false
}

func numInLiteral(target float64, sl *SliceNumberLiteral) bool {
	if sl.sorted != nil {
		return float64InSorted(target, sl.sorted)
	}
	return inNumericSlice(target, sl.Val)
}

func evalINVal(needle, haystack evalVal) (bool, error) {
	switch needle.kind {
	case valStr:
		switch h := haystack.raw.(type) {
		case *SliceStringLiteral:
			return strInLiteral(needle.s, h), nil
		case []string:
			return strInSlice(needle.s, h), nil
		case []interface{}:
			if _, ok := h[0].(string); !ok {
				return false, fmt.Errorf("literal is not a slice of string")
			}
			found := false
			for _, item := range h {
				s, ok := item.(string)
				if !ok {
					return false, fmt.Errorf("the items in the array are not all the same type")
				}
				found = found || s == needle.s
			}
			return found, nil
		}
		return false, fmt.Errorf("literal is not a slice of string")
	case valNum:
		switch h := haystack.raw.(type) {
		case *SliceNumberLiteral:
			return numInLiteral(needle.n, h), nil
		case []float64:
			return inNumericSlice(needle.n, h), nil
		case []int:
			return inNumericSlice(needle.n, h), nil
		case []int32:
			return inNumericSlice(needle.n, h), nil
		case []int64:
			return inNumericSlice(needle.n, h), nil
		case []float32:
			return inNumericSlice(needle.n, h), nil
		case []json.Number:
			found := false
			for _, jn := range h {
				f, err := jn.Float64()
				if err != nil {
					return false, fmt.Errorf("unsupported JSON Number %v in slice: %s", jn, err)
				}
				found = found || float64Equal(needle.n, f)
			}
			return found, nil
		case []interface{}:
			found := false
			switch h[0].(type) {
			case float64:
				for _, item := range h {
					f, ok := item.(float64)
					if !ok {
						return false, fmt.Errorf("the items in the array are not all the same type")
					}
					found = found || float64Equal(needle.n, f)
				}
				return found, nil
			case json.Number:
				for _, item := range h {
					jn, ok := item.(json.Number)
					if !ok {
						return false, fmt.Errorf("the items in the array are not all json.Number")
					}
					f, err := jn.Float64()
					if err != nil {
						return false, fmt.Errorf("unsupported JSON Number %v in slice: %s", jn, err)
					}
					found = found || float64Equal(needle.n, f)
				}
				return found, nil
			case string:
				return false, fmt.Errorf("literal is not a slice of float64")
			default:
				return false, fmt.Errorf("unsupported slice element type: %T", h[0])
			}
		}
		return false, fmt.Errorf("literal is not a slice of float64")
	}
	return false, fmt.Errorf("IN/CONTAINS not supported for type %d", needle.kind)
}

// --- Legacy Expr-based helpers (for unit test compatibility) ---

func applyOperator(op Token, l, r Expr) (*BooleanLiteral, error) {
	b, err := evalBinarySlow(&BinaryExpr{Op: op, LHS: l, RHS: r}, nil)
	return boolExpr(b), err
}

func applyBoolOp(l, r Expr, fn func(a, b bool) bool) (*BooleanLiteral, error) {
	a, err := getBoolean(l)
	if err != nil {
		return nil, err
	}
	b, err := getBoolean(r)
	if err != nil {
		return nil, err
	}
	return boolExpr(fn(a, b)), nil
}

func applyEQ(l, r Expr) (*BooleanLiteral, error) {
	lv, _ := evalValue(l, nil)
	rv, _ := evalValue(r, nil)
	b, err := evalEQVal(lv, rv)
	return boolExpr(b), err
}

func applyEREG(l, r Expr) (*BooleanLiteral, error) {
	return applyOperator(EREG, l, r)
}

func applyIN(l, r Expr) (*BooleanLiteral, error) {
	lv, _ := evalValue(l, nil)
	rv, _ := evalValue(r, nil)
	b, err := evalINVal(lv, rv)
	return boolExpr(b), err
}

func getBoolean(e Expr) (bool, error) {
	if b, ok := e.(*BooleanLiteral); ok {
		return b.Val, nil
	}
	return false, fmt.Errorf("literal is not a boolean: %v", e)
}

func getString(e Expr) (string, error) {
	if s, ok := e.(*StringLiteral); ok {
		return s.Val, nil
	}
	return "", fmt.Errorf("literal is not a string: %v", e)
}

func getSliceNumber(e Expr) ([]float64, error) {
	if s, ok := e.(*SliceNumberLiteral); ok {
		return s.Val, nil
	}
	return nil, fmt.Errorf("literal is not a slice of float64: %v", e)
}

func getMapString(e Expr) (map[string]struct{}, error) {
	if s, ok := e.(*SliceStringLiteral); ok {
		return s.m, nil
	}
	return nil, fmt.Errorf("literal is not a slice of string: %v", e)
}
