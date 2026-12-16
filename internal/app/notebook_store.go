package app

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/filelock"
)

const notebookIndex = "notebooks.json"
const notebookPages = "notebook-pages"
const notebookImages = "notebook-images"
const notebookMaxImageBytes = 12 << 20
const notebookMaxPixels = 24 << 20
const notebookMaxBlocks = 2000

type notebookBlock struct {
	ID, Kind            string
	Text, Asset         string `json:",omitempty"`
	X, Y, Width, Height int
	Bold, Checked       bool               `json:",omitempty"`
	Color               int                `json:",omitempty"`
	LineSpacing         uint16             `json:",omitempty"`
	Table               [][]string         `json:",omitempty"`
	URL                 string             `json:",omitempty"`
	Cloud               *notebookCloudFile `json:",omitempty"`
	Items               []notebookBlock    `json:",omitempty"`
	Formats             []notebookFormat   `json:",omitempty"`
	Objects             []notebookObject   `json:",omitempty"`
}

type notebookPage struct {
	Revision string
	Blocks   []notebookBlock
	Color    uint32           `json:",omitempty"`
	Ink      []notebookStroke `json:",omitempty"`
}

func (p notebookPage) validate() error {
	invalid := errors.New("无效的笔记页面")
	count := p.blockCount()
	if p.Revision != "" && !safeID(p.Revision) || count > notebookMaxBlocks || !validNotebookPageColor(p.Color) || !p.validInk() {
		return invalid
	}
	ids := make(map[string]bool, count)
	var size, formats int
	validate := func(b notebookBlock, nested bool) error {
		if !safeID(b.ID) || ids[b.ID] || b.X < 0 || b.Y < 0 || b.X > 1000000 || b.Y > 1000000 ||
			b.Width < 120 || b.Width > 2400 || b.Height < 60 || b.Height > 2400 || b.Color < 0 || b.Color > 4 ||
			!validNotebookLineSpacing(b.LineSpacing) {
			return invalid
		}
		if b.Kind != "cloud-file" && b.Cloud != nil {
			return invalid
		}
		if b.Kind != "table" && len(b.Table) != 0 || b.Kind != "link" && b.URL != "" {
			return invalid
		}
		ids[b.ID] = true
		size += b.textBytes()
		if len(b.Objects) != 0 && (b.Kind == "group" || b.Kind == "code" || b.Asset != "") {
			return invalid
		}
		if len(b.Formats) != 0 {
			formats += len(b.Formats)
			if formats > notebookMaxFormats || b.Kind == "group" || b.Kind == "code" || b.Asset != "" {
				return invalid
			}
			last, length := 0, utf8.RuneCountInString(b.Text)
			for _, f := range b.Formats {
				if f.Start < last || f.End <= f.Start || f.End > length || f.Size != 0 && (f.Size < 12 || f.Size > 32) ||
					!validNotebookTextColor(f.Color) || f.Bold && f.Normal {
					return invalid
				}
				last = f.End
			}
		}
		if b.Kind == "group" {
			if nested || len(b.Items) == 0 || b.Asset != "" || b.Text != "" {
				return invalid
			}
			return nil
		}
		if len(b.Items) != 0 {
			return invalid
		}
		switch b.Kind {
		case "table":
			if !nested || b.Text != "" || b.Asset != "" || len(b.Objects) != 0 || len(b.Formats) != 0 ||
				len(b.Table) == 0 || len(b.Table) > notebookTableRows ||
				len(b.Table[0]) == 0 || len(b.Table[0]) > notebookTableColumns {
				return invalid
			}
			for _, row := range b.Table {
				if len(row) != len(b.Table[0]) {
					return invalid
				}
			}
		case "link":
			if !nested || b.Asset != "" || len(b.Formats) != 0 ||
				!validNotebookLinkText(b.Text) || !validNotebookLinkURL(b.URL) {
				return invalid
			}
		case notebookListMarker:
			if !nested || b.Asset != "" || len(b.Formats) != 0 || notebookListLabel(b.Text, 1) == "" {
				return invalid
			}
		case "text", "heading", "code", "task":
			if b.Asset != "" {
				return invalid
			}
		case "cloud-file":
			if !safeID(b.Asset) || !validNotebookFilename(b.Text) || b.Cloud == nil || !b.Cloud.valid() {
				return invalid
			}
		case "file":
			if !safeID(b.Asset) || !validNotebookFilename(b.Text) {
				return invalid
			}
		case "image":
			if !safeID(b.Asset) {
				return invalid
			}
		default:
			return invalid
		}
		return nil
	}
	validateFlow := func(b notebookBlock) error {
		markers := make(map[rune]int, len(b.Objects))
		for _, r := range b.Text {
			if notebookObjectRune(r) {
				markers[r]++
			}
		}
		last := notebookObjectFirst - 1
		for _, object := range b.Objects {
			if !notebookObjectRune(object.Token) || object.Token <= last || markers[object.Token] != 1 {
				return invalid
			}
			last = object.Token
			delete(markers, object.Token)
			child := object.Block
			if len(child.Objects) != 0 || child.Asset == "" && child.Kind != notebookListMarker && child.Kind != "link" &&
				(child.Kind != "task" || child.Text != "" || len(child.Formats) != 0) {
				return invalid
			}
			if err := validate(child, true); err != nil {
				return err
			}
		}
		if len(markers) != 0 {
			return invalid
		}
		return nil
	}
	for _, b := range p.Blocks {
		if err := validate(b, false); err != nil {
			return err
		}
		if err := validateFlow(b); err != nil {
			return err
		}
		for _, item := range b.Items {
			if item.Kind == notebookListMarker || item.Kind == "link" {
				return invalid
			}
			if err := validate(item, true); err != nil {
				return err
			}
			if err := validateFlow(item); err != nil {
				return err
			}
		}
	}
	if size > maxNoteBody {
		return errors.New("笔记正文超过1MiB")
	}
	return nil
}

func (p notebookPage) blockCount() int {
	count := len(p.Blocks)
	for _, b := range p.Blocks {
		count += len(b.Items) + len(b.Objects)
		for _, item := range b.Items {
			count += len(item.Objects) + item.tableCellCount()
		}
	}
	return count
}

func (b notebookBlock) tableCellCount() int {
	if len(b.Table) == 0 {
		return 0
	}
	return len(b.Table) * len(b.Table[0])
}

func (b notebookBlock) textBytes() int {
	size := len(b.Text) + len(b.URL)
	for _, row := range b.Table {
		for _, cell := range row {
			size += len(cell)
		}
	}
	return size
}

func (p notebookPage) editors(yield func(*notebookBlock) bool) {
	for i := range p.Blocks {
		b := &p.Blocks[i]
		if b.Kind != "group" {
			if !yield(b) {
				return
			}
			continue
		}
		for j := range b.Items {
			if !yield(&b.Items[j]) {
				return
			}
		}
	}
}

func (p notebookPage) contents(yield func(*notebookBlock) bool) {
	for b := range p.editors {
		if !yield(b) {
			return
		}
		for i := range b.Objects {
			if !yield(&b.Objects[i].Block) {
				return
			}
		}
	}
}

func (p notebookPage) text() string {
	var text strings.Builder
	appendText := func(value string) {
		if value == "" {
			return
		}
		if text.Len() != 0 {
			text.WriteByte('\n')
		}
		text.WriteString(value)
	}
	for b := range p.contents {
		if b.Text != "" && b.Kind != notebookListMarker {
			appendText(notebookPlainText(b.Text, "", nil))
		}
		for _, row := range b.Table {
			for _, cell := range row {
				appendText(cell)
			}
		}
	}
	return text.String()
}

func notebookPath(file, directory, id string) string {
	return filepath.Join(filepath.Dir(file), directory, id)
}

func readNotebookPage(file, id string) (notebookPage, error) {
	var p notebookPage
	if !safeID(id) {
		return p, errors.New("无效的笔记编号")
	}
	f, err := os.Open(notebookPath(file, notebookPages, id+".json"))
	if os.IsNotExist(err) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 8<<20+1))
	if err != nil {
		return p, err
	}
	if len(raw) > 8<<20 || json.Unmarshal(raw, &p) != nil {
		return p, errors.New("无效的笔记页面")
	}
	return p, p.validate()
}

func writeNotebookFile(file, directory, filename string, data []byte) error {
	path := notebookPath(file, directory, filename)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return writeAtomic(path, bytes.NewReader(data))
}

func writeNotebookPage(file, id string, p notebookPage) error {
	if !safeID(id) {
		return errors.New("无效的笔记编号")
	}
	p = p.saved()
	if err := p.validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return writeNotebookFile(file, notebookPages, id+".json", raw)
}

func saveNotebookPage(file, id string, p notebookPage) (string, error) {
	dir := filepath.Dir(file)
	lease, err := filelock.Acquire(filepath.Join(dir, ".library-write.lock"), filelock.Write)
	if err != nil {
		return "", err
	}
	defer lease.Close()
	if err = finishRestore(dir); err != nil {
		return "", err
	}
	lib, err := readNoteLibrary(file)
	if err != nil {
		return "", err
	}
	i := lib.index(id)
	if i < 0 || !lib.Notes[i].Canvas {
		return "", errors.New("笔记页面已删除")
	}
	current, err := readNotebookPage(file, id)
	if err != nil {
		return "", err
	}
	if current.Revision != p.Revision {
		return "", errors.New("笔记页面已在其他窗口修改")
	}
	p.Revision = rand.Text()
	if err := writeNotebookPage(file, id, p); err != nil {
		return "", err
	}
	return p.Revision, nil
}

func notebookImageConfig(raw []byte) (image.Config, error) {
	if len(raw) == 0 || len(raw) > notebookMaxImageBytes {
		return image.Config{}, errors.New("图片大小须在12MiB以内")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > notebookMaxPixels/cfg.Height {
		return image.Config{}, errors.New("图片格式或分辨率不受支持")
	}
	return cfg, nil
}

// The index keeps metadata only. Backup explicitly gathers the page documents
// and each referenced asset once, under the same limits as other backups.
func loadNotebookBackup(file string) (noteLibrary, error) {
	l, err := readNoteLibrary(file)
	if err != nil {
		return l, err
	}
	var total int
	for i := range l.Notes {
		n := &l.Notes[i]
		if !n.Canvas {
			continue
		}
		p, err := readNotebookPage(file, n.ID)
		if err != nil {
			return noteLibrary{}, err
		}
		n.Document = &p
		total += 32*p.inkPointCount() + 64*len(p.Ink)
		if total > backup.MaxSize {
			return noteLibrary{}, errors.New("备份超过64MiB")
		}
		for b := range p.contents {
			total += b.textBytes()
			if b.Asset != "" && b.Cloud == nil {
				assets := &l.Images
				if b.Kind == "file" {
					assets = &l.Files
				}
				if _, exists := (*assets)[b.Asset]; !exists {
					var raw []byte
					var err error
					if b.Kind == "file" {
						raw, err = readNotebookFile(notebookPath(file, notebookFiles, b.Asset))
					} else {
						raw, err = readNotebookImage(file, b.Asset)
					}
					if err != nil {
						return noteLibrary{}, err
					}
					total += len(raw)
					if *assets == nil {
						*assets = make(map[string][]byte)
					}
					(*assets)[b.Asset] = raw
				}
			}
			if total > backup.MaxSize {
				return noteLibrary{}, errors.New("备份超过64MiB")
			}
		}
	}
	return l, nil
}

func readNotebookImage(file, id string) ([]byte, error) {
	if !safeID(id) {
		return nil, errors.New("无效的图片编号")
	}
	f, err := os.Open(notebookPath(file, notebookImages, id))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, notebookMaxImageBytes+1))
	if err != nil {
		return nil, err
	}
	_, err = notebookImageConfig(raw)
	return raw, err
}
