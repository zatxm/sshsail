package app

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"golang.org/x/image/draw"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type chatImage struct{ Name, MIME, Base64 string }

func chatMessages(turns []chatTurn, p aiProvider) []any {
	out := make([]any, 0, len(turns))
	for _, t := range turns {
		if len(t.Images) == 0 {
			out = append(out, map[string]string{"role": t.Role, "content": t.Content})
			continue
		}
		textType := "text"
		if p.Format == "Responses" && p.Kind != "Anthropic" {
			textType = "input_text"
		}
		parts := []any{map[string]string{"type": textType, "text": t.Content}}
		for _, im := range t.Images {
			uri := "data:" + im.MIME + ";base64," + im.Base64
			switch {
			case p.Kind == "Anthropic":
				parts = append(parts, map[string]any{"type": "image", "source": map[string]string{"type": "base64", "media_type": im.MIME, "data": im.Base64}})
			case p.Format == "Responses":
				parts = append(parts, map[string]string{"type": "input_image", "image_url": uri})
			default:
				parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": uri}})
			}
		}
		out = append(out, map[string]any{"role": t.Role, "content": parts})
	}
	return out
}
func readAttachment(file string, limit int) (string, *chatImage, error) {
	f, e := os.Open(file)
	if e != nil {
		return "", nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return "", nil, e
	}
	if !st.Mode().IsRegular() || st.Size() > 32<<20 {
		return "", nil, errors.New("附件过大或格式不支持")
	}
	return ParseAttachment(file, io.NewSectionReader(f, 0, st.Size()), limit)
}
func ParseAttachment(file string, f *io.SectionReader, limit int) (string, *chatImage, error) {
	if f.Size() > int64(limit) {
		return "", nil, errors.New("附件超过大小上限")
	}
	ext := strings.ToLower(filepath.Ext(file))
	if slices.Contains([]string{".docx", ".pptx", ".xlsx", ".odt", ".ods", ".odp"}, ext) {
		z, e := zip.NewReader(f, f.Size())
		if e != nil {
			return "", nil, e
		}
		v, e := officeText(z, ext, limit)
		return v, nil, e
	}
	var head [512]byte
	n, e := f.ReadAt(head[:], 0)
	if e != nil && !errors.Is(e, io.EOF) {
		return "", nil, e
	}
	mime := http.DetectContentType(head[:n])
	img := strings.HasPrefix(mime, "image/") || slices.Contains([]string{".bmp", ".tif", ".tiff"}, ext)
	if img {
		info, format, e := image.DecodeConfig(f)
		if e != nil {
			return "", nil, e
		}
		if _, e = f.Seek(0, 0); e != nil {
			return "", nil, e
		}
		if info.Width <= 0 || info.Height <= 0 || int64(info.Width)*int64(info.Height) > 24_000_000 {
			return "", nil, errors.New("附件超过大小上限")
		}
		if f.Size() > 3584<<10 || max(info.Width, info.Height) > 8000 || !slices.Contains([]string{"jpeg", "png", "gif", "webp"}, format) {
			src, _, e := image.Decode(f)
			if e != nil {
				return "", nil, e
			}
			edge := max(info.Width, info.Height)
			den := max(edge, 2048)
			dst := image.NewRGBA(image.Rect(0, 0, max(1, info.Width*2048/den), max(1, info.Height*2048/den)))
			draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
			var enc bytes.Buffer
			if e = jpeg.Encode(&enc, dst, &jpeg.Options{Quality: 82}); e != nil {
				return "", nil, e
			}
			if enc.Len() > min(limit, 3584<<10) {
				return "", nil, errors.New("附件超过大小上限")
			}
			return "", &chatImage{filepath.Base(file), "image/jpeg", base64.StdEncoding.EncodeToString(enc.Bytes())}, nil
		}
	}

	b, e := io.ReadAll(io.LimitReader(f, int64(limit+1)))
	if e != nil {
		return "", nil, e
	}
	if len(b) > limit {
		return "", nil, errors.New("附件超过大小上限")
	}
	if img {
		return "", &chatImage{filepath.Base(file), mime, base64.StdEncoding.EncodeToString(b)}, nil
	}
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return "", nil, errors.New("附件过大或格式不支持")
	}
	return string(b), nil, nil
}
func officeText(z *zip.Reader, ext string, limit int) (string, error) {
	var out strings.Builder
	var shared []string
	files := slices.Clone(z.File)
	// Shared strings must precede the worksheets which reference them.
	slices.SortStableFunc(files, func(a, b *zip.File) int {
		if a.Name == "xl/sharedStrings.xml" && a.Name != b.Name {
			return -1
		}
		if b.Name == "xl/sharedStrings.xml" && a.Name != b.Name {
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	remaining := int64(32 << 20)
	for _, f := range files {
		dictionary := ext == ".xlsx" && f.Name == "xl/sharedStrings.xml"
		read := dictionary || ext == ".docx" && f.Name == "word/document.xml" || ext == ".pptx" && strings.HasPrefix(f.Name, "ppt/slides/slide") && strings.HasSuffix(f.Name, ".xml") || ext == ".xlsx" && strings.HasPrefix(f.Name, "xl/worksheets/sheet") && strings.HasSuffix(f.Name, ".xml") || strings.HasPrefix(ext, ".od") && f.Name == "content.xml"
		if !read {
			continue
		}
		if f.UncompressedSize64 > uint64(remaining) {
			return "", errors.New("附件超过大小上限")
		}
		remaining -= int64(f.UncompressedSize64)
		r, e := f.Open()
		if e != nil {
			return "", e
		}
		d := xml.NewDecoder(io.LimitReader(r, int64(f.UncompressedSize64)+1))
		var text strings.Builder
		capture := false
		sharedCell := false
		openParagraph := 0
		for {
			tok, e := d.Token()
			if e == io.EOF {
				break
			}
			if e != nil {
				r.Close()
				return "", e
			}
			switch v := tok.(type) {
			case xml.StartElement:
				switch v.Name.Local {
				case "c":
					sharedCell = false
					for _, a := range v.Attr {
						if a.Name.Local == "t" && a.Value == "s" {
							sharedCell = true
						}
					}
				case "t", "v":
					capture = true
				case "p", "h":
					if strings.HasPrefix(ext, ".od") {
						openParagraph++
					}
				case "si":
					text.Reset()
				}
			case xml.CharData:
				if capture || openParagraph > 0 {
					if dictionary {
						text.Write([]byte(v))
					} else if sharedCell {
						j, e := strconv.Atoi(string(v))
						if e == nil && j >= 0 && j < len(shared) {
							out.WriteString(shared[j])
						}
					} else {
						out.Write([]byte(v))
					}
				}
			case xml.EndElement:
				switch v.Name.Local {
				case "t", "v":
					capture = false
				case "si":
					shared = append(shared, text.String())
				case "p", "h", "row", "tr":
					if openParagraph > 0 {
						openParagraph--
					}
					if !dictionary {
						out.WriteByte('\n')
					}
				case "c", "tc":
					out.WriteByte('\t')
					sharedCell = false
				}
			}
			if out.Len() > limit {
				r.Close()
				return "", errors.New("附件超过大小上限")
			}
		}
		r.Close()
	}
	if strings.TrimSpace(out.String()) == "" {
		return "", errors.New("未读取到文档正文")
	}
	return out.String(), nil
}
func (a *workspace) attachChatFile(feedback func(string), loading func(bool), images *[]chatImage, refresh func()) {
	a.chooseFile(a.tr("添加附件"), a.tr("打开"), "", func(file string) {
		loading(true)
		limit := a.cfg.AI.attachmentLimit() << 20
		gen := a.aiGeneration
		go func() {
			body, img, e := readAttachment(file, limit)
			a.post(func() {
				if gen != a.aiGeneration {
					return
				}
				loading(false)
				if a.isLocked() {
					return
				}
				if e != nil {
					feedback(a.tr(e.Error()))
					return
				}
				if img != nil {
					if len(*images) >= 3 {
						feedback(a.tr("每条消息最多3张图片"))
						return
					}
					*images = append(*images, *img)
					refresh()
					return
				}
				if !a.cfg.AI.ShowSecrets {
					body = redactSensitive(body)
				}
				a.aiReferences = append(a.aiReferences, chatReference{"@file:" + filepath.Base(file), body})
				refresh()
			})
		}()
	})
}

// Keep disk I/O off the window thread and commit successive replies in order.
func (a *workspace) persistConversation(finished func(error)) {
	if a.chatID == "" {
		a.chatID = rand.Text()
	}
	turns := slices.Clone(a.aiChat)
	title, _, _ := strings.Cut(turns[0].Content, "\n")
	if title == "" && len(turns[0].Images) > 0 {
		title = turns[0].Images[0].Name
	}
	runes := []rune(title)
	snapshot := savedChat{ID: a.chatID, Source: a.aiChatSource, GeneralChat: a.aiGeneralChat, Title: string(runes[:min(40, len(runes))]), Provider: a.aiProviderID, Model: a.aiModel, Updated: time.Now().UTC(), Turns: turns}
	a.writeConversation(snapshot, finished)
}

func (a *workspace) writeConversation(snapshot savedChat, finished func(error)) {
	previous, done := a.chatWriteDone, make(chan struct{})
	a.chatWriteDone = done
	go func() {
		if previous != nil {
			<-previous
		}
		err := editChats(func(chats []savedChat) ([]savedChat, error) {
			i := slices.IndexFunc(chats, func(c savedChat) bool { return c.ID == snapshot.ID })
			if i < 0 {
				return append(chats, snapshot), nil
			}
			if chats[i].mode() != snapshot.mode() {
				return chats, errors.New("本机数据已更改，请重试")
			}
			snapshot.Title = chats[i].Title
			chats[i] = snapshot
			return chats, nil
		})
		close(done)
		if finished != nil {
			a.post(func() { finished(err) })
		} else if err != nil {
			a.post(func() { a.noticeError(err.Error()) })
		}
	}()
}
