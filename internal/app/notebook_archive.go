package app

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ncruces/zenity"
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/filelock"
)

const notebookArchiveFormat = "sshsail-notebook/1"

func writeNotebookArchive(file, target string) error {
	lease, err := filelock.Acquire(filepath.Join(filepath.Dir(file), ".library-write.lock"), filelock.Read)
	if err != nil {
		return err
	}
	lib, err := loadNotebookBackup(file)
	lease.Close()
	if err != nil {
		return err
	}
	records := portable(Settings{}, lib, false)
	for key := range records {
		if backupCategory(key) != "notes" {
			delete(records, key)
		}
	}
	data, err := encodeNotebookArchive(records)
	if err != nil {
		return err
	}
	return writeAtomic(target, bytes.NewReader(data))
}

func encodeNotebookArchive(records backup.Records) ([]byte, error) {
	data, err := json.Marshal(backup.Envelope{Format: notebookArchiveFormat, Records: records})
	if err != nil {
		return nil, err
	}
	if len(data) > backup.MaxSize {
		return nil, errors.New("备份超过64MiB")
	}
	return data, nil
}

// Restore as new notebooks, assigning fresh page and asset IDs so an archive
// cannot overwrite another book or an attachment with the same name.
func readNotebookArchive(file, source string) (noteLibrary, error) {
	data, err := readBackupFile(source)
	if err != nil {
		return noteLibrary{}, err
	}
	incoming, err := decodeNotebookArchive(data)
	if err != nil {
		return noteLibrary{}, err
	}
	var created []string
	lib, err := changeNotes(file, func(l *noteLibrary) error {
		return l.importNotebook(incoming, func(dir, id string, data []byte) error {
			if err := writeNotebookFile(file, dir, id, data); err != nil {
				return err
			}
			created = append(created, notebookPath(file, dir, id))
			return nil
		}, func(note libraryNote) error {
			if err := writeNotebookPage(file, note.ID, *note.Document); err != nil {
				return err
			}
			created = append(created, notebookPath(file, notebookPages, note.ID+".json"))
			note.Document = nil
			l.Notes = append(l.Notes, note)
			return nil
		})
	})
	if err != nil {
		for _, path := range created {
			_ = os.Remove(path)
		}
	}
	return lib, err
}

func decodeNotebookArchive(data []byte) (noteLibrary, error) {
	if len(data) > backup.MaxSize {
		return noteLibrary{}, errors.New("备份超过64MiB")
	}
	var archive backup.Envelope
	bad := errors.New("无效的笔记本文件")
	if json.Unmarshal(data, &archive) != nil || archive.Format != notebookArchiveFormat || archive.Records == nil {
		return noteLibrary{}, bad
	}
	for key := range archive.Records {
		if backupCategory(key) != "notes" {
			return noteLibrary{}, bad
		}
	}
	_, incoming, err := restorePortable(archive.Records, Settings{}, noteLibrary{})
	if err != nil {
		return noteLibrary{}, err
	}
	for _, folder := range incoming.Folders {
		if folderDepth(folder) > 2 {
			return noteLibrary{}, bad
		}
	}
	for _, page := range incoming.Notes {
		if !page.Canvas || page.Document == nil || folderDepth(page.Folder) != 2 {
			return noteLibrary{}, bad
		}
	}
	return incoming, nil
}

func (l *noteLibrary) importNotebook(incoming noteLibrary, asset func(string, string, []byte) error, page func(libraryNote) error) error {
	folders := make(map[string]string)
	for _, old := range incoming.Folders {
		original, sub, _ := strings.Cut(old, "/")
		book := folders[original]
		if book == "" {
			book = original
			for counter := 2; l.folderExists(book); counter++ {
				book = fmt.Sprintf("%s (%d)", original, counter)
			}
			l.Folders = append(l.Folders, book)
			folders[original] = book
		}
		if sub != "" {
			l.Folders = append(l.Folders, book+"/"+sub)
		}
	}
	assets := make(map[string]string)
	for _, note := range incoming.Notes {
		doc := note.Document
		for block := range doc.contents {
			if block.Asset == "" || block.Cloud != nil {
				continue
			}
			key := block.Kind + "/" + block.Asset
			if assets[key] == "" {
				dir, data := notebookImages, incoming.Images[block.Asset]
				if block.Kind == "file" {
					dir, data = notebookFiles, incoming.Files[block.Asset]
				}
				id := rand.Text()
				if err := asset(dir, id, data); err != nil {
					return err
				}
				assets[key] = id
			}
			block.Asset = assets[key]
		}
		book, sub, _ := strings.Cut(note.Folder, "/")
		note.ID, note.Folder, note.Updated = rand.Text(), folders[book]+"/"+sub, time.Now().UTC()
		doc.Revision = rand.Text()
		if err := page(note); err != nil {
			return err
		}
	}
	return nil
}

func (n *notesView) notebookArchive(save bool) {
	if !n.flush() {
		return
	}
	a := n.a
	title, action, name := "导入笔记本", "打开", ""
	if save {
		title, action, name = "导出笔记本", "保存", "SshSail.ssnotes"
	}
	a.filePicker(a.tr(title), a.tr(action), name, save, func(path string) {
		go func() {
			var err error
			if save {
				err = writeNotebookArchive(n.file, path)
			} else {
				_, err = readNotebookArchive(n.file, path)
			}
			a.post(func() {
				if err != nil {
					a.problem(err)
					return
				}
				if !save && a.notes == n {
					n.reload()
					return
				}
				a.noticeSuccess(a.tr("操作完成"))
			})
		}()
	}, zenity.FileFilter{Name: "SshSail (*.ssnotes)", Patterns: []string{"*.ssnotes"}, CaseFold: true})
}
