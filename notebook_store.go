package main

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

	"github.com/zatxm/sshsail/internal/filelock"
)

const notebookIndex = "notebooks.json"
const notebookPages = "notebook-pages"
const notebookImages = "notebook-images"
const notebookMaxImageBytes = 12 << 20
const notebookMaxPixels = 24 << 20

type notebookBlock struct {
	ID, Kind            string
	Text, Asset         string `json:",omitempty"`
	X, Y, Width, Height int
	Bold, Checked       bool               `json:",omitempty"`
	Color               int                `json:",omitempty"`
	Cloud               *notebookCloudFile `json:",omitempty"`
}

type notebookPage struct {
	Revision string
	Blocks   []notebookBlock
}

func (p notebookPage) validate() error {
	invalid := errors.New("无效的笔记页面")
	if p.Revision != "" && !safeID(p.Revision) || len(p.Blocks) > 2000 {
		return invalid
	}
	ids := make(map[string]bool, len(p.Blocks))
	var size int
	for _, b := range p.Blocks {
		if !safeID(b.ID) || ids[b.ID] || b.X < 0 || b.Y < 0 || b.X > 1000000 || b.Y > 1000000 ||
			b.Width < 120 || b.Width > 2400 || b.Height < 60 || b.Height > 2400 || b.Color < 0 || b.Color > 4 {
			return invalid
		}
		if b.Kind != "cloud-file" && b.Cloud != nil {
			return invalid
		}
		ids[b.ID] = true
		size += len(b.Text)
		switch b.Kind {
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
	}
	if size > maxNoteBody {
		return errors.New("笔记正文超过1MiB")
	}
	return nil
}

func (p notebookPage) text() string {
	var text strings.Builder
	for _, b := range p.Blocks {
		if b.Text != "" {
			if text.Len() != 0 {
				text.WriteByte('\n')
			}
			text.WriteString(b.Text)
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
		for _, b := range p.Blocks {
			total += len(b.Text)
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
			if total > maxBackup {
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
