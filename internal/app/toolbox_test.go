package app

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

const (
	cbcFixtureKey   = "sample-test-key!"
	cbcFixtureIV    = "sample-aes-iv!! "
	cbcFixtureHex   = "3e92b724f17945bc18cb8b410265d433991f72ae5839ec163387477213a95b88"
	cbcFixturePlain = "CBC round trip / 模拟数据\n"
)

const (
	navicatFixtureHex   = "E035CBBCE7A88BEF2B39DDB667D02CC19656630050EA4249BE1BCEC1263994AF45878ACBA22B27E932CA0513D40E0530"
	navicatFixturePlain = "Navicat recovery test 2026! 中文"
)

func TestToolboxRegexXMLAndQRPanels(t *testing.T) {
	a := &workspace{w: &fego.Window{}, uiTyping: true}
	a.build()
	a.openToolbox()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: 1000, Scale: 1}}
	v := a.doc.Mount(h)
	a.view = v
	defer v.Close()
	v.Event(fego.Event{Kind: fego.Paint})
	act := func(label, action, value string) {
		t.Helper()
		node := h.node(label)
		if node.ID == 0 {
			t.Fatalf("missing %q", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: node.ID, Action: action, Text: value})
		v.Event(fego.Event{Kind: fego.Paint})
	}
	hasResult := func(text string) bool {
		return slices.ContainsFunc(h.nodes, func(n fego.AccessNode) bool { return n.Label == "结果" && n.Value == text })
	}
	act("工具", "press", "")
	jsonOption, xmlOption := h.node("JSON"), h.node("XML")
	if jsonOption.ID == 0 || xmlOption.ID == 0 || jsonOption.Bounds.Max.Y != xmlOption.Bounds.Min.Y {
		t.Fatal("XML should be visible immediately below JSON in the toolbox menu")
	}
	act("XML", "press", "")
	act("输入文本", "setValue", "<root><child/></root>")
	act("格式化", "press", "")
	if !hasResult("<root>\n  <child/>\n</root>") {
		t.Fatal("XML toolbox did not format the input")
	}
	act("工具", "select", strconv.Itoa(slices.Index(toolboxTools[:], "正则表达式测试")))
	act("常用正则表达式", "select", "1")
	act("测试文本", "setValue", "邮箱 USER@example.org")
	act("测试", "press", "")
	if !hasResult("USER@example.org") {
		t.Fatal("email preset did not produce a match")
	}
	act("常用正则表达式", "select", "4")
	act("测试文本", "setValue", "::ffff:192.0.2.1")
	act("测试", "press", "")
	if !hasResult("::ffff:192.0.2.1") {
		t.Fatal("IPv6 preset did not match the address")
	}
	act("正则表达式（Go / RE2）", "setValue", `(?P<letter>[ab])([0-9]+)?`)
	act("测试文本", "setValue", "页 a12 b")
	act("测试", "press", "")
	act(`2, [8, 9), "b"`, "select", "")
	if !hasResult("b\n捕获组1 (letter)  \"b\"\n捕获组2  未匹配") {
		t.Fatal("Unicode offsets or optional captures were lost")
	}
	act("正则表达式（Go / RE2）", "setValue", "[")
	act("测试", "press", "")
	if h.node("匹配结果").ID != 0 || !slices.ContainsFunc(h.nodes, func(n fego.AccessNode) bool {
		return strings.HasPrefix(n.Label, "正则表达式无效")
	}) {
		t.Fatal("invalid regular expression did not clear the prior results and show its error")
	}
	act("工具", "select", strconv.Itoa(slices.Index(toolboxTools[:], "二维码解析")))
	if h.node("选择图片").ID == 0 || h.node("复制结果").ID == 0 || !hasResult("") {
		t.Fatal("QR toolbox did not show the image picker and an empty result")
	}
}

func TestToolboxIPv6Pattern(t *testing.T) {
	pattern := regexp.MustCompile(regexIPv6)
	valid := "2001:db8:0000:00a0:0:0:0:1\n2001:db8::1\n::\nfe80::1%eth0\n::ffff:192.0.2.1\n1:2:3:4:5:6:192.0.2.1\n2001:db8::"
	invalid := "2001:::1\n2001::1::2\n1:2:3:4:5:6:7:8:9\n::ffff:192.0.2.256\nexample:2001:db8::1"
	if got := pattern.FindAllString(valid+"\n"+invalid, -1); !slices.Equal(got, strings.Split(valid, "\n")) {
		t.Fatalf("unexpected IPv6 matches: %q", got)
	}
}

func TestToolboxTabAndCopyPassword(t *testing.T) {
	a := &workspace{w: &fego.Window{}, uiTyping: true}
	a.build()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: minWindowHeight, Scale: 1}}
	v := a.doc.Mount(h)
	a.view = v
	defer v.Close()
	inputNode := func(label string) fego.AccessNode {
		for _, node := range h.nodes {
			if node.Role == "input" && node.Label == label {
				return node
			}
		}
		return fego.AccessNode{}
	}
	act := func(label, action, value string) {
		t.Helper()
		n := h.node(label)
		if action == "setValue" {
			n = inputNode(label)
		}
		if n.ID == 0 {
			t.Fatalf("missing %q", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: value})
		v.Event(fego.Event{Kind: fego.Paint})
	}
	a.openSettings()
	v.Event(fego.Event{Kind: fego.Paint})
	act("工具箱", "press", "")
	tool := a.selectedTab()
	act("工具箱", "press", "")
	if tool == nil || !a.isToolboxTab(tool) || a.selectedTab() != tool || !slices.Equal(a.tabs, []*tab{&a.preferences.tab, tool}) {
		t.Fatal("sidebar must open one independent toolbox tab")
	}
	checkInline := func(field, button string, captionInset int) {
		t.Helper()
		edit, action := h.node(field).Bounds, h.node(button).Bounds
		if edit.Empty() || action.Empty() || action.Min.X < edit.Max.X || action.Min.Y != edit.Min.Y+captionInset || action.Max.Y != edit.Max.Y {
			t.Fatalf("%s and %s are not aligned: %v %v", field, button, edit, action)
		}
	}
	act("工具", "select", "3")
	checkInline("密码", "加密", 0)
	checkInline("密码", "解密", 0)
	act("工具", "select", strconv.Itoa(toolboxPasswordTool))
	checkInline("密码长度", "生成密码", 10)
	end, button := h.node("密码长度").Bounds.Max.X, h.node("生成密码").Bounds
	for _, label := range []string{"小写字母", "大写字母", "数字", "符号"} {
		rect := h.node(label).Bounds
		if rect.Min.X <= end || rect.Max.X >= button.Min.X || rect.Min.Y+rect.Max.Y != button.Min.Y+button.Max.Y {
			t.Fatalf("password option %s is not inline: %v, button %v", label, rect, button)
		}
		end = rect.Max.X
	}
	act("符号", "press", "")
	resize := func(width int) {
		h.Width = width
		v.Event(fego.Event{Kind: fego.Resize})
		v.Event(fego.Event{Kind: fego.Paint})
		a.layoutTerminal()
		v.Event(fego.Event{Kind: fego.Paint})
	}
	resize(580)
	if h.node("符号").Bounds.Min.Y <= h.node("小写字母").Bounds.Min.Y || h.node("符号").Checked {
		t.Fatal("narrow toolbox should wrap password options and retain checked state")
	}
	resize(minWindowWidth)
	if h.node("小写字母").Bounds.Min.Y != h.node("符号").Bounds.Min.Y || h.node("符号").Checked {
		t.Fatal("wider toolbox should restore one row and retain checked state")
	}
	act("符号", "press", "")
	act("密码长度", "setValue", "36")
	act("生成密码", "press", "")
	var password fego.AccessNode
	for _, n := range h.nodes {
		if n.Label == "结果" && n.Value != "" {
			password = n
		}
	}
	if len(password.Value) != 36 || !strings.ContainsAny(password.Value, "abcdefghijklmnopqrstuvwxyz") ||
		!strings.ContainsAny(password.Value, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") || !strings.ContainsAny(password.Value, "0123456789") ||
		!strings.ContainsAny(password.Value, "!@#$%^&*()-_=+[]{}:,.?") {
		t.Fatal("password did not match the chosen length and character types")
	}
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: password.ID, Action: "focus"})
	a.Event(fego.Event{Kind: fego.KeyDown, Control: true, Key: "a"})
	a.Event(fego.Event{Kind: fego.KeyDown, Control: true, Key: "c"})
	if h.Clipboard() != password.Value {
		t.Fatal("cannot select and copy the password result")
	}
	a.openSettings()
	a.openToolbox()
	v.Event(fego.Event{Kind: fego.Paint})
	if h.node("密码长度").Value != "36" || a.selectedTab() != tool {
		t.Fatal("switching tabs lost toolbox state")
	}
	act("工具", "select", strconv.Itoa(slices.Index(toolboxTools[:], "OpenSSL加解密")))
	checkInline("算法", "密文格式", 0)
	key := inputNode("密钥")
	iv := h.node("IV（16字节）").Bounds
	eye := h.node("显示密钥").Bounds
	groupIndex := slices.IndexFunc(h.nodes, func(n fego.AccessNode) bool { return n.ID == key.Parent })
	if groupIndex < 0 || iv.Empty() || eye.Empty() {
		t.Fatal("missing OpenSSL key, visibility button or IV field")
	}
	keyFrame := h.nodes[groupIndex].Bounds
	if keyFrame.Max.X >= iv.Min.X || keyFrame.Min.Y != iv.Min.Y || keyFrame.Max.Y != iv.Max.Y ||
		eye.Min.Y+eye.Max.Y != key.Bounds.Min.Y+key.Bounds.Max.Y {
		t.Fatalf("OpenSSL key and IV fields are not aligned: %v %v", keyFrame, iv)
	}
	act("密文格式", "select", "1")
	act("密钥", "setValue", cbcFixtureKey)
	act("IV（16字节）", "setValue", cbcFixtureIV)
	act("明文或密文", "setValue", cbcFixturePlain)
	act("加密", "press", "")
	if !slices.ContainsFunc(h.nodes, func(n fego.AccessNode) bool { return n.Label == "结果" && n.Value == cbcFixtureHex }) {
		t.Fatal("OpenSSL form did not produce the expected hexadecimal ciphertext")
	}
	act("明文或密文", "setValue", cbcFixtureHex)
	act("解密", "press", "")
	if !slices.ContainsFunc(h.nodes, func(n fego.AccessNode) bool { return n.Label == "结果" && n.Value == cbcFixturePlain }) {
		t.Fatal("OpenSSL form did not preserve the IV or show the result")
	}
	act("工具", "select", strconv.Itoa(slices.Index(toolboxTools[:], "Navicat")))
	checkInline("Navicat密文", "解密", 10)
	if inputNode("密钥").ID != 0 || inputNode("IV（16字节）").ID != 0 {
		t.Fatal("Navicat should only require the ciphertext")
	}
	act("Navicat密文", "setValue", navicatFixtureHex)
	act("解密", "press", "")
	for _, n := range h.nodes {
		if n.Label == "结果" && n.Value == navicatFixturePlain {
			v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: "focus"})
			a.Event(fego.Event{Kind: fego.KeyDown, Control: true, Key: "a"})
			a.Event(fego.Event{Kind: fego.KeyDown, Control: true, Key: "c"})
		}
	}
	if h.Clipboard() != navicatFixturePlain {
		t.Fatal("Navicat result could not be selected and copied")
	}
	act("Navicat密文", "setValue", "invalid ciphertext")
	act("解密", "press", "")
	if h.node("Navicat密文无效或格式不受支持").ID == 0 || slices.ContainsFunc(h.nodes, func(n fego.AccessNode) bool { return n.Label == "结果" && n.Value != "" }) {
		t.Fatal("invalid ciphertext must clear the previous password and show an error")
	}
	a.removeTab(tool)
	if !a.settingsVisible() || len(a.tabs) != 1 || a.toolbox != nil {
		t.Fatal("closing toolbox should return to the remaining tab")
	}
}

type toolboxTooltipHost struct {
	*ui.Tester
	scheduled int
}

func (h *toolboxTooltipHost) After(time.Duration, func()) func() {
	h.scheduled++
	return func() {}
}

func TestCloseAndMoreButtonsHaveNoTooltip(t *testing.T) {
	a := &workspace{w: &fego.Window{}}
	a.build()
	a.openToolbox()
	h := &toolboxTooltipHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: minWindowHeight, Scale: 1}}
	v := a.doc.Mount(h)
	a.view = v
	defer v.Close()
	move := func(e *ui.Element) {
		t.Helper()
		r := e.Bounds()
		if r.W == 0 || r.H == 0 {
			t.Fatal("hover target is not visible")
		}
		v.Event(fego.Event{Kind: fego.PointerMove, X: r.X + r.W/2, Y: r.Y + r.H/2})
	}
	v.Event(fego.Event{Kind: fego.Paint})
	tab := a.tabStrip[0]
	move(tab.label)
	if h.scheduled == 0 {
		t.Fatal("tab title should keep its tooltip")
	}
	before := h.scheduled
	move(tab.close)
	if h.scheduled != before {
		t.Fatal("close button should not show its own or the tab title tooltip")
	}
	more := iconButton("more", "更多", func() {})
	a.body.Children(ui.Row(more).FillWidth())
	v.Event(fego.Event{Kind: fego.Paint})
	move(more)
	if h.scheduled != before {
		t.Fatal("more button should not show a tooltip")
	}
}

func TestCalculatorRadicals(t *testing.T) {
	got := calculatorRuns(calculationSymbols.Replace("sqrt(9)+cbrt(27)+16#4"))
	want := []calculatorRun{{"9", "2"}, {" + ", ""}, {"27", "3"}, {" + ", ""}, {"16", "4"}}
	if !slices.Equal(got, want) {
		t.Fatalf("radicals rendered as %+v", got)
	}
}

func TestToolboxCalculator(t *testing.T) {
	a := &workspace{w: &fego.Window{}}
	a.build()
	a.openToolbox()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: minWindowHeight, Scale: 1}}
	v := a.doc.Mount(h)
	a.view = v
	defer v.Close()
	paint := func() {
		v.Event(fego.Event{Kind: fego.Paint})
		a.layoutTerminal()
		v.Event(fego.Event{Kind: fego.Paint})
	}
	paint()
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("工具").ID, Action: "select", Text: strconv.Itoa(toolboxCalculatorTool)})
	paint()
	click := func(label string) {
		t.Helper()
		for _, n := range h.nodes {
			if n.Role == "button" && n.Label == label && !n.Bounds.Empty() {
				h.Click(float32(n.Bounds.Min.X+n.Bounds.Max.X)/2, float32(n.Bounds.Min.Y+n.Bounds.Max.Y)/2)
				paint()
				return
			}
		}
		t.Fatalf("missing key %s", label)
	}
	result := func(want string) {
		t.Helper()
		for _, n := range h.nodes {
			if n.Role == "image" && n.Label == want {
				return
			}
		}
		t.Fatalf("calculator should show %q", want)
	}
	if h.node("sin").ID != 0 || h.node("=").Bounds.Max.Y >= minWindowHeight {
		t.Fatal("show basic keys by default")
	}
	for _, key := range []string{"2", "0", "0", "+", "1", "0", "%", "Enter"} {
		a.Event(fego.Event{Kind: fego.KeyDown, Key: key})
	}
	paint()
	result("220")
	click("科学")
	result("220")
	if h.node("sin").Bounds.Max.X >= h.node("1").Bounds.Min.X {
		t.Fatal("scientific panel must be on the left")
	}
	for _, key := range []string{"AC", "3", "4", "退格", "0", "sin", "="} {
		click(key)
	}
	result("0.5")
	for _, key := range []string{"Rad", "AC", "sin", "π", "÷", "6", ")", "="} {
		click(key)
	}
	result("0.5")
	click("Deg")
	for _, key := range []string{"AC", "9", "√x", "+", "2", "7", "3√x", "+", "1", "6", "y√x", "4", "="} {
		click(key)
	}
	result("8")
	for _, key := range []string{"AC", "3", "x^2", "="} {
		click(key)
	}
	result("9")
	click("2nd")
	if h.node("Rad").ID == 0 || h.node("asin").ID == 0 {
		t.Fatal("missing angle or secondary functions")
	}
	h.Width, h.Height = 500, 900
	v.Event(fego.Event{Kind: fego.Resize})
	paint()
	if h.node("asin").Bounds.Max.Y >= h.node("1").Bounds.Min.Y || h.node("asin").Bounds.Empty() {
		t.Fatal("narrow layout must stack scientific keys above numbers")
	}
	click("基础")
	result("9")
}
