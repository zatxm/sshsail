package toolbox

import (
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
)

var (
	calcSymbols   = strings.NewReplacer("×", "*", "÷", "/", "−", "-", "（", "(", "）", ")", "％", "%", "√", "sqrt")
	errExpression = errors.New("算式有误")
	errDomain     = errors.New("超出计算范围")
	errZero       = errors.New("除数不能为零")
)

type expression struct {
	rest, repeat string
	radians      bool
}

// Keep decimal arithmetic exact. Only scientific functions need floating point.
func calculate(input string, radians bool) (string, string, error) {
	if len(input) > 1024 {
		return "", "", errors.New("输入内容过长")
	}
	p := expression{rest: calcSymbols.Replace(input), radians: radians}
	x, err := p.parse(1)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(p.rest) != "" {
		return "", "", errExpression
	}
	places, exact := x.FloatPrec()
	if !exact {
		places = 14 + max(0, len(x.Denom().String())-len(new(big.Int).Abs(x.Num()).String()))
		return strings.TrimRight(strings.TrimRight(x.FloatString(places), "0"), "."), p.repeat, nil
	}
	return x.FloatString(places), p.repeat, nil
}

func (p *expression) take(s string) bool {
	p.rest = strings.TrimLeft(p.rest, " \t\n\r")
	var ok bool
	p.rest, ok = strings.CutPrefix(p.rest, s)
	return ok
}

func (p *expression) parse(minPrec int) (*big.Rat, error) {
	var x *big.Rat
	var err error
	negative := p.take("-")
	if negative || p.take("+") {
		// Sign is handled separately from exponentiation, so -2^2 is -4.
		x, err = p.parse(3)
		if err == nil && negative {
			x.Neg(x)
		}
	} else {
		x, err = p.atom()
	}
	if err != nil {
		return nil, err
	}
	if p.take("!") {
		if !x.IsInt() || x.Sign() < 0 || x.Cmp(big.NewRat(170, 1)) > 0 {
			return nil, errDomain
		}
		x.SetInt(new(big.Int).MulRange(1, x.Num().Int64()))
	}
	if p.take("%") {
		x.Quo(x, big.NewRat(100, 1))
		p.rest = strings.TrimSpace(p.rest)
	}
	for len(p.rest) > 0 {
		op, prec := p.rest[0], 0
		switch op {
		case '+', '-':
			prec = 1
		case '*', '/':
			prec = 2
		case '^', '#':
			prec = 3
		}
		if prec < minPrec {
			break
		}
		start := p.rest
		p.rest = p.rest[1:]
		next := prec + 1
		if op == '^' {
			next = prec
		}
		y, err := p.parse(next)
		if err != nil {
			return nil, err
		}
		part := strings.TrimSpace(start[:len(start)-len(p.rest)])
		if minPrec == 1 {
			p.repeat = part
		}
		// 200 + 10% adds ten percent of 200, while 200 * 10% multiplies by 0.1.
		if prec == 1 && strings.HasSuffix(part, "%") {
			y.Mul(y, x)
		}
		switch op {
		case '+':
			x.Add(x, y)
		case '-':
			x.Sub(x, y)
		case '*':
			x.Mul(x, y)
		case '/':
			if y.Sign() == 0 {
				return nil, errZero
			}
			x.Quo(x, y)
		case '^', '#':
			base, _ := x.Float64()
			exp, _ := y.Float64()
			sign := 1.0
			if op == '#' { // nth root
				if exp == 0 {
					return nil, errDomain
				}
				if base < 0 && y.IsInt() && y.Num().Bit(0) == 1 {
					base, sign = -base, -1
				}
				exp = 1 / exp
			}
			x, err = scientificValue(sign * math.Pow(base, exp))
			if err != nil {
				return nil, err
			}
		}
	}
	return x, nil
}

func (p *expression) atom() (*big.Rat, error) {
	if p.take("π") {
		return scientificValue(math.Pi)
	}
	if p.take("e") {
		return scientificValue(math.E)
	}
	i := 0
	for i < len(p.rest) && p.rest[i] >= 'a' && p.rest[i] <= 'z' {
		i++
	}
	name := p.rest[:i]
	p.rest = p.rest[i:]
	if p.take("(") {
		previous := p.repeat
		x, err := p.parse(1)
		p.repeat = previous
		if err != nil {
			return nil, err
		}
		if !p.take(")") {
			return nil, errExpression
		}
		if name == "" {
			return x, nil
		}
		v, _ := x.Float64()
		angle := 1.0
		if !p.radians {
			angle = math.Pi / 180
		}
		switch name {
		case "sin":
			v = math.Sin(v * angle)
		case "cos":
			v = math.Cos(v * angle)
		case "tan":
			if math.Abs(math.Cos(v*angle)) < 1e-14 {
				return nil, errDomain
			}
			v = math.Tan(v * angle)
		case "asin":
			v = math.Asin(v) / angle
		case "acos":
			v = math.Acos(v) / angle
		case "atan":
			v = math.Atan(v) / angle
		case "sinh":
			v = math.Sinh(v)
		case "cosh":
			v = math.Cosh(v)
		case "tanh":
			v = math.Tanh(v)
		case "asinh":
			v = math.Asinh(v)
		case "acosh":
			v = math.Acosh(v)
		case "atanh":
			v = math.Atanh(v)
		case "ln":
			v = math.Log(v)
		case "log":
			v = math.Log10(v)
		case "logtwo":
			v = math.Log2(v)
		case "sqrt":
			v = math.Sqrt(v)
		case "cbrt":
			v = math.Cbrt(v)
		default:
			return nil, errExpression
		}
		if (name == "sin" || name == "cos" || name == "tan") && math.Abs(v) < 1e-14 {
			v = 0
		}
		return scientificValue(v)
	}
	if name != "" {
		return nil, errExpression
	}
	for i < len(p.rest) && (p.rest[i] >= '0' && p.rest[i] <= '9' || p.rest[i] == '.') {
		i++
	}
	x, ok := new(big.Rat).SetString(p.rest[:i])
	if !ok {
		return nil, errExpression
	}
	p.rest = p.rest[i:]
	return x, nil
}

func scientificValue(v float64) (*big.Rat, error) {
	x, ok := new(big.Rat).SetString(strconv.FormatFloat(v, 'g', 15, 64))
	if !ok {
		return nil, errDomain
	}
	return x, nil
}
