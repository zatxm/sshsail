package main

import (
	"encoding/base64"
	"encoding/hex"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestToolboxValues(t *testing.T) {
	for unit, input := range []string{"-1", "-1000", "1970-01-01T07:59:59+08:00"} {
		got, err := parseToolboxTime(input, unit)
		if err != nil || !got.Equal(time.Unix(-1, 0)) {
			t.Fatalf("conversion %d: %v %v", unit, got, err)
		}
	}
	const text = "你好 + 🚀\n"
	for kind := range 4 {
		encoded, err := toolboxCodec(kind, text, false)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := toolboxCodec(kind, encoded, true)
		if err != nil || decoded != text {
			t.Fatalf("encoding %d round trip failed: %q %v", kind, decoded, err)
		}
	}
	const data = `{"id":9007199254740993,"path":"[\"]"}`
	pretty, err := toolboxJSON(data, false)
	if err != nil || !strings.Contains(pretty, "\n  ") {
		t.Fatal("failed to format JSON", err)
	}
	if compact, err := toolboxJSON(pretty, true); err != nil || compact != data {
		t.Fatal("JSON formatter changed data", compact, err)
	}
	if _, err := toolboxJSON(strings.Repeat("[", 1024)+"0"+strings.Repeat("]", 1024), false); err == nil {
		t.Fatal("unbounded indentation expansion")
	}
	if got := toolboxDigest(0, "abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal("incorrect SHA-256", got)
	}
	if u := toolboxUUID(); len(u) != 36 || u[14] != '4' || !strings.ContainsRune("89ab", rune(u[19])) {
		t.Fatal("incorrect UUID version or variant")
	}
}

func TestToolboxAuthenticatedEncryption(t *testing.T) {
	const pass, text = "本地长密码12345", "hello\n终端\n"
	for _, algorithm := range toolboxCipherIDs {
		sealed, err := toolboxCrypt(algorithm, text, pass, false)
		if err != nil || !strings.HasPrefix(sealed, toolboxCipherPrefix+algorithm+":") {
			t.Fatal("encryption failed", err)
		}
		if plaintext, err := toolboxCrypt("", sealed, pass, true); err != nil || plaintext != text {
			t.Fatal("could not decrypt saved result", err)
		}
		if _, err := toolboxCrypt("", sealed, "incorrect password", true); err == nil {
			t.Fatal("accepted wrong password")
		}
		label := toolboxCipherPrefix + algorithm + ":"
		body := strings.TrimPrefix(sealed, label)
		change := byte('A')
		if body[44] == change {
			change = 'B'
		}
		if _, err := toolboxCrypt("", label+body[:44]+string(change)+body[45:], pass, true); err == nil {
			t.Fatal("accepted altered ciphertext")
		}
	}
}

const (
	cbcFixtureKey   = "sample-test-key!"
	cbcFixtureIV    = "sample-aes-iv!! "
	cbcFixtureHex   = "3e92b724f17945bc18cb8b410265d433991f72ae5839ec163387477213a95b88"
	cbcFixturePlain = "CBC round trip / 模拟数据\n"
)

func TestToolboxCBCDecrypt(t *testing.T) {
	if got, err := toolboxCBCDecrypt("\n"+strings.ToUpper(cbcFixtureHex)+" ", cbcFixtureKey, cbcFixtureIV); err != nil || got != cbcFixturePlain {
		t.Fatalf("OpenSSL fixture did not decrypt: %q, %v", got, err)
	}
	for _, tc := range [][3]string{
		{cbcFixtureHex, cbcFixtureKey, strings.TrimSpace(cbcFixtureIV)},
		{cbcFixtureHex, cbcFixtureKey[:15], cbcFixtureIV},
		{cbcFixtureHex[:30] + "38" + cbcFixtureHex[32:], cbcFixtureKey, cbcFixtureIV},
		{"xyz", cbcFixtureKey, cbcFixtureIV},
	} {
		if got, err := toolboxCBCDecrypt(tc[0], tc[1], tc[2]); err == nil || got != "" {
			t.Fatal("invalid input unexpectedly produced output")
		}
	}
}

func TestToolboxOpenSSLPHPCompatibility(t *testing.T) {
	const (
		plain = "OpenSSL 互通 🔑\nwith spaces  "
		key   = "Key-短"
		iv    = "0123456789abcdefextra"
	)
	// Default options=0 from PHP openssl_encrypt, using a short key and a long IV.
	fixtures := []string{
		"jGfaaOzVpShbATLMeWLCh2dpiRZGZIonq6FsDOkKm/HxLsKnaSKOx1r++4p9mAtC",
		"9Rnyt/uuThG3sNOJg6Y8qvFU7C0YUrpIb/sV7g8f6orv0DQiYS6/5p379cZ52djq",
		"MtlRYQgtjmh/f1EimkQMfOagl79RO+GFUXYXk4ONF03T1EI4hwSLW1AQ00n64IBi",
		"eogvqWQXbnkpsjxjge11jrpLuiFK54hKGkwxC/m2/fVB",
		"6O3z/5Ut+P3MYWleo0dDNlgkByWSJeJ1J5kkE3bp/hwb",
		"OOTHAXeQn3Yqlzi/xPkKLax29f1+777dLS71drQ0+j13",
	}
	for algorithm, method := range toolboxOpenSSLCiphers {
		t.Run(method.name, func(t *testing.T) {
			b64 := fixtures[algorithm]
			raw, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range []string{b64, hex.EncodeToString(raw)} {
				asHex := i == 1
				if got, err := toolboxOpenSSLCrypt(algorithm, asHex, plain, key, iv, false); err != nil || got != want {
					t.Fatalf("encryption differs from PHP: %q, %v", got, err)
				}
				if got, err := toolboxOpenSSLCrypt(algorithm, asHex, want, key, iv, true); err != nil || got != plain {
					t.Fatalf("could not decrypt PHP ciphertext: %q, %v", got, err)
				}
			}
		})
	}
	const longKey = "1234567890123456789012345678901234567890"
	const shortIV = "iv "
	const expected = "t9EcvPZB9+MP89DWviwdCvSTxVNasxLU6SNLhPgQX3/jJ79DMVDY/h+G+pABKgzw"
	if got, err := toolboxOpenSSLCrypt(0, false, plain, longKey, shortIV, false); err != nil || got != expected {
		t.Fatalf("key truncation and IV padding differ from PHP: %q, %v", got, err)
	}
	if got, err := toolboxOpenSSLCrypt(0, false, "AA==", key, iv, true); err == nil || got != "" {
		t.Fatal("CBC accepted ciphertext shorter than one block")
	}
}

// Generated with PHP openssl_encrypt using the supplied script's key and IV.
const (
	navicatFixtureHex   = "E035CBBCE7A88BEF2B39DDB667D02CC19656630050EA4249BE1BCEC1263994AF45878ACBA22B27E932CA0513D40E0530"
	navicatFixturePlain = "Navicat recovery test 2026! 中文"
)

func TestToolboxNavicatDecrypt(t *testing.T) {
	for _, input := range []string{navicatFixtureHex, "\n" + strings.ToLower(navicatFixtureHex) + " "} {
		if got, err := toolboxNavicatDecrypt(input); err != nil || got != navicatFixturePlain {
			t.Fatal("Navicat result differs from the PHP fixture", err)
		}
	}
	for _, input := range []string{"", "not hex", navicatFixtureHex[:len(navicatFixtureHex)-2], strings.Repeat("0", len(navicatFixtureHex))} {
		if got, err := toolboxNavicatDecrypt(input); err == nil || got != "" {
			t.Fatal("invalid ciphertext produced a result")
		}
	}
}

func TestToolboxXMLPreservesTextAndNamespaces(t *testing.T) {
	const declaration = `<?xml version="1.0" encoding="UTF-8"?>`
	const original = `<a:r xmlns:a="urn:example"><a:b x='&amp;'> <![CDATA[<&]]> </a:b><p><i>Hello</i> <i>world</i></p><keep xml:space="preserve">` + "\n <c/>\n " + `</keep></a:r>`
	const formatted = `<a:r xmlns:a="urn:example">` + "\n  " + `<a:b x='&amp;'> <![CDATA[<&]]> </a:b>` + "\n  " + `<p><i>Hello</i> <i>world</i></p>` + "\n  " + `<keep xml:space="preserve">` + "\n <c/>\n " + `</keep>` + "\n</a:r>"
	pretty, err := toolboxXML(declaration+original, false)
	if err != nil || pretty != declaration+"\n"+formatted {
		t.Fatalf("XML formatting changed the document: %q, %v", pretty, err)
	}
	compact, err := toolboxXML(pretty, true)
	if err != nil || compact != declaration+original {
		t.Fatalf("XML compression lost content: %q, %v", compact, err)
	}
	for _, invalid := range []string{"", "<a></b>", "<a/ ><b/>", "<a/><b/>", "<a/>text", "<a>"} {
		if _, err := toolboxXML(invalid, true); err == nil {
			t.Fatalf("accepted malformed XML %q", invalid)
		}
	}
}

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
	if h.node("小写字母").Bounds.Min.Y != h.node("符号").Bounds.Min.Y {
		t.Fatal("password options should share a row on a wide panel")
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
