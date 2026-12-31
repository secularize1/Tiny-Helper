package main

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// Optional exact arithmetic: no evaluation of code, names, functions,
// programs, files, or network calls. Bounds apply to every intermediate.
const calculatorSchema = `{"type":"function","function":{"name":"calculate","description":"Exact numeric arithmetic for data totals; batch independent expressions using + - * / and parentheses. No code, variables, file or command access.","parameters":{"type":"object","properties":{"expressions":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":16}},"required":["expressions"],"additionalProperties":false}}}`

func wantsCalculator(prompt string) bool {
	p := strings.ToLower(prompt)
	for _, deny := range []string{"不要使用计算器", "不用计算器", "不使用计算器", "不要调用计算工具", "without a calculator", "no calculator", "don't use a calculator", "do not use a calculator"} {
		if strings.Contains(p, deny) {
			return false
		}
	}
	for _, cue := range []string{"计算", "求和", "总金额", "合计", "小计", "总数", "算每", "calculate", "compute", "sum the", "sum of", "subtotal", "total amount", "arithmetic"} {
		if strings.Contains(p, cue) {
			return true
		}
	}
	return false
}

// A small four-operation parser is intentionally separate from Go or script
// evaluation. It accepts only decimal numerals and arithmetic punctuation;
// bounded length, nesting, operations and intermediate integers.
type arithmeticParser struct {
	text              string
	pos, nodes, depth int
}

func (p *arithmeticParser) peek() byte {
	for p.pos < len(p.text) && strings.ContainsRune(" \t\r\n", rune(p.text[p.pos])) {
		p.pos++
	}
	if p.pos == len(p.text) {
		return 0
	}
	return p.text[p.pos]
}
func (p *arithmeticParser) count() error {
	p.nodes++
	if p.nodes > 160 {
		return errors.New("arithmetic expression too complex")
	}
	return nil
}
func bounded(v *big.Rat) (*big.Rat, error) {
	if v.Num().BitLen() > 2048 || v.Denom().BitLen() > 2048 {
		return nil, errors.New("arithmetic result too large")
	}
	return v, nil
}
func (p *arithmeticParser) atom() (*big.Rat, error) {
	if err := p.count(); err != nil {
		return nil, err
	}
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > 64 {
		return nil, errors.New("arithmetic nesting too deep")
	}
	switch c := p.peek(); c {
	case '+', '-':
		p.pos++
		v, e := p.atom()
		if e != nil {
			return nil, e
		}
		if c == '-' {
			v.Neg(v)
		}
		return v, nil
	case '(':
		p.pos++
		v, e := p.expr()
		if e != nil {
			return nil, e
		}
		if p.peek() != ')' {
			return nil, errors.New("unbalanced arithmetic parentheses")
		}
		p.pos++
		return v, nil
	default:
		start := p.pos
		dot := -1
		digits := 0
		for p.pos < len(p.text) {
			b := p.text[p.pos]
			if b >= '0' && b <= '9' {
				digits++
				p.pos++
				continue
			}
			if b == '.' && dot < 0 {
				dot = p.pos
				p.pos++
				continue
			}
			break
		}
		if digits == 0 || p.pos-start > 64 {
			return nil, errors.New("only bounded decimal numbers and + - * / parentheses are allowed")
		}
		literal := p.text[start:p.pos]
		n, ok := new(big.Int).SetString(strings.ReplaceAll(literal, ".", ""), 10)
		if !ok {
			return nil, errors.New("invalid decimal literal")
		}
		den := big.NewInt(1)
		if dot >= 0 {
			den.Exp(big.NewInt(10), big.NewInt(int64(p.pos-dot-1)), nil)
		}
		return bounded(new(big.Rat).SetFrac(n, den))
	}
}
func (p *arithmeticParser) term() (*big.Rat, error) {
	a, e := p.atom()
	if e != nil {
		return nil, e
	}
	for {
		op := p.peek()
		if op != '*' && op != '/' {
			return a, nil
		}
		if e = p.count(); e != nil {
			return nil, e
		}
		p.pos++
		b, e := p.atom()
		if e != nil {
			return nil, e
		}
		if op == '*' {
			a.Mul(a, b)
		} else {
			if b.Sign() == 0 {
				return nil, errors.New("division by zero")
			}
			a.Quo(a, b)
		}
		if _, e = bounded(a); e != nil {
			return nil, e
		}
	}
}
func (p *arithmeticParser) expr() (*big.Rat, error) {
	a, e := p.term()
	if e != nil {
		return nil, e
	}
	for {
		op := p.peek()
		if op != '+' && op != '-' {
			return a, nil
		}
		if e = p.count(); e != nil {
			return nil, e
		}
		p.pos++
		b, e := p.term()
		if e != nil {
			return nil, e
		}
		if op == '+' {
			a.Add(a, b)
		} else {
			a.Sub(a, b)
		}
		if _, e = bounded(a); e != nil {
			return nil, e
		}
	}
}
func exactExpression(expr string) (*big.Rat, error) {
	if len(expr) == 0 || len(expr) > 512 {
		return nil, errors.New("each expression must contain 1–512 bytes")
	}
	p := arithmeticParser{text: expr}
	v, e := p.expr()
	if e != nil {
		return nil, e
	}
	if p.peek() != 0 || p.pos != len(expr) {
		return nil, errors.New("unexpected arithmetic character; no code or functions are allowed")
	}
	return bounded(v)
}

func exactResult(v *big.Rat) string {
	if v.IsInt() {
		return v.Num().String()
	}
	// Prefer an exact finite decimal for currency; otherwise return a fraction.
	den := new(big.Int).Set(v.Denom())
	one := big.NewInt(1)
	counters := [2]int{}
	for i, p := range []int64{2, 5} {
		factor := big.NewInt(p)
		for {
			q, r := new(big.Int), new(big.Int)
			q.QuoRem(den, factor, r)
			if r.Sign() != 0 {
				break
			}
			den = q
			counters[i]++
		}
	}
	places := max(counters[0], counters[1])
	if den.Cmp(one) == 0 && places <= 64 {
		return strings.TrimRight(strings.TrimRight(v.FloatString(places), "0"), ".")
	}
	return v.RatString()
}

func calculateExpressions(expressions []string) string {
	if len(expressions) < 1 || len(expressions) > 16 {
		return "ERROR: calculate needs 1–16 expressions"
	}
	total := 0
	for _, expr := range expressions {
		total += len(expr)
	}
	if total > 2048 {
		return "ERROR: calculation batch too long; split into smaller numeric batches"
	}
	results := make([]string, 0, len(expressions))
	for i, expr := range expressions {
		value, err := exactExpression(expr)
		if err != nil {
			return fmt.Sprintf("ERROR: expression %d: %s. No results committed; submit corrected numeric expressions.", i+1, err)
		}
		results = append(results, fmt.Sprintf("%d. %s = %s", i+1, strings.TrimSpace(expr), exactResult(value)))
	}
	return "OK: exact arithmetic (no command execution)\n" + strings.Join(results, "\n")
}
