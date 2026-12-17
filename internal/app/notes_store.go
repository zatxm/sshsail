package app

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zatxm/sshsail/internal/filelock"
)

// The exported field names are also the keys in notes.json and portable backups.
type libraryNote struct {
	ID            string
	Title         string
	Body          string
	Folder        string
	Updated       time.Time
	Hosts         []string      `json:",omitempty"`
	Groups        []string      `json:",omitempty"`
	LocalTerminal bool          `json:",omitempty"`
	Pinned        bool          `json:",omitempty"`
	Link          string        `json:",omitempty"`
	Canvas        bool          `json:",omitempty"`
	Document      *notebookPage `json:",omitempty"`
	Order         int           `json:",omitempty"`
}

type noteLibrary struct {
	Notes         []libraryNote     `json:",omitempty"`
	Folders       []string          `json:",omitempty"`
	LinkedFolders map[string]string `json:",omitempty"`
	Ignored       []string          `json:",omitempty"`
	Images        map[string][]byte `json:",omitempty"`
	Files         map[string][]byte `json:",omitempty"`
}

const maxNoteBody = 1 << 20

func (l *noteLibrary) index(id string) int {
	for i := range l.Notes {
		if l.Notes[i].ID == id {
			return i
		}
	}
	return -1
}

func readNoteLibrary(file string) (noteLibrary, error) {
	raw, err := os.ReadFile(file)
	var lib noteLibrary
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return lib, nil
	case err != nil:
		return lib, err
	}
	if err := json.Unmarshal(raw, &lib); err != nil {
		return noteLibrary{}, err
	}
	seen := make(map[string]bool, len(lib.Notes))
	for _, entry := range lib.Notes {
		if entry.ID == "" || seen[entry.ID] || !validNoteFolder(entry.Folder) {
			return noteLibrary{}, errors.New("无效的笔记库")
		}
		seen[entry.ID] = true
	}
	if slices.ContainsFunc(lib.Folders, func(name string) bool { return name == "" || !validNoteFolder(name) }) {
		return noteLibrary{}, errors.New("无效的笔记库")
	}
	return lib, nil
}

func changeNotes(file string, edit func(*noteLibrary) error) (noteLibrary, error) {
	dir := filepath.Dir(file)
	lease, err := filelock.Acquire(filepath.Join(dir, ".library-write.lock"), filelock.Write)
	if err != nil {
		return noteLibrary{}, err
	}
	defer lease.Close()
	if err := finishRestore(dir); err != nil {
		return noteLibrary{}, err
	}
	book, err := readNoteLibrary(file)
	if err != nil {
		return book, err
	}
	if err := edit(&book); err != nil {
		return book, err
	}
	var out bytes.Buffer
	if err := json.NewEncoder(&out).Encode(&book); err != nil {
		return book, err
	}
	return book, writeAtomic(file, &out)
}

func folderParent(name string) string {
	parent, _ := path.Split(name)
	return strings.TrimSuffix(parent, "/")
}

func noteInFolder(name, folder string) bool {
	return name == folder || strings.HasPrefix(name, folder+"/")
}

func (l *noteLibrary) folderExists(name string) bool {
	return name == "" || slices.Contains(l.Folders, name)
}

func (l *noteLibrary) addFolder(parent, leaf string) (string, error) {
	leaf = strings.TrimSpace(leaf)
	name := path.Join(parent, leaf)
	switch {
	case !validLeaf(leaf) || !validNoteFolder(leaf) || !l.folderExists(parent):
		return "", errors.New("请输入有效的文件夹名称")
	case folderDepth(name) > maxFolderLevels:
		return "", errors.New("文件夹最多支持五级")
	case l.folderExists(name):
		return "", errors.New("文件夹已存在")
	}
	l.Folders = append(l.Folders, name)
	return name, nil
}

// Decide where every folder will go before changing notes or linked paths.
// A collision while promoting a subtree must leave the entire library intact.
func (l *noteLibrary) moveFolder(source, target string, discard bool) error {
	parent := folderParent(source)
	promote := target == parent
	if source == "" || !l.folderExists(source) || noteInFolder(target, source) ||
		!validNoteFolder(target) || !l.folderExists(folderParent(target)) {
		return errors.New("无效的目标文件夹")
	}
	rebase := func(name string) string {
		if name == source {
			return target
		}
		return path.Join(target, strings.TrimPrefix(name, source+"/"))
	}
	folders := make([]string, 0, len(l.Folders))
	occupied := make(map[string]bool, len(l.Folders))
	for _, name := range l.Folders {
		if noteInFolder(name, source) {
			if discard || name == source && promote {
				continue
			}
			name = rebase(name)
			if folderDepth(name) > maxFolderLevels {
				return errors.New("文件夹最多支持五级")
			}
		}
		if occupied[name] {
			return errors.New("目标文件夹中已有同名文件夹")
		}
		folders = append(folders, name)
		occupied[name] = true
	}

	now := time.Now().UTC()
	l.Notes = slices.DeleteFunc(l.Notes, func(n libraryNote) bool {
		if discard && noteInFolder(n.Folder, source) {
			l.ignoreLinked(n.Link)
			return true
		}
		return false
	})
	for i := range l.Notes {
		n := &l.Notes[i]
		if noteInFolder(n.Folder, source) {
			n.Folder, n.Updated = rebase(n.Folder), now
		}
	}
	links := make(map[string]string, len(l.LinkedFolders))
	for name, filename := range l.LinkedFolders {
		if noteInFolder(name, source) {
			if discard || promote && name == source {
				continue
			}
			name = rebase(name)
		}
		links[name] = filename
	}
	l.Folders, l.LinkedFolders = folders, links
	return nil
}

func readNoteFile(filename string) (string, error) {
	before, err := os.Lstat(filename)
	if err != nil {
		return "", err
	}
	if !before.Mode().IsRegular() || before.Size() > maxNoteBody {
		return "", errors.New("请选择1MiB以内的Markdown文件")
	}
	f, err := os.Open(filename)
	if err != nil {
		return "", err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(before, opened) {
		return "", errors.New("请选择普通文件")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxNoteBody+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxNoteBody || bytes.IndexByte(raw, 0) != -1 || !utf8.Valid(raw) {
		return "", errors.New("请选择1MiB以内的UTF-8文本")
	}
	return string(bytes.TrimPrefix(raw, []byte("\ufeff"))), nil
}

func (l *noteLibrary) importNote(filename, folder string, link bool) (string, error) {
	if link {
		for _, existing := range l.Notes {
			if existing.Link == filename {
				return existing.ID, nil
			}
		}
	}
	if !l.folderExists(folder) {
		return "", errors.New("目标文件夹不存在")
	}
	text, err := readNoteFile(filename)
	if err != nil {
		return "", err
	}
	n := libraryNote{
		ID: rand.Text(), Folder: folder, Body: text, Updated: time.Now().UTC(),
		Title: strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename)),
	}
	if link {
		n.Link = filename
	}
	l.Notes = append(l.Notes, n)
	return n.ID, nil
}

func (l *noteLibrary) saveDraft(base, edit libraryNote, conflictTitle string) (libraryNote, error) {
	if len(edit.Body) > maxNoteBody {
		return edit, errors.New("笔记正文超过1MiB")
	}
	edit.Updated = time.Now().UTC()
	if !l.folderExists(edit.Folder) {
		edit.Folder = ""
	}

	i := l.index(edit.ID)
	if i >= 0 && l.Notes[i].Updated.Equal(base.Updated) {
		current := &l.Notes[i]
		commit := true
		if edit.Link != "" && edit.Body != base.Body {
			var err error
			commit, err = current.updateLinkedBody(base, edit)
			if err != nil {
				return edit, err
			}
		}
		if commit {
			if edit.Link == "" {
				l.ignoreLinked(base.Link)
			}
			*current = edit
			return edit, nil
		}
	}

	// A stale editor or an externally changed file gets a separate, unlinked revision.
	edit.Title = fmt.Sprintf("%s · %s", edit.Title, conflictTitle)
	edit.ID, edit.Link, edit.LocalTerminal = rand.Text(), "", false
	l.Notes = append(l.Notes, edit)
	return edit, nil
}

// A linked Markdown file may have changed while its editor was open.
func (current *libraryNote) updateLinkedBody(base, edit libraryNote) (bool, error) {
	onDisk, err := readNoteFile(edit.Link)
	if err != nil {
		return false, nil // Preserve the draft as a separate note if its source disappeared.
	}
	switch onDisk {
	case edit.Body:
		return true, nil // The file was already written on a previous save attempt.
	case base.Body:
		info, err := os.Lstat(edit.Link)
		if err != nil {
			return false, err
		}
		if !info.Mode().IsRegular() {
			return false, errors.New("请选择普通文件")
		}
		return true, writeAtomicMode(edit.Link, strings.NewReader(edit.Body), info.Mode().Perm())
	default:
		current.Body, current.Updated = onDisk, edit.Updated
		return false, nil
	}
}

func noteFilename(title string) string {
	var name strings.Builder
	for _, ch := range strings.Trim(strings.TrimSpace(title), ". ") {
		if unicode.IsControl(ch) || strings.ContainsRune("/\\:*?\"<>|", ch) {
			ch = '_'
		}
		if name.Len()+utf8.RuneLen(ch) > 120 {
			break
		}
		name.WriteRune(ch)
	}
	if name.Len() == 0 {
		return "Untitled"
	}
	return name.String()
}

func (l *noteLibrary) exportZIP() ([]byte, error) {
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	// Reserve each emitted path, including names that already contain "(2)".
	number := make(map[string]int, len(l.Notes))
	for _, entry := range l.Notes {
		components := strings.FieldsFunc(entry.Folder, func(r rune) bool { return r == '/' })
		for i := range components {
			components[i] = noteFilename(components[i])
		}
		base := path.Join(append(components, noteFilename(entry.Title))...)
		filename := base + ".md"
		key := strings.ToLower(filename)
		for number[strings.ToLower(filename)] != 0 {
			number[key]++
			filename = fmt.Sprintf("%s (%d).md", base, number[key])
		}
		number[strings.ToLower(filename)] = 1
		w, err := archive.Create(filename)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(w, entry.Body); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func noteSearch(query string) func(libraryNote) bool {
	terms := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool { return r == '|' })
	for i := range terms {
		terms[i] = strings.TrimSpace(terms[i])
	}
	terms = slices.DeleteFunc(terms, func(term string) bool { return term == "" })
	return func(n libraryNote) bool {
		if len(terms) == 0 {
			return true
		}
		title := strings.ToLower(n.Title)
		if slices.ContainsFunc(terms, func(term string) bool { return strings.Contains(title, term) }) {
			return true
		}
		body := strings.ToLower(n.Body)
		return slices.ContainsFunc(terms, func(term string) bool {
			if strings.Contains(term, "\n") {
				return strings.Contains(title+"\n"+body, term)
			}
			return strings.Contains(body, term)
		})
	}
}

func (n libraryNote) forSession(t *tab) bool {
	switch {
	case t == nil:
		return false
	case t.profile == nil:
		return n.LocalTerminal
	default:
		direct, viaGroup := n.hostLinks(t.profile)
		return direct || viaGroup
	}
}

func (n libraryNote) hostLinks(host *Profile) (direct, viaGroup bool) {
	return slices.Contains(n.Hosts, host.Name), host.Group != "" && slices.Contains(n.Groups, host.Group)
}
