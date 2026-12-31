package toolbox

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Calculator holds only the state of the open toolbox tab.
type Calculator struct {
	Input, Previous string
	Radians         bool
	Err             error
	repeat, memory  string
	replaceEntry    bool
}

// Last operand, including a sign or a parenthesized function.
func operandStart(s string) int {
	level := 0
	for i := len(s) - 1; i >= 0; i-- {
		switch s[i] {
		case ')':
			level++
		case '(':
			if level == 0 {
				return i + 1
			}
			level--
		case '+', '-', '*', '/', '^', '#':
			if level == 0 && !(s[i] == '-' && (i == 0 || strings.ContainsRune("(+-*/^#", rune(s[i-1])))) {
				return i + 1
			}
		}
	}
	return 0
}

func (c *Calculator) ClearKey() string {
	if c.Previous == "" && c.Input != "" && operandStart(c.Input) < len(c.Input) {
		return "C"
	}
	return "AC"
}

func (c *Calculator) Press(key string) {
	key = calcSymbols.Replace(key)
	s := c.Input
	switch key {
	case "mc":
		c.memory = ""
		return
	case "m+", "m-":
		if s == "" {
			return
		}
		value, _, err := calculate("("+c.memoryOrZero()+")"+key[1:]+"("+s+")", c.Radians)
		if err == nil {
			c.memory = value
			c.replaceEntry = true
		}
		c.Err = err
		return
	}
	if key == "AC" || key == "C" && operandStart(s) == 0 {
		*c = Calculator{Radians: c.Radians, memory: c.memory}
		return
	}
	if key == "=" {
		c.Err = nil
		if s == "" {
			s = "0"
		}
		if n := strings.Count(s, "(") - strings.Count(s, ")"); n > 0 {
			s += strings.Repeat(")", n)
		}
		value, repeat, err := calculate(s, c.Radians)
		if err == nil && repeat == "" && c.repeat != "" {
			s += c.repeat
			value, repeat, err = calculate(s, c.Radians)
		}
		if err != nil {
			c.Err = err
			return
		}
		c.Input, c.Previous, c.repeat = value, s, repeat
		return
	}
	digit := len(key) == 1 && key[0] >= '0' && key[0] <= '9'
	if digit || key == "." || key == "π" || key == "e" || key == "(" {
		if c.Previous != "" || c.Err != nil {
			s = ""
		} else if c.replaceEntry {
			s = s[:operandStart(s)]
		}
	}
	c.replaceEntry = false
	if !digit && key != "." {
		c.repeat = ""
	}
	c.Previous, c.Err = "", nil
	i := operandStart(s)
	operand := s[i:]
	switch key {
	case "mr", "Rand":
		value := c.memoryOrZero()
		if key == "Rand" {
			value = strconv.FormatFloat(rand.Float64(), 'f', -1, 64)
		}
		s = s[:i] + value
		c.replaceEntry = true
	case "C":
		s = s[:i]
	case "Backspace":
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
		if size > 0 && strings.HasSuffix(c.Input, "(") {
			s = strings.TrimRight(s, "abcdefghijklmnopqrstuvwxyz")
		}
	case "±":
		if strings.HasPrefix(operand, "-") {
			s = s[:i] + operand[1:]
		} else {
			s = s[:i] + "-" + operand
		}
	case "+", "-", "*", "/", "^", "#", "EE":
		if s == "" && key != "-" {
			s = "0"
		}
		if s != "" && i == len(s) && !strings.HasSuffix(s, "(") && !(key == "-" && strings.ContainsAny(s[len(s)-1:], "*/^#")) {
			s = s[:len(s)-1]
		}
		if key == "EE" {
			key = "*10^"
		}
		s += key
	case ".":
		if strings.ContainsAny(operand, ".πe)%!") {
			return
		}
		if operand == "" || operand == "-" {
			s += "0"
		}
		s += "."
	case ")":
		if operand != "" && strings.Count(s, "(") > strings.Count(s, ")") {
			s += ")"
		}
	case "π", "e", "(":
		if operand != "" && operand != "-" {
			s += "*"
		}
		s += key
	case "%", "!":
		if operand != "" && !strings.HasSuffix(s, key) {
			s += key
		}
	case "^2", "^3":
		if operand != "" {
			if strings.HasPrefix(operand, "-") {
				s = s[:i] + "(" + operand + ")"
			}
			s = s[:i] + "(" + s[i:] + key + ")"
		}
	case "1/x":
		if operand != "" {
			s = s[:i] + "(1/" + operand + ")"
		}
	case "10^", "e^", "2^":
		if operand == "" {
			s += key
		} else {
			s = s[:i] + key + "(" + operand + ")"
		}
	default:
		if digit {
			if operand == "0" || operand == "-0" {
				s = s[:len(s)-1]
			}
			if strings.HasSuffix(s, ")") || strings.HasSuffix(s, "π") || strings.HasSuffix(s, "e") || strings.HasSuffix(s, "!") || strings.HasSuffix(s, "%") {
				s += "*"
			}
			s += key
		} else {
			s = s[:i] + key + "(" + operand
			if operand != "" {
				s += ")"
			}
		}
	}
	if len(s) > 1024 {
		c.Err = errExpression
		return
	}
	c.Input = s
}

func (c *Calculator) memoryOrZero() string {
	if c.memory == "" {
		return "0"
	}
	return c.memory
}
