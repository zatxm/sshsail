// Package charset transcodes interactive terminal streams, keeping an incomplete
// remote character between successive reads.
package charset

import (
	"bytes"
	"slices"
	"strings"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

const UTF8 = "UTF-8"

type charsetSpec struct {
	name, terms string
	codec       encoding.Encoding
}

var table = []charsetSpec{
	{UTF8, "utf-8 utf8 unicode", nil},
	{"GB18030", "gb chinese simplified gb18030 gbk cp936 中文 简体", simplifiedchinese.GB18030},
	{"GBK", "gb chinese simplified gbk cp936 中文 简体", simplifiedchinese.GBK},
	{"GB2312", "gb chinese simplified gb2312 中文 简体", simplifiedchinese.GBK},
	{"Big5", "big5 chinese traditional cp950 中文 繁體", traditionalchinese.Big5},
	{"Shift_JIS", "shift_jis sjis japanese cp932 日本語", japanese.ShiftJIS},
	{"EUC-JP", "euc-jp eucjp japanese 日本語", japanese.EUCJP},
	{"EUC-KR", "euc-kr euckr korean cp949 한국어", korean.EUCKR},
	{"ISO-8859-1", "iso-8859-1 latin1 latin-1 western", charmap.ISO8859_1},
	{"ISO-8859-15", "iso-8859-15 latin9 latin-9 western euro", charmap.ISO8859_15},
	{"Windows-1252", "windows-1252 cp1252 western", charmap.Windows1252},
	{"KOI8-R", "koi8-r cyrillic russian русский", charmap.KOI8R},
}
var Encodings = func() []string {
	v := make([]string, len(table))
	for i, c := range table {
		v[i] = c.name
	}
	return v
}()

func Normalize(name string) (string, bool) {
	if name == "" {
		return UTF8, true
	}
	if slices.Contains(Encodings, name) {
		return name, true
	}
	return "", false
}
func Valid(name string) bool { _, ok := Normalize(name); return ok }
func Search(name string) string {
	for _, s := range table {
		if strings.EqualFold(name, s.name) {
			return s.terms
		}
	}
	return table[0].terms
}
func codec(name string) encoding.Encoding {
	for _, s := range table {
		if name == s.name {
			return s.codec
		}
	}
	return nil
}
func EncodeInput(p []byte, name string) []byte {
	c := codec(name)
	if c == nil || bytes.IndexFunc(p, func(r rune) bool { return r >= 128 }) < 0 {
		return p
	}
	v, err := c.NewEncoder().Bytes(p)
	if err != nil {
		return p
	}
	return v
}

type Decoder struct {
	name    string
	trans   *encoding.Decoder
	pending []byte
}

func NewDecoder(name string) *Decoder {
	d := &Decoder{name: name}
	if c := codec(name); c != nil {
		d.trans = c.NewDecoder()
	}
	return d
}
func (d *Decoder) Name() string {
	if d == nil {
		return ""
	}
	return d.name
}
func (d *Decoder) Active() bool { return d != nil && d.trans != nil }
func (d *Decoder) Reset() {
	if d.Active() {
		d.trans.Reset()
		d.pending = nil
	}
}
func (d *Decoder) Append(dst, src []byte) []byte { return d.decode(dst, src, false) }
func (d *Decoder) Flush(dst []byte) []byte       { return d.decode(dst, nil, true) }
func (d *Decoder) decode(dst, src []byte, eof bool) []byte {
	if !d.Active() {
		return append(dst, src...)
	}
	if len(d.pending) > 0 {
		src = append(d.pending, src...)
		d.pending = nil
	}
	for len(src) > 0 {
		dst = slices.Grow(dst, max(16, len(src)))
		n, m, err := d.trans.Transform(dst[len(dst):cap(dst)], src, eof)
		dst = dst[:len(dst)+n]
		src = src[m:]
		switch err {
		case nil:
			return dst
		case transform.ErrShortDst:
			continue
		case transform.ErrShortSrc:
			d.pending = append(d.pending[:0], src...)
			return dst
		default:
			return append(dst, "�"...)
		}
	}
	return dst
}
