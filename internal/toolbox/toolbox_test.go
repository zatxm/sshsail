package toolbox

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

func TestToolboxValues(t *testing.T) {
	for unit, input := range []string{"-1", "-1000", "1970-01-01T07:59:59+08:00"} {
		got, err := ParseTime(input, unit)
		if err != nil || !got.Equal(time.Unix(-1, 0)) {
			t.Fatalf("conversion %d: %v %v", unit, got, err)
		}
	}
	const text = "你好 + 🚀\n"
	for kind := range 4 {
		encoded, err := Codec(kind, text, false)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := Codec(kind, encoded, true)
		if err != nil || decoded != text {
			t.Fatalf("encoding %d round trip failed: %q %v", kind, decoded, err)
		}
	}
	const data = `{"id":9007199254740993,"path":"[\"]"}`
	pretty, err := FormatJSON(data, false)
	if err != nil || !strings.Contains(pretty, "\n  ") {
		t.Fatal("failed to format JSON", err)
	}
	if compact, err := FormatJSON(pretty, true); err != nil || compact != data {
		t.Fatal("JSON formatter changed data", compact, err)
	}
	if _, err := FormatJSON(strings.Repeat("[", 1024)+"0"+strings.Repeat("]", 1024), false); err == nil {
		t.Fatal("unbounded indentation expansion")
	}
	if got := Digest(0, "abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal("incorrect SHA-256", got)
	}
	if u := UUID(); len(u) != 36 || u[14] != '4' || !strings.ContainsRune("89ab", rune(u[19])) {
		t.Fatal("incorrect UUID version or variant")
	}
}

func TestToolboxAuthenticatedEncryption(t *testing.T) {
	const pass, text = "本地长密码12345", "hello\n终端\n"
	for _, algorithm := range []string{AES256GCM, ChaCha20Poly1305} {
		sealed, err := Crypt(algorithm, text, pass, false)
		if err != nil || !strings.HasPrefix(sealed, cipherPrefix+algorithm+":") {
			t.Fatal("encryption failed", err)
		}
		if plaintext, err := Crypt("", sealed, pass, true); err != nil || plaintext != text {
			t.Fatal("could not decrypt saved result", err)
		}
		if _, err := Crypt("", sealed, "incorrect password", true); err == nil {
			t.Fatal("accepted wrong password")
		}
		label := cipherPrefix + algorithm + ":"
		body := strings.TrimPrefix(sealed, label)
		change := byte('A')
		if body[44] == change {
			change = 'B'
		}
		if _, err := Crypt("", label+body[:44]+string(change)+body[45:], pass, true); err == nil {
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
	if got, err := decryptCBC("\n"+strings.ToUpper(cbcFixtureHex)+" ", cbcFixtureKey, cbcFixtureIV); err != nil || got != cbcFixturePlain {
		t.Fatalf("OpenSSL fixture did not decrypt: %q, %v", got, err)
	}
	for _, tc := range [][3]string{
		{cbcFixtureHex, cbcFixtureKey, strings.TrimSpace(cbcFixtureIV)},
		{cbcFixtureHex, cbcFixtureKey[:15], cbcFixtureIV},
		{cbcFixtureHex[:30] + "38" + cbcFixtureHex[32:], cbcFixtureKey, cbcFixtureIV},
		{"xyz", cbcFixtureKey, cbcFixtureIV},
	} {
		if got, err := decryptCBC(tc[0], tc[1], tc[2]); err == nil || got != "" {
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
	for algorithm, method := range opensslCiphers {
		t.Run(method.name, func(t *testing.T) {
			b64 := fixtures[algorithm]
			raw, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range []string{b64, hex.EncodeToString(raw)} {
				asHex := i == 1
				if got, err := OpenSSLCrypt(algorithm, asHex, plain, key, iv, false); err != nil || got != want {
					t.Fatalf("encryption differs from PHP: %q, %v", got, err)
				}
				if got, err := OpenSSLCrypt(algorithm, asHex, want, key, iv, true); err != nil || got != plain {
					t.Fatalf("could not decrypt PHP ciphertext: %q, %v", got, err)
				}
			}
		})
	}
	const longKey = "1234567890123456789012345678901234567890"
	const shortIV = "iv "
	const expected = "t9EcvPZB9+MP89DWviwdCvSTxVNasxLU6SNLhPgQX3/jJ79DMVDY/h+G+pABKgzw"
	if got, err := OpenSSLCrypt(0, false, plain, longKey, shortIV, false); err != nil || got != expected {
		t.Fatalf("key truncation and IV padding differ from PHP: %q, %v", got, err)
	}
	if got, err := OpenSSLCrypt(0, false, "AA==", key, iv, true); err == nil || got != "" {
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
		if got, err := NavicatDecrypt(input); err != nil || got != navicatFixturePlain {
			t.Fatal("Navicat result differs from the PHP fixture", err)
		}
	}
	for _, input := range []string{"", "not hex", navicatFixtureHex[:len(navicatFixtureHex)-2], strings.Repeat("0", len(navicatFixtureHex))} {
		if got, err := NavicatDecrypt(input); err == nil || got != "" {
			t.Fatal("invalid ciphertext produced a result")
		}
	}
}

func TestToolboxXMLPreservesTextAndNamespaces(t *testing.T) {
	const declaration = `<?xml version="1.0" encoding="UTF-8"?>`
	const original = `<a:r xmlns:a="urn:example"><a:b x='&amp;'> <![CDATA[<&]]> </a:b><p><i>Hello</i> <i>world</i></p><keep xml:space="preserve">` + "\n <c/>\n " + `</keep></a:r>`
	const formatted = `<a:r xmlns:a="urn:example">` + "\n  " + `<a:b x='&amp;'> <![CDATA[<&]]> </a:b>` + "\n  " + `<p><i>Hello</i> <i>world</i></p>` + "\n  " + `<keep xml:space="preserve">` + "\n <c/>\n " + `</keep>` + "\n</a:r>"
	pretty, err := FormatXML(declaration+original, false)
	if err != nil || pretty != declaration+"\n"+formatted {
		t.Fatalf("XML formatting changed the document: %q, %v", pretty, err)
	}
	compact, err := FormatXML(pretty, true)
	if err != nil || compact != declaration+original {
		t.Fatalf("XML compression lost content: %q, %v", compact, err)
	}
	for _, invalid := range []string{"", "<a></b>", "<a/ ><b/>", "<a/><b/>", "<a/>text", "<a>"} {
		if _, err := FormatXML(invalid, true); err == nil {
			t.Fatalf("accepted malformed XML %q", invalid)
		}
	}
}
