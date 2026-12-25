package conditions

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxArrayLen   = 65536
	maxParenDepth = 1024
)

// Parser scans and parses condition expressions into an immutable AST.
type Parser struct {
	r       io.Reader
	src     string
	pos     int
	depth   int
	hasBuf  bool
	bufTok  Token
	bufLit  string
	bufPath []PathStep
	bufArr  Expr
}

// NewParser returns a Parser reading from r.
func NewParser(r io.Reader) *Parser { return &Parser{r: r} }

// Parse parses a condition string into an immutable, goroutine-safe AST expression.
func Parse(condition string) (Expr, error) {
	p := Parser{src: condition}
	return p.parseExpr()
}

// Parse parses the reader input into an immutable AST expression.
func (p *Parser) Parse() (Expr, error) {
	if p.r != nil && len(p.src) == 0 && p.pos == 0 {
		if sr, ok := p.r.(*strings.Reader); ok && sr.Len() <= 512 {
			if sr.Len() > 0 {
				var buf [512]byte
				n, err := sr.Read(buf[:sr.Len()])
				if err != nil && err != io.EOF {
					return nil, err
				}
				p.src = string(buf[:n])
			}
		} else {
			b, err := io.ReadAll(p.r)
			if err != nil {
				return nil, err
			}
			p.src = string(b)
		}
		p.r = nil
	}
	return p.parseExpr()
}

func (p *Parser) skipWS() {
	for p.pos < len(p.src) && (p.src[p.pos] == ' ' || p.src[p.pos] == '\t' || p.src[p.pos] == '\n' || p.src[p.pos] == '\r') {
		p.pos++
	}
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func (p *Parser) scanIdent() (string, bool) {
	src, n, i := p.src, len(p.src), p.pos
	if i >= n {
		return "", false
	}
	if isIdentStart(src[i]) {
		i++
	} else if src[i] >= utf8.RuneSelf {
		r, w := utf8.DecodeRuneInString(src[i:])
		if !unicode.IsLetter(r) {
			return "", false
		}
		i += w
	} else {
		return "", false
	}
	for i < n {
		if isIdentStart(src[i]) || (src[i] >= '0' && src[i] <= '9') {
			i++
		} else if src[i] >= utf8.RuneSelf {
			r, w := utf8.DecodeRuneInString(src[i:])
			if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
				break
			}
			i += w
		} else {
			break
		}
	}
	lit := src[p.pos:i]
	p.pos = i
	return lit, true
}

func (p *Parser) scanNumber() (string, bool) {
	src, n, start, i, hasDigit := p.src, len(p.src), p.pos, p.pos, false
	for i < n && src[i] >= '0' && src[i] <= '9' {
		hasDigit, i = true, i+1
	}
	if i < n && src[i] == '.' {
		i++
		for i < n && src[i] >= '0' && src[i] <= '9' {
			hasDigit, i = true, i+1
		}
	}
	if !hasDigit {
		return "", false
	}
	if i < n && (src[i] == 'e' || src[i] == 'E') {
		j := i + 1
		if j < n && (src[j] == '+' || src[j] == '-') {
			j++
		}
		expStart := j
		for j < n && src[j] >= '0' && src[j] <= '9' {
			j++
		}
		if j > expStart {
			i = j
		}
	}
	p.pos = i
	return src[start:i], true
}

func (p *Parser) scanQuotedString() (lit string, hasEscape, ok bool) {
	src, start := p.src, p.pos
	for i := start + 1; i < len(src); i++ {
		switch src[i] {
		case '"':
			p.pos = i + 1
			return src[start : i+1], hasEscape, true
		case '\\':
			hasEscape, i = true, i+1
		case '\n':
			return "", false, false
		}
	}
	return "", false, false
}

func (p *Parser) nextToken() (Token, string) {
	if p.hasBuf {
		p.hasBuf = false
		return p.bufTok, p.bufLit
	}
	p.skipWS()
	src, n := p.src, len(p.src)
	if p.pos >= n {
		p.bufTok, p.bufLit = EOF, ""
		return EOF, ""
	}
	c, tok, lit := src[p.pos], ILLEGAL, ""
	switch c {
	case '(', ')':
		p.pos++
		if c == '(' {
			tok, lit = LPAREN, "("
		} else {
			tok, lit = RPAREN, ")"
		}
	case '-':
		start := p.pos
		p.pos++
		p.skipWS()
		if num, ok := p.scanNumber(); ok {
			tok = NUMBER
			if start+1 == p.pos-len(num) {
				lit = src[start:p.pos]
			} else {
				lit = "-" + num
			}
		} else {
			lit = "-"
		}
	case '{':
		p.pos++
		if name, segs, err := p.scanArg(); err != nil {
			lit = name
		} else if len(segs) > 0 {
			tok, lit, p.bufPath = PATH, name, segs
		} else {
			tok, lit = IDENT, name
		}
	case '[':
		p.pos++
		if arr, err := p.scanArrayLiteral(); err != nil {
			lit = err.Error()
		} else {
			tok, p.bufArr = ARRAY, arr
		}
	case '!', '=':
		p.pos++
		p.skipWS()
		if p.pos < n {
			next := src[p.pos]
			switch {
			case c == '=' && next == '=':
				p.pos, tok, lit = p.pos+1, EQ, "=="
			case c == '=' && next == '~':
				p.pos, tok, lit = p.pos+1, EREG, "=~"
			case c == '!' && next == '=':
				p.pos, tok, lit = p.pos+1, NEQ, "!="
			case c == '!' && next == '~':
				p.pos, tok, lit = p.pos+1, NEREG, "!~"
			default:
				lit = src[p.pos : p.pos+1]
			}
		}
	case '>', '<':
		p.pos++
		saved := p.pos
		p.skipWS()
		if p.pos < n && src[p.pos] == '=' {
			p.pos++
			if c == '>' {
				tok, lit = GTE, ">="
			} else {
				tok, lit = LTE, "<="
			}
		} else {
			p.pos = saved
			if c == '>' {
				tok, lit = GT, ">"
			} else {
				tok, lit = LT, "<"
			}
		}
	case '/':
		if end := strings.IndexByte(src[p.pos+1:], '/'); end >= 0 {
			tok, lit = STRING, src[p.pos:p.pos+end+2]
			p.pos += end + 2
		} else {
			p.pos = n
		}
	case '"':
		if raw, _, ok := p.scanQuotedString(); ok {
			tok, lit = STRING, raw
		}
	default:
		if (c >= '0' && c <= '9') || (c == '.' && p.pos+1 < n && src[p.pos+1] >= '0' && src[p.pos+1] <= '9') {
			if num, ok := p.scanNumber(); ok {
				tok, lit = NUMBER, num
			} else {
				p.pos, lit = p.pos+1, src[p.pos:p.pos+1]
			}
		} else if ident, ok := p.scanIdent(); ok {
			tok, lit = p.matchKeyword(ident)
		} else {
			p.pos, lit = p.pos+1, src[p.pos:p.pos+1]
		}
	}
	p.bufTok, p.bufLit = tok, lit
	return tok, lit
}

func (p *Parser) matchKeyword(ident string) (Token, string) {
	switch {
	case eqFoldASCII(ident, "and"):
		return AND, ident
	case eqFoldASCII(ident, "or"):
		return OR, ident
	case eqFoldASCII(ident, "xor"):
		return XOR, ident
	case eqFoldASCII(ident, "nand"):
		return NAND, ident
	case eqFoldASCII(ident, "in"):
		return IN, ident
	case eqFoldASCII(ident, "true"):
		return TRUE, ident
	case eqFoldASCII(ident, "false"):
		return FALSE, ident
	case eqFoldASCII(ident, "contains"):
		return CONTAINS, ident
	case eqFoldASCII(ident, "not"):
		saved := p.pos
		p.skipWS()
		if next, ok := p.scanIdent(); ok {
			if eqFoldASCII(next, "in") {
				return NOTIN, "NOT IN"
			}
			if eqFoldASCII(next, "contains") {
				return NOTCONTAINS, "NOT CONTAINS"
			}
		}
		p.pos = saved
	}
	return ILLEGAL, ident
}

func eqFoldASCII(s, lower string) bool {
	if len(s) != len(lower) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if (s[i] | 0x20) != lower[i] {
			return false
		}
	}
	return true
}

func (p *Parser) parseExpr() (Expr, error) {
	expr, err := p.parseUnaryExpr()
	if err != nil {
		return nil, err
	}
	for {
		op, tx := p.nextToken()
		if op == ILLEGAL {
			return nil, fmt.Errorf("ILLEGAL %s", tx)
		}
		if !op.isOperator() {
			p.hasBuf = true
			return expr, nil
		}
		rhs, err := p.parseUnaryExpr()
		if err != nil {
			return nil, err
		}
		if lhs, ok := expr.(*BinaryExpr); ok && lhs.Op.Precedence() <= op.Precedence() {
			expr = newBinaryExpr(lhs.Op, lhs.LHS, newBinaryExpr(op, lhs.RHS, rhs))
		} else {
			expr = newBinaryExpr(op, expr, rhs)
		}
	}
}

func (p *Parser) parseUnaryExpr() (Expr, error) {
	tok, lit := p.nextToken()
	switch tok {
	case LPAREN:
		p.depth++
		if p.depth > maxParenDepth {
			return nil, fmt.Errorf("maximum parenthesis nesting depth (%d) exceeded", maxParenDepth)
		}
		expr, err := p.parseExpr()
		p.depth--
		if err != nil {
			return nil, err
		}
		if t, _ := p.nextToken(); t != RPAREN {
			return nil, fmt.Errorf("missing )")
		}
		return &ParenExpr{Expr: expr}, nil
	case IDENT:
		return &VarRef{Val: lit}, nil
	case PATH:
		ref := &PathRef{Root: lit, Steps: p.bufPath}
		p.bufPath = nil
		return ref, nil
	case STRING:
		if len(lit) < 2 {
			return nil, fmt.Errorf("invalid string literal: %s", lit)
		}
		inner := lit[1 : len(lit)-1]
		if lit[0] == '"' && lit[len(lit)-1] == '"' && strings.IndexByte(inner, '\\') >= 0 {
			if unquoted, err := strconv.Unquote(lit); err == nil {
				return &StringLiteral{Val: unquoted}, nil
			}
		}
		return &StringLiteral{Val: inner}, nil
	case NUMBER:
		v, err := strconv.ParseFloat(lit, 64)
		if err != nil {
			return nil, fmt.Errorf("unable to parse number: %s", lit)
		}
		return &NumberLiteral{Val: v}, nil
	case TRUE:
		return trueExpr, nil
	case FALSE:
		return falseExpr, nil
	case ARRAY:
		arr := p.bufArr
		p.bufArr = nil
		return arr, nil
	}
	return nil, fmt.Errorf("parsing error: tok=%v, lit=%v", tok, lit)
}

func (p *Parser) scanArrayLiteral() (Expr, error) {
	p.skipWS()
	if p.pos >= len(p.src) {
		return nil, fmt.Errorf("unexpected EOF in array, missing ]")
	}
	first := p.src[p.pos]
	if first == ']' {
		p.pos++
		return nil, fmt.Errorf("empty slice not castable")
	}
	isStr := first == '"'
	if !isStr && first != '-' && (first < '0' || first > '9') {
		return nil, fmt.Errorf("unable to parse array")
	}
	var strs []string
	var nums []float64
	for count := 0; count < maxArrayLen; count++ {
		p.skipWS()
		if p.pos >= len(p.src) {
			return nil, fmt.Errorf("unexpected EOF in array, missing ]")
		}
		if isStr {
			if p.src[p.pos] != '"' {
				return nil, fmt.Errorf("the items in the array are not all string")
			}
			raw, esc, ok := p.scanQuotedString()
			if !ok {
				return nil, fmt.Errorf("unable to parse string in array")
			}
			if !esc {
				strs = append(strs, raw[1:len(raw)-1])
			} else {
				var s string
				if err := json.Unmarshal([]byte(raw), &s); err != nil {
					return nil, fmt.Errorf("unable to parse array: %s", err)
				}
				strs = append(strs, s)
			}
		} else {
			neg := p.src[p.pos] == '-'
			if neg {
				p.pos++
			}
			numStr, ok := p.scanNumber()
			if !ok {
				return nil, fmt.Errorf("the items in the array are not all number")
			}
			v, err := strconv.ParseFloat(numStr, 64)
			if err != nil {
				return nil, fmt.Errorf("unable to parse number in array: %s", err)
			}
			if neg {
				v = -v
			}
			nums = append(nums, v)
		}
		p.skipWS()
		if p.pos >= len(p.src) {
			return nil, fmt.Errorf("unexpected EOF in array, missing ]")
		}
		if p.src[p.pos] == ']' {
			p.pos++
			if isStr {
				return NewSliceStringLiteral(strs), nil
			}
			return NewSliceNumberLiteral(nums), nil
		}
		if p.src[p.pos] != ',' {
			return nil, fmt.Errorf("expected ',' or ']' in array")
		}
		p.pos++
	}
	return nil, fmt.Errorf("parsing error: no ] found in array syntax")
}

func (p *Parser) scanArg() (string, []PathStep, error) {
	src, n := p.src, len(p.src)
	var b strings.Builder
	first, sep := true, ""
	for {
		p.skipWS()
		if p.pos >= n {
			return b.String(), nil, fmt.Errorf("unexpected EOF in variable reference, missing }")
		}
		atCount, atStart := 0, p.pos
		for p.pos < n && src[p.pos] == '@' {
			atCount++
			p.pos++
			p.skipWS()
		}
		identStart := p.pos
		part, ok := p.scanIdent()
		if !ok && !first {
			part, ok = p.scanNumber()
		}
		if !ok {
			return b.String(), nil, fmt.Errorf("args error")
		}
		if atCount > 0 {
			if identStart == atStart+atCount {
				part = src[atStart:p.pos]
			} else {
				part = strings.Repeat("@", atCount) + part
			}
		}
		p.skipWS()
		if p.pos >= n {
			return part, nil, fmt.Errorf("unexpected EOF in variable reference, missing }")
		}
		c := src[p.pos]
		if first && (c == '.' || c == '[') {
			p.pos++
			segs, err := p.scanPathSegments(c)
			return part, segs, err
		}
		if first && c == '}' {
			p.pos++
			saved := p.pos
			p.skipWS()
			if p.pos >= n || src[p.pos] != '{' {
				p.pos = saved
				return part, nil, nil
			}
			p.pos++
			b.Grow(len(part) + 16)
			b.WriteString(part)
			first, sep = false, "."
			continue
		}
		if first {
			b.Grow(len(part) + 16)
			first = false
		}
		b.WriteString(sep)
		b.WriteString(part)
		switch c {
		case '-':
			p.pos++
			sep = "-"
		case '}':
			p.pos++
			saved := p.pos
			p.skipWS()
			if p.pos < n && src[p.pos] == '{' {
				p.pos++
				sep = "."
				continue
			}
			p.pos = saved
			return b.String(), nil, nil
		default:
			return b.String(), nil, fmt.Errorf("args error")
		}
	}
}

func (p *Parser) scanPathSegments(delim byte) ([]PathStep, error) {
	segs := make([]PathStep, 0, 1)
	for {
		p.skipWS()
		if p.pos >= len(p.src) {
			return nil, fmt.Errorf("unexpected EOF in path expression")
		}
		if delim == '.' {
			key, ok := p.scanIdent()
			if !ok {
				return nil, fmt.Errorf("expected identifier after '.'")
			}
			segs = append(segs, PathStep{Key: key})
		} else {
			idx, err := p.scanIndex()
			if err != nil {
				return nil, err
			}
			segs = append(segs, PathStep{IsIndex: true, Index: idx})
		}
		p.skipWS()
		if p.pos >= len(p.src) {
			return nil, fmt.Errorf("unexpected EOF in path expression")
		}
		c := p.src[p.pos]
		if c == '}' {
			p.pos++
			return segs, nil
		}
		if c != '.' && c != '[' {
			return nil, fmt.Errorf("unexpected token in path expression: %q", p.src[p.pos:p.pos+1])
		}
		delim, p.pos = c, p.pos+1
	}
}

func (p *Parser) scanIndex() (int, error) {
	src, n := p.src, len(p.src)
	p.skipWS()
	if p.pos >= n {
		return 0, fmt.Errorf("unexpected EOF in array index")
	}
	if src[p.pos] == ']' {
		return 0, fmt.Errorf("empty array index")
	}
	neg := src[p.pos] == '-'
	if neg {
		p.pos++
		p.skipWS()
	}
	start := p.pos
	for p.pos < n && src[p.pos] >= '0' && src[p.pos] <= '9' {
		p.pos++
	}
	if p.pos == start {
		return 0, fmt.Errorf("invalid array index")
	}
	digits := src[start:p.pos]
	p.skipWS()
	if p.pos >= n || src[p.pos] != ']' {
		return 0, fmt.Errorf("invalid array index")
	}
	p.pos++
	if neg {
		digits = "-" + digits
	}
	idx, err := strconv.Atoi(digits)
	if err != nil {
		return 0, fmt.Errorf("invalid array index %q", digits)
	}
	return idx, nil
}
