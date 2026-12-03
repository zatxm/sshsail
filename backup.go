package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/sshsail/internal/filelock"
	"github.com/zatxm/sshsail/internal/sshconn"
)

const backupMagic = "SshSail-backup-v1\n"
const maxBackup = 64 << 20

type portableRecords map[string]json.RawMessage
type backupEnvelope struct {
	Format  string
	Records portableRecords
}
type backupDevice struct {
	Terminal        terminalDisplay `json:",omitzero"`
	Language, Theme string
	Shortcuts       map[string]shortcutKey
	StartupWindow   string `json:",omitempty"`
	Maximized       *bool
	GPU             bool
	Display         string `json:",omitempty"`
}

func sealBackup(records portableRecords, pass string) ([]byte, error) {
	if len([]rune(pass)) < 8 {
		return nil, errors.New("备份密码至少需要8个字符")
	}
	data, err := json.Marshal(backupEnvelope{"sshsail/1", records})
	if err != nil {
		return nil, err
	}
	if len(data) > maxBackup-128 {
		return nil, errors.New("备份超过64MiB")
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, pass, salt, 600000, 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	c, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	box, err := cipher.NewGCMWithRandomNonce(c)
	if err != nil {
		return nil, err
	}
	header := append([]byte(backupMagic), salt...)
	return box.Seal(header, nil, data, header), nil
}
func unsealBackup(data []byte, pass string) (portableRecords, error) {
	start := len(backupMagic) + 16
	if len(data) < start+28 || len(data) > maxBackup || !bytes.HasPrefix(data, []byte(backupMagic)) {
		return nil, errors.New("无效的SshSail备份")
	}
	key, err := pbkdf2.Key(sha256.New, pass, data[len(backupMagic):start], 600000, 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	c, _ := aes.NewCipher(key)
	box, _ := cipher.NewGCMWithRandomNonce(c)
	plain, err := box.Open(nil, nil, data[start:], data[:start])
	if err != nil {
		return nil, errors.New("备份密码错误或文件损坏")
	}
	defer clear(plain)
	var e backupEnvelope
	if err = json.Unmarshal(plain, &e); err != nil || e.Format != "sshsail/1" || e.Records == nil {
		return nil, errors.New("无效的SshSail备份")
	}
	return e.Records, nil
}
func portable(s Settings, l noteLibrary, device bool) portableRecords {
	r := portableRecords{}
	put := func(kind, k string, v any) { r[kind+"/"+k], _ = json.Marshal(v) }
	for _, p := range s.Hosts {
		p.Credential, p.Secret, p.OTPRef, p.Identity, p.Key = "", "", "", "", ""
		put("host", p.Name, p)
	}
	for _, g := range s.HostGroups {
		put("host-group", g, g)
	}
	for _, x := range s.Snippets {
		put("command", x.Name, x)
	}
	for _, g := range s.SnippetGroups {
		put("command-group", g, g)
	}
	for _, n := range l.Notes {
		if n.Link == "" {
			put("note", n.ID, n)
		}
	}
	for _, f := range l.Folders {
		linked := false
		for root := range l.LinkedFolders {
			if noteInFolder(f, root) {
				linked = true
				break
			}
		}
		if !linked {
			put("folder", f, f)
		}
	}
	for id, marks := range s.FileBookmarks {
		put("bookmark", id, marks)
	}
	for _, p := range s.Providers {
		put("provider", p.ID, portableProvider(p))
	}
	put("ai", "preferences", s.AI)
	if device {
		put("device", "preferences", backupDevice{Language: s.Language, Theme: s.Theme, Shortcuts: s.Shortcuts, StartupWindow: s.StartupWindow, Maximized: s.Maximized, GPU: s.GPU, Display: s.Display, Terminal: s.Terminal})
	}
	return r
}
func mergePortable(base, local, remote portableRecords) (portableRecords, error) {
	out := maps.Clone(local)
	keys := map[string]bool{}
	for _, r := range []portableRecords{base, local, remote} {
		for k := range r {
			keys[k] = true
		}
	}
	for k := range keys {
		b, x, y := base[k], local[k], remote[k]
		if bytes.Equal(x, y) || bytes.Equal(y, b) {
			continue
		}
		if !bytes.Equal(x, b) {
			return nil, fmt.Errorf("同步冲突 · %s", k)
		}
		if y == nil {
			delete(out, k)
		} else {
			out[k] = y
		}
	}
	return out, nil
}
func validNoteFolder(f string) bool {
	return f == "" || f != "." && !path.IsAbs(f) && path.Clean(f) == f && f != ".." && !strings.HasPrefix(f, "../") && !strings.ContainsAny(f, "\\\x00\r\n") && strings.Count(f, "/") < 64
}
func restorePortable(r portableRecords, s Settings, l noteLibrary) (Settings, noteLibrary, error) {
	bad := errors.New("备份包含无效记录")
	previous := s.Hosts
	previousProviders := s.Providers
	s.Providers = nil
	s.FileBookmarks = nil
	s.Hosts = nil
	s.Snippets = nil
	s.HostGroups = nil
	s.SnippetGroups = nil
	l.Notes = slices.DeleteFunc(slices.Clone(l.Notes), func(n libraryNote) bool { return n.Link == "" })
	var folders []string
	for _, f := range l.Folders {
		if slices.ContainsFunc(l.Notes, func(n libraryNote) bool { return noteInFolder(n.Folder, f) }) || l.LinkedFolders[f] != "" {
			folders = append(folders, f)
		}
	}
	l.Folders = folders
	for _, k := range slices.Sorted(maps.Keys(r)) {
		kind, id, ok := strings.Cut(k, "/")
		if !ok || id == "" {
			return s, l, bad
		}
		v := r[k]
		switch kind {
		case "bookmark":
			var marks []string
			if json.Unmarshal(v, &marks) != nil {
				return s, l, bad
			}
			if s.FileBookmarks == nil {
				s.FileBookmarks = map[string][]string{}
			}
			s.FileBookmarks[id] = marks
		case "provider":
			p, e := restoreProvider(v, id, previousProviders)
			if e != nil {
				return s, l, e
			}
			s.Providers = append(s.Providers, p)
		case "ai":
			if id != "preferences" || json.Unmarshal(v, &s.AI) != nil {
				return s, l, bad
			}
		case "trust", "identity", "key-link", "credential", "login", "api-key":
			if err := validateExtra(k, v); err != nil {
				return s, l, err
			}
		case "host":
			var p Profile
			if json.Unmarshal(v, &p) != nil || p.Name != id || p.validateStored() != nil {
				return s, l, bad
			}
			p.Credential, p.Key, p.Identity, p.Secret, p.OTPRef = "", "", "", "", ""
			for _, x := range previous {
				if x.Name == id && sameAccount(x, p) {
					p.Credential, p.Key, p.Identity, p.Secret, p.OTPRef = x.Credential, x.Key, x.Identity, x.Secret, x.OTPRef
					break
				}
			}
			s.Hosts = append(s.Hosts, p)
		case "command":
			var c snippet
			if json.Unmarshal(v, &c) != nil || c.Name != id || c.Command == "" {
				return s, l, bad
			}
			s.Snippets = append(s.Snippets, c)
		case "host-group", "command-group", "folder":
			var g string
			if json.Unmarshal(v, &g) != nil || g != id {
				return s, l, bad
			}
			switch kind {
			case "host-group":
				s.HostGroups = append(s.HostGroups, g)
			case "command-group":
				s.SnippetGroups = append(s.SnippetGroups, g)
			case "folder":
				if !validNoteFolder(g) {
					return s, l, bad
				}
				if !slices.Contains(l.Folders, g) {
					l.Folders = append(l.Folders, g)
				}
			}
		case "note":
			var n libraryNote
			if json.Unmarshal(v, &n) != nil || n.ID != id || n.Link != "" || len(n.Body) > maxNoteBody || !validNoteFolder(n.Folder) || l.index(id) >= 0 {
				return s, l, bad
			}
			l.Notes = append(l.Notes, n)
		case "device":
			var d backupDevice
			if id != "preferences" || json.Unmarshal(v, &d) != nil {
				return s, l, bad
			}
			s.Terminal = d.Terminal
			s.StartupWindow = d.StartupWindow
			s.Theme, s.Language, s.GPU, s.Maximized, s.Shortcuts = d.Theme, d.Language, d.GPU, d.Maximized, d.Shortcuts
			s.Display = d.Display
		default:
			return s, l, bad
		}
	}
	for _, n := range l.Notes {
		for f := n.Folder; f != ""; f = folderParent(f) {
			if !slices.Contains(l.Folders, f) {
				l.Folders = append(l.Folders, f)
			}
		}
	}
	for _, f := range slices.Clone(l.Folders) {
		for p := folderParent(f); p != ""; p = folderParent(p) {
			if !slices.Contains(l.Folders, p) {
				l.Folders = append(l.Folders, p)
			}
		}
	}
	s.normalizeHostGroups()
	return s, l, nil
}
func loadPortable(device bool, opts ...backupScope) (portableRecords, error) {
	s, e := loadSettings()
	if e != nil {
		return nil, e
	}
	dir, e := dataDirectory()
	if e != nil {
		return nil, e
	}
	l, e := readNoteLibrary(filepath.Join(dir, "notes.json"))
	if e != nil {
		return nil, e
	}
	return collectBackup(s, l, device, opts...)
}

// A pending journal can be replayed after a process exit between the two renames.
type backupTrust struct{ Base, Target string }
type restoreJournal struct {
	Settings    Settings
	Notes       noteLibrary
	UpdatedKeys []identityRecord `json:",omitempty"`
	RemovedKeys []string         `json:",omitempty"`
	Trust       *backupTrust     `json:",omitempty"`
}

func stageJournal(dir string, j restoreJournal) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, ".restore-pending"), bytes.NewReader(b))
}

func finishRestore(dir string) error {
	file := filepath.Join(dir, ".restore-pending")
	data, e := os.ReadFile(file)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	var j restoreJournal
	if e = json.Unmarshal(data, &j); e != nil {
		return e
	}
	for _, key := range j.UpdatedKeys {
		if !safeID(key.ID) {
			return errors.New("无效的密钥编号")
		}
		if e = saveRecord(key); e != nil {
			return e
		}
	}
	for _, v := range []struct {
		name string
		data any
	}{{"notes.json", j.Notes}, {"settings.json", j.Settings}} {
		b, e := json.Marshal(v.data)
		if e != nil {
			return e
		}
		if e = writeAtomic(filepath.Join(dir, v.name), bytes.NewReader(b)); e != nil {
			return e
		}
	}
	if j.Trust != nil {
		if e = sshconn.MergeTrustFile(filepath.Join(dir, "known_hosts"), j.Trust.Base, j.Trust.Target); e != nil {
			return e
		}
	}
	for _, id := range j.RemovedKeys {
		if !safeID(id) {
			return errors.New("无效的密钥编号")
		}
		if slices.ContainsFunc(j.Settings.Hosts, func(p Profile) bool { return p.Identity == id }) {
			return errors.New("密钥已被使用，不能删除")
		}
		e = os.Remove(filepath.Join(dir, "keys", id+".json"))
		if e != nil && !os.IsNotExist(e) {
			return e
		}
		_ = keyring.Delete(credentialsService, "key-"+id)
	}
	return os.Remove(file)
}
func applyPortable(r, expected portableRecords, device bool, opts ...backupScope) (Settings, error) {
	dir, e := dataDirectory()
	if e != nil {
		return Settings{}, e
	}
	lock, e := filelock.Acquire(filepath.Join(dir, ".library-write.lock"), filelock.Write)
	if e != nil {
		return Settings{}, e
	}
	defer lock.Close()
	if e = finishRestore(dir); e != nil {
		return Settings{}, e
	}
	s, e := loadSettings()
	if e != nil {
		return s, e
	}
	l, e := readNoteLibrary(filepath.Join(dir, "notes.json"))
	if e != nil {
		return s, e
	}
	current, e := collectBackup(s, l, device, opts...)
	if e != nil {
		return s, e
	}
	if !reflect.DeepEqual(current, expected) {
		return s, errors.New("本机数据已更改，请重试")
	}
	if _, present := r["device/preferences"]; present && !device {
		return s, errors.New("备份包含无效记录")
	}
	previous := s
	s, l, e = restorePortable(r, s, l)
	if e != nil {
		return s, e
	}
	j := restoreJournal{Settings: s, Notes: l}
	undo, err := stageExtra(&j, r, current, opts...)
	if err != nil {
		return s, err
	}
	e = stageJournal(dir, j)
	if e == nil {
		e = finishRestore(dir)
	} else {
		undo()
	}
	if e == nil && len(opts) > 0 && opts[0].Credentials {
		needed := savedLoginRefs(j.Settings)
		for k := range savedLoginRefs(previous) {
			if !needed[k] {
				_ = keyring.Delete(credentialsService, k)
			}
		}
	}
	if e == nil && len(opts) > 0 && opts[0].ProviderKeys {
		for _, p := range previous.Providers {
			if strings.HasPrefix(p.KeyRef, "ai-") && !slices.ContainsFunc(j.Settings.Providers, func(v aiProvider) bool { return v.KeyRef == p.KeyRef }) {
				_ = keyring.Delete(credentialsService, p.KeyRef)
			}
		}
	}
	return j.Settings, e
}
func backupBytes(r io.Reader) ([]byte, error) {
	data, e := io.ReadAll(io.LimitReader(r, maxBackup+1))
	if len(data) > maxBackup {
		return nil, errors.New("备份超过64MiB")
	}
	return data, e
}
func recoverRestore(dir string) error {
	lock, e := filelock.Acquire(filepath.Join(dir, ".library-write.lock"), filelock.Write)
	if e != nil {
		return e
	}
	defer lock.Close()
	return finishRestore(dir)
}
