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
	Terminal         terminalDisplay `json:",omitzero"`
	Language, Theme  string
	Shortcuts        map[string]shortcutKey
	StartupWindow    string       `json:",omitempty"`
	WindowSizes      []windowSize `json:",omitzero"`
	WindowPreset     windowSize   `json:",omitzero"`
	Maximized        *bool
	GPU              bool
	Display          string  `json:",omitempty"`
	AutoCheckUpdates *bool   `json:",omitempty"`
	UpdateProxy      *string `json:",omitempty"`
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
	// Earlier builds archived scripts as commands. Normalize remote archives
	// and sync baselines to the same keys as the current local records.
	for key, record := range e.Records {
		name, ok := strings.CutPrefix(key, "command/")
		if !ok {
			continue
		}
		var c snippet
		if json.Unmarshal(record, &c) == nil && c.ShellScript && c.Name == name && name != "" {
			scriptKey := "shell-script/" + scriptBackupID(c)
			if existing, found := e.Records[scriptKey]; found && !bytes.Equal(existing, record) {
				return nil, errors.New("备份包含重复的指令集脚本")
			}
			e.Records[scriptKey] = record
			delete(e.Records, key)
		}
	}
	return e.Records, nil
}

func scriptBackupID(c snippet) string {
	return c.Name + "/" + shaText([]byte(c.Group))
}

func portable(s Settings, l noteLibrary, device bool) portableRecords {
	r := portableRecords{}
	put := func(kind, k string, v any) { r[kind+"/"+k], _ = json.Marshal(v) }
	for _, p := range s.Hosts {
		if p.Tunnel.Address != "" && sshAuthProtocol(p.Protocol) {
			p.Auth = p.authMethod()
		}
		p.Credential, p.Secret, p.OTPRef, p.Identity, p.Key = "", "", "", "", ""
		p.Tunnel.Credential, p.Tunnel.Secret, p.Tunnel.Identity, p.Tunnel.Key = "", "", "", ""
		put("host", p.Name, p)
	}
	for _, g := range s.HostGroups {
		put("host-group", g, g)
	}
	for _, x := range s.Snippets {
		if x.ShellScript {
			put("shell-script", scriptBackupID(x), x)
		} else {
			put("command", x.Name, x)
		}
	}
	for _, g := range s.SnippetGroups {
		put("command-group", g, g)
	}
	for _, n := range l.Notes {
		if n.Link == "" {
			put("note", n.ID, n)
		}
	}
	for id, data := range l.Images {
		put("note-image", id, data)
	}
	for id, data := range l.Files {
		put("note-file", id, data)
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
		put("provider", p.ID, backupProvider{aiProvider: portableProvider(p), Proxy: &p.Proxy, CLIPath: &p.CLIPath})
	}
	put("ai", "preferences", s.AI)
	if device {
		put("device", "preferences", backupDevice{
			Language: s.Language, Theme: s.Theme, Shortcuts: s.Shortcuts, StartupWindow: s.StartupWindow,
			WindowSizes: s.WindowSizes, WindowPreset: s.WindowPreset,
			Maximized: s.Maximized, GPU: s.GPU, Display: s.Display, Terminal: s.Terminal,
			AutoCheckUpdates: &s.AutoCheckUpdates, UpdateProxy: &s.UpdateProxy,
		})
		put("mcp", "preferences", s.MCP)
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
		if sameBackupRecord(k, x, y) || sameBackupRecord(k, y, b) {
			continue
		}
		if !sameBackupRecord(k, x, b) {
			if k == "trust/ssh" && b == nil {
				if combined, ok := mergeInitialSSHTrust(x, y); ok {
					out[k] = combined
					continue
				}
			}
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
	snippets := make(map[[2]string]bool)
	l.Notes = slices.DeleteFunc(slices.Clone(l.Notes), func(n libraryNote) bool { return n.Link == "" })
	l.Images, l.Files = nil, nil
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
		case "mcp":
			var prefs mcpPrefs
			if id != "preferences" || json.Unmarshal(v, &prefs) != nil || prefs.Port < 0 || prefs.Port > 65535 {
				return s, l, bad
			}
			s.MCP = prefs
		case "trust", "identity", "key-link", "tunnel-key-link", "credential", "login", "tunnel-login", "api-key":
			if err := validateExtra(k, v); err != nil {
				return s, l, err
			}
		case "host":
			var p Profile
			if json.Unmarshal(v, &p) != nil || p.Name != id || p.validateStored() != nil {
				return s, l, bad
			}
			p.Credential, p.Key, p.Identity, p.Secret, p.OTPRef = "", "", "", "", ""
			p.Tunnel.Credential, p.Tunnel.Secret, p.Tunnel.Identity, p.Tunnel.Key = "", "", "", ""
			for _, x := range previous {
				if x.Name != id {
					continue
				}
				if sameAccount(x, p) {
					p.Credential, p.Key, p.Identity, p.Secret, p.OTPRef = x.Credential, x.Key, x.Identity, x.Secret, x.OTPRef
				}
				if p.Tunnel.Address != "" && sameAccount(x.Tunnel.profile(), p.Tunnel.profile()) {
					p.Tunnel.Credential, p.Tunnel.Secret = x.Tunnel.Credential, x.Tunnel.Secret
					p.Tunnel.Identity, p.Tunnel.Key = x.Tunnel.Identity, x.Tunnel.Key
				}
				break
			}
			s.Hosts = append(s.Hosts, p)
		case "command", "shell-script":
			var c snippet
			if json.Unmarshal(v, &c) != nil || c.Name == "" || c.Command == "" || c.ScriptFile != "" {
				return s, l, bad
			}
			if kind == "command" && c.Name != id || kind == "shell-script" && (!c.ShellScript || scriptBackupID(c) != id) {
				return s, l, bad
			}
			identity := [2]string{c.Group, c.Name}
			if snippets[identity] {
				return s, l, bad
			}
			snippets[identity] = true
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
			if n.Canvas && (!safeID(id) || n.Document == nil || n.Document.validate() != nil) || !n.Canvas && n.Document != nil {
				return s, l, bad
			}
			l.Notes = append(l.Notes, n)
		case "note-image":
			var raw []byte
			if !safeID(id) || json.Unmarshal(v, &raw) != nil {
				return s, l, bad
			}
			if _, err := notebookImageConfig(raw); err != nil {
				return s, l, err
			}
			if l.Images == nil {
				l.Images = make(map[string][]byte)
			}
			l.Images[id] = raw
		case "note-file":
			var raw []byte
			if !safeID(id) || json.Unmarshal(v, &raw) != nil || len(raw) > notebookMaxFileBytes {
				return s, l, bad
			}
			if l.Files == nil {
				l.Files = make(map[string][]byte)
			}
			l.Files[id] = raw
		case "device":
			var d backupDevice
			if id != "preferences" || json.Unmarshal(v, &d) != nil {
				return s, l, bad
			}
			s.Terminal = d.Terminal
			s.StartupWindow = d.StartupWindow
			s.WindowSizes, s.WindowPreset = d.WindowSizes, d.WindowPreset
			s.normalizeWindowPresets()
			s.Theme, s.Language, s.GPU, s.Maximized, s.Shortcuts = d.Theme, d.Language, d.GPU, d.Maximized, d.Shortcuts
			s.Display = d.Display
			if d.AutoCheckUpdates != nil {
				s.AutoCheckUpdates = *d.AutoCheckUpdates
			}
			if d.UpdateProxy != nil {
				if _, err := httpProxyURL(*d.UpdateProxy); err != nil {
					return s, l, bad
				}
				s.UpdateProxy = *d.UpdateProxy
			}
		default:
			return s, l, bad
		}
	}
	for _, n := range l.Notes {
		if n.Document != nil {
			for b := range n.Document.contents {
				if b.Asset != "" && b.Cloud == nil {
					assets := l.Images
					if b.Kind == "file" {
						assets = l.Files
					}
					if _, ok := assets[b.Asset]; !ok {
						return s, l, bad
					}
				}
			}
		}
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
	dir, e := dataDirectory()
	if e != nil {
		return nil, e
	}
	lock, e := filelock.Acquire(filepath.Join(dir, ".library-write.lock"), filelock.Read)
	if e != nil {
		return nil, e
	}
	s, e := readSettings(dir)
	if e != nil {
		lock.Close()
		return nil, e
	}
	l, e := loadNotebookBackup(filepath.Join(dir, notebookIndex))
	lock.Close()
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
	notes := filepath.Join(dir, notebookIndex)
	for id, data := range j.Notes.Images {
		if !safeID(id) {
			return errors.New("无效的图片编号")
		}
		if e = writeNotebookFile(notes, notebookImages, id, data); e != nil {
			return e
		}
	}
	for id, data := range j.Notes.Files {
		if !safeID(id) || len(data) > notebookMaxFileBytes {
			return errors.New("无效的笔记附件")
		}
		if e = writeNotebookFile(notes, notebookFiles, id, data); e != nil {
			return e
		}
	}
	j.Notes.Images, j.Notes.Files = nil, nil
	for i := range j.Notes.Notes {
		n := &j.Notes.Notes[i]
		if n.Document != nil {
			if e = writeNotebookPage(notes, n.ID, *n.Document); e != nil {
				return e
			}
			n.Document = nil
		}
	}
	b, e := json.Marshal(j.Notes)
	if e != nil {
		return e
	}
	if e = writeAtomic(notes, bytes.NewReader(b)); e != nil {
		return e
	}
	if e = commitSettings(dir, j.Settings); e != nil {
		return e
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
		if slices.ContainsFunc(j.Settings.Hosts, func(p Profile) bool { return p.Identity == id || p.Tunnel.Identity == id }) {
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
	s, e := readSettings(dir)
	if e != nil {
		return s, e
	}
	l, e := loadNotebookBackup(filepath.Join(dir, notebookIndex))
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
	if e == nil && len(opts) > 0 && opts[0].enabled("api-keys") {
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
