package app

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"image"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/keyidentity"
)

func hostTransferHome(t *testing.T) {
	t.Helper()
	old := runningDataDir
	runningDataDir = t.TempDir()
	keyring.MockInit()
	t.Cleanup(func() { runningDataDir = old })
}

func TestHostTransferRoundTrip(t *testing.T) {
	hostTransferHome(t)
	gen, err := keyidentity.Generate("fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	id, err := storeIdentity("shared key", gen.Private, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	c := sharedCredential{rand.Text(), "shared login", "alice", rand.Text()}
	password, otp, tunnel := rand.Text(), rand.Text(), rand.Text()
	for ref, v := range map[string]string{"password-" + password: "private pass", "otp-" + otp: "JBSWY3DPEHPK3PXP", "password-" + c.Secret: "shared pass", "password-" + tunnel: "tunnel pass"} {
		if err := credentials.Set(ref, v); err != nil {
			t.Fatal(err)
		}
	}
	cfg := Settings{HostGroups: []string{"A/empty", "B"}, Credentials: []sharedCredential{c}, Hosts: []Profile{
		{Name: "hop", Group: "A", Address: "hop.internal", Protocol: "SSH", Port: 22, Auth: "key", Identity: id.ID},
		{Name: "web", Group: "A/team", Address: "web.internal", Protocol: "SSH", Port: 2200, User: "bob", Auth: "auto", Identity: id.ID, JumpHost: "hop", Secret: password, LoginCommand: "run secret"},
		{Name: "app", Group: "A/team", Address: "app.internal", Protocol: "SSH", Port: 22, Auth: "auto", Credential: c.ID, OTPRef: otp, Tunnel: sshTunnel{Address: "proxy", Port: 22, Auth: "auto", Secret: tunnel, Identity: id.ID}},
		{Name: "other", Group: "B", Address: "other", Protocol: "SSH", Port: 22, Auth: "auto", Credential: c.ID},
	}}
	cfg.normalizeHostGroups()
	subset := cfg.selectHosts("A", "")
	if len(subset.Hosts) != 3 || !slices.Equal(subset.Folders, []string{"A", "A/empty", "A/team"}) || len(cfg.selectHosts("", "web").Hosts) != 1 {
		t.Fatal("wrong host scope")
	}
	plain, err := cfg.encodeHosts(subset, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(plain, []byte(`"cipher":`)) {
		t.Fatal("unexpected cipher in plain export")
	}
	for _, v := range []string{password, otp, c.Secret, id.ID, c.ID, tunnel, "private pass", "shared pass", "tunnel pass", "run secret", "JBSWY3DPEHPK3PXP", "LoginCommand", "Identity", "Credential", "Secret", "OTPRef", "PRIVATE KEY"} {
		if bytes.Contains(plain, []byte(v)) {
			t.Fatalf("plaintext contains %s", v)
		}
	}
	doc, err := decodeHosts(plain, hostExportKeys{})
	if err != nil || len(doc.Hosts) != 3 || doc.Hosts[2].User != "alice" || len(doc.Keys) > 0 {
		t.Fatal("plaintext", err)
	}
	k := generateHostKeys()
	encrypted, err := cfg.encodeHosts(cfg.selectHosts("", ""), &k, nil)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(encrypted, &fields) != nil || len(fields) != 3 || fields["format"] == nil || fields["salt"] == nil || fields["payload"] == nil {
		t.Fatal("encrypted export should only contain format, salt and payload")
	}
	fields["cipher"] = json.RawMessage(`"AES-256-GCM"`)
	previous, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if restored, err := decodeHosts(previous, k); err != nil || len(restored.Hosts) != len(cfg.Hosts) {
		t.Fatal("previous export", err)
	}
	for _, v := range []string{"hop.internal", k.Key, k.Secret, k.DataKey, "alice", "run secret", "private pass", id.ID, c.ID} {
		if bytes.Contains(encrypted, []byte(v)) {
			t.Fatal("leaked secret or metadata")
		}
	}
	for _, bad := range []hostExportKeys{{"bad", k.Secret, k.DataKey}, {k.Key, "bad", k.DataKey}, {k.Key, k.Secret, "bad"}, {}} {
		if _, err := decodeHosts(encrypted, bad); !errors.Is(err, errHostKeys) {
			t.Fatal("accepted wrong key", err)
		}
	}
	var envelope hostDocument
	if json.Unmarshal(encrypted, &envelope) != nil {
		t.Fatal("invalid JSON")
	}
	envelope.Payload[15] ^= 1
	corrupted, _ := json.Marshal(envelope)
	if _, err = decodeHosts(corrupted, k); !errors.Is(err, errHostKeys) {
		t.Fatal("accepted corrupted ciphertext")
	}
	hostTransferHome(t)
	local, err := saveExportKeys("", generateHostKeys())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "hosts.json")
	if err = os.WriteFile(file, encrypted, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = readHostSource("SshSail", file, hostSourceInput{}); !errors.Is(err, errHostKeys) {
		t.Fatal("no retry", err)
	}
	restored, _, err := readHostSource("SshSail", file, hostSourceInput{keys: k})
	if err != nil || len(restored.Keys) != 1 || len(restored.Credentials) != 1 {
		t.Fatal(err)
	}
	dest, n, err := restored.importInto("")
	if err != nil || n != 4 {
		t.Fatal(n, err)
	}
	if dest.ExportKeyRef != local.ExportKeyRef || len(dest.Credentials) != 1 || !slices.Equal(dest.HostGroups, cfg.HostGroups) {
		t.Fatal("damaged existing settings or folders")
	}
	a, b, d, e := dest.Hosts[0], dest.Hosts[1], dest.Hosts[2], dest.Hosts[3]
	if a.Identity == "" || a.Identity != b.Identity || d.Tunnel.Identity != a.Identity || b.JumpHost != a.Name || b.LoginCommand != "run secret" || d.Credential == "" || d.Credential != e.Credential || d.Credential != dest.Credentials[0].ID {
		t.Fatal("broken links")
	}
	if _, _, err = unlockIdentity(a.Identity); err != nil {
		t.Fatal(err)
	}
	for key, v := range map[string]string{"password-" + b.Secret: "private pass", "password-" + d.Tunnel.Secret: "tunnel pass", "password-" + dest.Credentials[0].Secret: "shared pass", "otp-" + d.OTPRef: "JBSWY3DPEHPK3PXP"} {
		if got, err := credentials.Get(key); err != nil || got != v {
			t.Fatal("lost password, seed or tunnel credentials", err)
		}
	}
	if _, n, err = restored.importInto(""); err != nil || n != 0 {
		t.Fatal("duplicate hosts", n, err)
	}
	if keys, err := identities(); err != nil || len(keys) != 1 {
		t.Fatal("duplicate keys")
	}
	if _, err = saveExportKeys(local.ExportKeyRef, k); err != nil {
		t.Fatal(err)
	}
	if _, _, err = readHostSource("SshSail", file, hostSourceInput{}); err != nil {
		t.Fatal("automatic unlock", err)
	}
}

func TestHostTransferFileKey(t *testing.T) {
	hostTransferHome(t)
	pass := "pass-1234"
	key, err := keyidentity.Generate("test", []byte(pass))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "external_key")
	if err = os.WriteFile(file, key.Private, 0600); err != nil {
		t.Fatal(err)
	}
	s := Settings{Hosts: []Profile{{Name: "dev", Protocol: "SSH", Address: "dev", Port: 22, Auth: "key", Key: file}}}
	s.Hosts[0].trialKeyPass = pass
	if err := saveHostSecrets(Profile{}, &s.Hosts[0], "", "", false, false); err != nil {
		t.Fatal(err)
	}
	b := s.selectHosts("", "dev")
	plain, err := s.encodeHosts(b, nil, nil)
	if err != nil || bytes.Contains(plain, []byte("external_key")) || bytes.Contains(plain, []byte(pass)) || bytes.Contains(plain, []byte(s.Hosts[0].KeyPassRef)) {
		t.Fatal("file path in plaintext", err)
	}
	keys := generateHostKeys()
	data, err := s.encodeHosts(b, &keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := decodeHosts(data, keys)
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Hosts[0].Password != "" || bundle.Hosts[0].KeyPassRef != "" {
		t.Fatal("file passphrase exported as host password or local reference")
	}
	b.Hosts[0].KeyPassRef = ""
	if _, err := s.encodeHosts(b, &keys, func(name string) (string, error) { return pass, nil }); err != nil {
		t.Fatal("manual passphrase", err)
	}
	dest, n, err := bundle.importInto("")
	if err != nil || n != 1 || dest.Hosts[0].Key != "" {
		t.Fatal(n, err)
	}
	if _, _, err = unlockIdentity(dest.Hosts[0].Identity); err != nil {
		t.Fatal(err)
	}
}

func TestHostTransferMerge(t *testing.T) {
	hostTransferHome(t)
	p := Profile{Name: "entry", Protocol: "SSH", Port: 22, Address: "example.org", User: "me"}
	if err := saveSettings(Settings{Hosts: []Profile{p}, HostGroups: []string{"target"}}); err != nil {
		t.Fatal(err)
	}
	dup := p
	dup.Name, dup.Address = "alias", "EXAMPLE.ORG."
	newHost := p
	newHost.User, newHost.JumpHost = "someone", "alias"
	b := HostBundle{Folders: []string{"src/empty"}, Hosts: []hostTransfer{{Profile: dup}, {Profile: newHost}, {Profile: newHost}}}
	s, n, err := b.importInto("target")
	if err != nil || n != 1 || len(s.Hosts) != 2 || s.Hosts[0] != p || s.Hosts[1].Group != "target" || s.Hosts[1].Name == p.Name || s.Hosts[1].JumpHost != "entry" || len(s.HostGroups) != 1 {
		t.Fatal(s.Hosts, n, err)
	}
	b.Hosts[0].Address = "test.org"
	b.Hosts[1].Secret = rand.Text()
	if _, _, e := b.importInto(""); e == nil {
		t.Fatal("accepted local keyring reference")
	}
	again, err := loadSettings()
	if err != nil || len(again.Hosts) != 2 || len(again.HostGroups) != 1 {
		t.Fatal("partial write", err)
	}
	if _, _, e := b.importInto("missing"); e == nil {
		t.Fatal("missing folder")
	}
}

func TestHostTransferKeySync(t *testing.T) {
	hostTransferHome(t)
	keys := generateHostKeys()
	cfg, err := saveExportKeys("", keys)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(runningDataDir, "settings.json"))
	if err != nil || bytes.Contains(data, []byte(keys.Secret)) || bytes.Contains(data, []byte(keys.Key)) || bytes.Contains(data, []byte(keys.DataKey)) {
		t.Fatal("secrets saved in settings", err)
	}
	scope := backupScope{}
	records, err := collectBackup(cfg, noteLibrary{}, true, scope)
	if err != nil || records[exportKeysRecord] != nil || scope.enabled("export-keys") {
		t.Fatal("opt-in required", err)
	}
	scope.set("export-keys", true)
	records, err = collectBackup(cfg, noteLibrary{}, true, scope)
	if err != nil || records[exportKeysRecord] == nil {
		t.Fatal(err)
	}
	sealed, err := backup.Seal(scope.describe(scope.part(records, true)), "test backup password")
	if err != nil || bytes.Contains(sealed, []byte(keys.DataKey)) {
		t.Fatal(err)
	}
	hostTransferHome(t)
	remote, err := unsealBackup(sealed, "test backup password")
	if err != nil {
		t.Fatal(err)
	}
	local, err := collectBackup(Settings{}, noteLibrary{}, true, scope)
	if err != nil {
		t.Fatal(err)
	}
	merged, err := mergePortable(nil, local, scope.part(remote, true))
	if err != nil {
		t.Fatal(err)
	}
	got, err := applyPortable(merged, local, true, scope)
	if err != nil {
		t.Fatal(err)
	}
	if k, e := got.exportKeys(); e != nil || k != keys || got.ExportKeyRef == cfg.ExportKeyRef {
		t.Fatal("cross-device export keys", e)
	}
	scope.set("export-keys", false)
	if scope.part(records, true)[exportKeysRecord] != nil {
		t.Fatal("opt-out failed")
	}
}

func TestHostTransferDialogs(t *testing.T) {
	hostTransferHome(t)
	a := &workspace{ctx: t.Context(), hostPanelOpen: true, guard: &appGuard{}}
	a.build()
	a.buildControlPanel()
	host := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: minWindowHeight, Scale: 1}}
	v := a.doc.Mount(host)
	defer v.Close()
	if !a.hostExportItem("", "").Disabled || a.hostImportItem("").Disabled {
		t.Fatal("empty scope")
	}
	a.cfg.Hosts = []Profile{{Name: "web", Protocol: "SSH", Address: "localhost", Port: 22, Group: "A/child"}}
	if a.hostExportItem("A", "").Disabled || !a.hostExportItem("B", "").Disabled {
		t.Fatal("wrong folder scope")
	}
	check := func(labels ...string) {
		v.Event(fego.Event{Kind: fego.Paint})
		for _, label := range labels {
			if host.node(label).ID == 0 {
				t.Errorf("missing control %s", label)
			}
		}
		a.doc.CloseDialog()
	}
	a.hostImportItem("").Action()
	check("选择文件", "导入")
	a.hostExportItem("", "web").Action()
	v.Event(fego.Event{Kind: fego.Paint})
	cancel := host.node("取消").Bounds
	plain, encrypted := host.node("原文导出").Bounds, host.node("加密导出").Bounds
	if host.node("导出").ID != 0 || cancel.Empty() || plain.Min.X <= cancel.Max.X || encrypted.Min.X <= plain.Max.X ||
		plain.Min.Y != cancel.Min.Y || plain.Max.Y != cancel.Max.Y || encrypted.Min.Y != cancel.Min.Y || encrypted.Max.Y != cancel.Max.Y {
		t.Fatalf("expected three aligned footer actions, got %v %v %v", cancel, plain, encrypted)
	}
	if !host.node("加密导出").Disabled || host.node("原文导出").Disabled {
		t.Fatal("without export keys only plain export should be enabled")
	}
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: host.node("前往安全设置").ID, Action: "press"})
	v.Event(fego.Event{Kind: fego.Paint})
	if a.currentDialog() != nil || a.page != "security" {
		t.Fatal("export link should navigate to Security without opening a dialog")
	}
	v.Event(fego.Event{Kind: fego.AccessAction, AccessID: host.node("主机导出密钥").ID, Action: "press"})
	check("自动生成", "保存")
	cfg, err := saveExportKeys("", generateHostKeys())
	if err != nil {
		t.Fatal(err)
	}
	a.cfg.ExportKeyRef = cfg.ExportKeyRef
	a.hostExportItem("A", "").Action()
	v.Event(fego.Event{Kind: fego.Paint})
	if host.node("加密导出").Disabled {
		t.Fatal("encrypted export disabled with saved keys")
	}
	check("原文导出", "加密导出")
}

func TestHostImportRowAlignment(t *testing.T) {
	for _, scale := range []float32{1, 1.25, 1.5, 2} {
		a := &workspace{}
		pass := a.secretEditor(ui.TextInput("").FloatingLabel("导出密码"), "显示密码", "隐藏密码")
		skip := ui.Button("仅导入连接", nil)
		row := hostImportRow(pass.row, ui.Button("解锁", nil), skip)
		a.doc = ui.View(ui.Column(row).Padding(20))
		h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: int(620 * scale), Height: int(420 * scale), Scale: scale}}
		view := a.doc.Mount(h)
		// Measure painted edges because floating labels and input groups have different bounds.
		check := func(label string, buttons ...string) {
			view.Event(fego.Event{Kind: fego.Paint})
			img := h.Snapshot()
			edges := func(r image.Rectangle) (int, int) {
				top, bottom := r.Max.Y, 0
				for y := r.Min.Y; y < r.Max.Y; y++ {
					if img.RGBAAt((r.Min.X+r.Max.X)/2, y).R < 250 {
						top, bottom = min(top, y), y+1
					}
				}
				return top, bottom
			}
			field := h.node(label).Bounds
			top, bottom := edges(field.Inset(-int(6 * scale)))
			right := field.Max.X
			for _, name := range buttons {
				b := h.node(name).Bounds
				y0, y1 := b.Min.Y, b.Max.Y
				if name != "选择文件" {
					y0, y1 = edges(b)
				}
				if field.Empty() || b.Empty() || b.Min.X < right || top != y0 || bottom != y1 {
					t.Errorf("scale %g: %s edges %d..%d, %s edges %d..%d (%v, %v)", scale, label, top, bottom, name, y0, y1, field, b)
				}
				right = b.Max.X
			}
		}
		check("导出密码", "解锁", "仅导入连接")
		skip.Hidden(true)
		check("导出密码", "解锁")
		a.importHostDialog("")
		check("导入类型", "选择文件")
		view.Close()
	}
}

type failingHostVault struct {
	credentialStore
	created []string
}

func (v *failingHostVault) Set(key, value string) error {
	if len(v.created) > 0 {
		return errors.New("vault full")
	}
	v.created = append(v.created, key)
	return v.credentialStore.Set(key, value)
}
func TestHostTransferRollback(t *testing.T) {
	hostTransferHome(t)
	vault := &failingHostVault{credentialStore: credentials}
	credentials = vault
	t.Cleanup(func() { credentials = vault.credentialStore })
	b := HostBundle{Hosts: []hostTransfer{
		{Profile: Profile{Name: "one", Protocol: "SSH", Address: "one", Port: 22}, Password: "fixture"},
		{Profile: Profile{Name: "two", Protocol: "SSH", Address: "two", Port: 22}, Password: "fixture"},
	}}
	if _, _, err := b.importInto(""); err == nil || len(vault.created) != 1 {
		t.Fatal("expected second write failure", err)
	}
	if _, e := vault.Get(vault.created[0]); !errors.Is(e, keyring.ErrNotFound) {
		t.Fatal("orphan password", e)
	}
	if s, e := loadSettings(); e != nil || len(s.Hosts) > 0 {
		t.Fatal("partially imported hosts", e)
	}
}
