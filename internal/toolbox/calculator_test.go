package toolbox

import (
	"strconv"
	"strings"
	"testing"
)

func TestCalculatorArithmetic(t *testing.T) {
	for expr, want := range map[string]string{
		"0.1+0.2": "0.3", "1÷3×3": "1", "2+3*4": "14", "200 + 10%": "220", "200-10%": "180",
		"2^3^2": "512", "(-2)^2": "4", "-2^2": "-4", "2^-3": "0.125", "(3+2)!": "120", "0!": "1",
		"ln(e)": "1", "log(1000)": "3", "logtwo(8)": "3", "sin(30)": "0.5", "tan(45)": "1",
		"cos(90)": "0", "asin(0.5)": "30", "acos(0)": "90", "atan(1)": "45",
		"sqrt(4)+cbrt(-8)": "0", "27#3": "3", "(-32)#5": "-2", "sinh(0)+cosh(0)+tanh(0)": "1",
		"asinh(0)+acosh(1)+atanh(0)": "0", "3.5 × ( 0.2 + .8 )": "3.5",
	} {
		if got, _, err := calculate(expr, false); err != nil || got != want {
			t.Errorf("%s = %s (%v), want %s", expr, got, err, want)
		}
	}
	for _, expr := range []string{"", ".", "1 / 0", "tan(90)", "sqrt(-1)", "log(0)", "1#0", "(-9)#2", "171!", "(-3)!", "unknown(1)", "1.2.3", "(2+3", "10^400", strings.Repeat("1", 1025)} {
		if _, _, err := calculate(expr, false); err == nil {
			t.Errorf("accepted %s", expr)
		}
	}
}

func TestCalculatorKeys(t *testing.T) {
	var c Calculator
	press := func(keys, want string) {
		t.Helper()
		for _, s := range strings.Fields(keys) {
			c.Press(s)
		}
		if c.Input != want || c.Err != nil {
			t.Errorf("%s -> %q (%v), want %s", keys, c.Input, c.Err, want)
		}
	}
	press("1 0 0 + 1 5 % =", "115")
	press("1 5 0 =", "172.5")
	press("AC 1 × 2 = = =", "8")
	press("AC 2 + 8 C 4 =", "6")
	press("AC 1 . 2 . 5 + . 5 =", "1.75")
	press("AC 1 0 ÷ 2 = + 1 =", "6")
	press("AC 2 ± ^2 =", "4")
	press("AC 3 ^3 =", "27")
	press("AC 2 7 # 3 =", "3")
	press("AC 2 EE - 3 =", "0.002")
	press("AC 3 0 sin =", "0.5")
	press("AC sin 3 0 =", "0.5")
	press("AC 1 6 sqrt = 1/x =", "0.25")
	press("AC 1 0 m+ AC 3 m- AC 2 + mr =", "9")
	press("mc AC mr", "0")
	press("AC 1 m+ 2 m+ mr =", "3")
	press("AC 4 ^2 sqrt =", "4")
	press("AC 2 ( 3 + 4 ) =", "14")
	press("AC 2 3 Backspace + π Backspace 3 =", "5")
	c.Radians = true
	press("AC sin π ÷ 6 =", "0.5")
	c.Press("AC")
	for _, k := range []string{"1", "/", "0", "="} {
		c.Press(k)
	}
	if c.Err != errZero {
		t.Fatal("missing division by zero")
	}
	press("Backspace 2 =", "0.5")
	c.Press("Rand")
	if n, err := strconv.ParseFloat(c.Input, 64); err != nil || n < 0 || n >= 1 {
		t.Fatal(c.Input)
	}
}
