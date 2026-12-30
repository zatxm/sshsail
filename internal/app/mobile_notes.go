package app

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/backup"
)

// Phone and desktop use the same portable pages, including inline objects and ink.
type Note = libraryNote

// Editing or exporting a text note can use the canvas without changing the source on open.
func (n libraryNote) Page() Note {
	if n.Canvas || n.Document != nil || !safeID(n.ID) {
		return n
	}
	n.Canvas, n.Document = true, &notebookPage{}
	if n.Body != "" {
		n.Document.appendPlainText(n.Body)
		n.Body = ""
	}
	if n.Folder == "" {
		n.Folder = "我的笔记"
	}
	if folderDepth(n.Folder) == 1 {
		n.Folder += "/常规"
	}
	return n
}

func (n libraryNote) Text() string {
	if n.Document != nil {
		return n.Document.text()
	}
	return n.Body
}

func (n *libraryNote) AppendText(text string) {
	if n.Document != nil {
		n.Document.appendPlainText(text)
		n.Document.Revision = rand.Text()
	} else {
		if n.Body != "" {
			n.Body += "\n"
		}
		n.Body += text
	}
}

func NewNote(r backup.Records, folder, title string) Note {
	var l noteLibrary
	for key, raw := range r {
		if strings.HasPrefix(key, "folder/") {
			l.Folders = append(l.Folders, strings.TrimPrefix(key, "folder/"))
		}
		if strings.HasPrefix(key, "note/") {
			var meta struct {
				Folder string
				Order  int
			}
			if json.Unmarshal(raw, &meta) == nil {
				l.Notes = append(l.Notes, libraryNote{Folder: meta.Folder, Order: meta.Order})
			}
		}
	}
	if folderDepth(folder) < 2 {
		slices.Sort(l.Folders)
		folder = l.defaultSection(folder, "我的笔记", "常规")
	}
	return Note{ID: rand.Text(), Title: title, Folder: folder, Order: l.nextNotebookOrder(folder), Canvas: true, Document: &notebookPage{Revision: rand.Text()}}
}

func StoreNote(r backup.Records, n Note) error {
	if n.ID == "" || n.Link != "" || !validNoteFolder(n.Folder) || len(n.Body) > maxNoteBody || n.Canvas != (n.Document != nil) {
		return errors.New("无效的笔记")
	}
	if n.Canvas {
		if !safeID(n.ID) {
			return errors.New("无效的笔记编号")
		}
		if err := n.Document.validate(); err != nil {
			return err
		}
		for b := range n.Document.contents {
			if b.Asset != "" && b.Cloud == nil && r[noteAssetKey(b)] == nil {
				return errors.New("笔记附件缺失")
			}
		}
	}
	n.Updated = time.Now().UTC()
	data, err := json.Marshal(n)
	if err != nil {
		return err
	}
	for f := n.Folder; f != ""; f = folderParent(f) {
		if r["folder/"+f] == nil {
			r["folder/"+f], _ = json.Marshal(f)
		}
	}
	r["note/"+n.ID] = data
	return nil
}

func noteAssetKey(b *notebookBlock) string { return "note-" + b.Kind + "/" + b.Asset }

// Remove only assets previously referenced by this page and no longer used by any page.
func PruneNoteAssets(r backup.Records, keep Note, old ...Note) {
	unused := map[string]bool{}
	for _, page := range old {
		if page.Document == nil {
			continue
		}
		for b := range page.Document.contents {
			if b.Asset != "" && b.Cloud == nil {
				unused[noteAssetKey(b)] = true
			}
		}
	}
	// Ordinary edits retain every attachment and never need a library scan.
	if len(unused) > 0 && keep.Document != nil {
		for b := range keep.Document.contents {
			if b.Asset != "" {
				delete(unused, noteAssetKey(b))
			}
		}
	}
	if len(unused) == 0 {
		return
	}
	for key, raw := range r {
		if !strings.HasPrefix(key, "note/") || key == "note/"+keep.ID {
			continue
		}
		var n Note
		if json.Unmarshal(raw, &n) != nil {
			return
		}
		if n.Document != nil {
			for b := range n.Document.contents {
				if b.Asset != "" {
					delete(unused, noteAssetKey(b))
				}
			}
		}
		if len(unused) == 0 {
			return
		}
	}
	for k := range unused {
		delete(r, k)
	}
}

func ChangeNoteFolder(r backup.Records, old, parent, leaf string, remove bool) error {
	var l noteLibrary
	for key, raw := range r {
		if f, ok := strings.CutPrefix(key, "folder/"); ok {
			l.Folders = append(l.Folders, f)
		}
		if strings.HasPrefix(key, "note/") && old != "" {
			var n Note
			if err := json.Unmarshal(raw, &n); err != nil {
				return err
			}
			if noteInFolder(n.Folder, old) {
				l.Notes = append(l.Notes, n)
			}
		}
	}
	if !remove {
		if folderDepth(parent) >= 2 {
			return errors.New("请选择笔记本")
		}
		name, err := l.addFolder(parent, leaf)
		if err != nil {
			return err
		}
		if old == "" {
			r["folder/"+name], _ = json.Marshal(name)
			return nil
		}
		l.Folders = l.Folders[:len(l.Folders)-1]
		if err = l.moveFolder(old, name, false); err != nil {
			return err
		}
	} else {
		if old == "" || !l.folderExists(old) {
			return errors.New("未找到笔记目录")
		}
	}
	for k := range r {
		if f, ok := strings.CutPrefix(k, "folder/"); ok && noteInFolder(f, old) {
			delete(r, k)
		}
	}
	if remove {
		for _, n := range l.Notes {
			delete(r, "note/"+n.ID)
		}
		PruneNoteAssets(r, Note{}, l.Notes...)
		return nil
	}
	for _, f := range l.Folders {
		r["folder/"+f], _ = json.Marshal(f)
	}
	for _, n := range l.Notes {
		if err := StoreNote(r, n); err != nil {
			return err
		}
	}
	return nil
}

func ExportNotebook(r backup.Records) ([]byte, error) {
	items := backup.Records{}
	for k, v := range r {
		if f, ok := strings.CutPrefix(k, "folder/"); ok && folderDepth(f) <= 2 {
			items[k] = v
		}
		if !strings.HasPrefix(k, "note/") {
			continue
		}
		var n Note
		if json.Unmarshal(v, &n) != nil || k != "note/"+n.ID {
			return nil, errors.New("无效的笔记")
		}
		plain := !n.Canvas
		n = n.Page()
		if n.Document == nil || folderDepth(n.Folder) != 2 {
			return nil, errors.New("无法导出笔记：" + n.Title)
		}
		for b := range n.Document.contents {
			if b.Asset != "" && b.Cloud == nil {
				key := noteAssetKey(b)
				items[key] = r[key]
			}
		}
		if plain {
			if err := StoreNote(items, n); err != nil {
				return nil, err
			}
		} else {
			items[k] = v
		}
	}
	return encodeNotebookArchive(items)
}

func ImportNotebook(r backup.Records, data []byte) error {
	incoming, err := decodeNotebookArchive(data)
	if err != nil {
		return err
	}
	var l noteLibrary
	for k := range r {
		if f, ok := strings.CutPrefix(k, "folder/"); ok {
			l.Folders = append(l.Folders, f)
		}
	}
	added := backup.Records{}
	err = l.importNotebook(incoming, func(dir, id string, data []byte) error {
		key := "note-file/"
		if dir == notebookImages {
			key = "note-image/"
		}
		added[key+id], _ = json.Marshal(data)
		return nil
	}, func(n Note) error { return StoreNote(added, n) })
	if err != nil {
		return err
	}
	for _, f := range l.Folders {
		added["folder/"+f], _ = json.Marshal(f)
	}
	maps.Copy(r, added)
	return nil
}
