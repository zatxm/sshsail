package mobile

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/hostmonitor"
	"github.com/zatxm/sshsail/internal/sshconn"
	"github.com/zatxm/sshsail/internal/term"
)

func sampleHost() host {
	return host{Name: "Demo", Group: "Lab", Account: backup.Account{Address: "server.test", Protocol: "SSH", User: "demo", Port: 22}}
}

func TestPhoneSyncTrustPath(t *testing.T) {
	a := &phone{store: vault{dir: t.TempDir()}}
	path := a.syncTrustPath(config{})
	if path == a.trustPath() || path != app.SyncTrustPath(a.store.dir) {
		t.Fatalf("manual sync trust path: %s", path)
	}
	if a.syncTrustPath(config{HostName: "Demo"}) != a.trustPath() {
		t.Fatal("a selected host must use its existing trust file")
	}
}

func TestMobileKeepAlive(t *testing.T) {
	for seconds, want := range map[int]int{0: 15, 1: 1, 12: 12, 90: 90} {
		h := sampleHost()
		h.KeepAlive = seconds
		cfg, _, err := connectionConfig(h, nil, "", "", nil)
		k := cfg.KeepAlive
		if err != nil || k.Interval != time.Duration(want)*time.Second || k.Timeout != 0 || k.CountMax == nil || *k.CountMax != max(3, (120+want-1)/want) {
			t.Fatalf("interval %d: %+v, %v", seconds, k, err)
		}
	}
}

func TestCommandSendKeepsKeyboard(t *testing.T) {
	a := &phone{}
	a.init(nil)
	defer func() { a.leave() }()
	s := &session{a: a, h: sampleHost(), shell: &sshconn.Shell{}, screen: term.New(40, 12, 50)}
	s.console()
	host := &ui.Tester{Width: 720, Height: 1100, Scale: 2, Document: a.doc}
	v := a.Mount(host)
	defer v.Close()
	v.Event(fego.Event{Kind: fego.Paint})
	touch := func(kind fego.EventKind, el *ui.Element) {
		r := el.Bounds()
		v.Event(fego.Event{Kind: kind, X: (r.X + r.W/2) * host.Scale, Y: (r.Y + r.H/2) * host.Scale, Button: 1})
	}
	input, button := a.command.input, a.command.button
	touch(fego.PointerDown, input)
	touch(fego.PointerUp, input)
	for _, text := range []string{"first", "second"} {
		v.Event(fego.Event{Kind: fego.Text, Text: text})
		touch(fego.PointerDown, button)
		v.Event(fego.Event{Kind: fego.PointerCancel})
		touch(fego.PointerUp, button)
		touch(fego.PointerDown, button)
		touch(fego.PointerUp, input)
		touch(fego.PointerDown, button)
		if !host.Editing || input.Text() != text {
			t.Fatal("press or cancelled tap hid the keyboard or sent the command")
		}
		touch(fego.PointerUp, button)
		v.Event(fego.Event{Kind: fego.Paint})
		if !host.Editing || input.Text() != "" || s.draft != "" {
			t.Fatal("send must clear the input without dismissing the keyboard")
		}
	}
}

func TestVaultSharesOnlyUnchangedRecords(t *testing.T) {
	key := make([]byte, 32)
	v, s, err := openVault(t.TempDir(), key)
	if err != nil {
		t.Fatal(err)
	}
	put(s.Items, "same", "value")
	put(s.Items, "changed", "old")
	s.Base = maps.Clone(s.Items)
	put(s.Items, "changed", "new")
	if err := v.save(s); err != nil {
		t.Fatal(err)
	}
	_, s, err = openVault(v.dir, key)
	if err != nil {
		t.Fatal(err)
	}
	if &s.Items["same"][0] != &s.Base["same"][0] || get[string](s.Base, "changed") != "old" {
		t.Fatal("sync baseline lost or duplicated")
	}
	put(s.Items, "same", "edited")
	if get[string](s.Base, "same") != "value" {
		t.Fatal("edit modified sync baseline")
	}
}

func TestMobileDocumentSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup")
	if err := os.WriteFile(path, []byte("abcd"), 0600); err != nil {
		t.Fatal(err)
	}
	a := phone{pick: func(string) (*os.File, error) { return os.Open(path) }}
	if doc, err := a.readDocument(4); err != nil || string(doc.data) != "abcd" {
		t.Fatalf("exact limit: %q %v", doc.data, err)
	}
	if _, err := a.readDocument(3); err == nil {
		t.Fatal("oversized document accepted")
	}
}

func TestVaultAndCredentialBinding(t *testing.T) {
	dir := t.TempDir()
	key := make([]byte, 32)
	rand.Read(key)
	v, s, err := openVault(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	h, id := sampleHost(), rand.Text()
	if err := writeHost(s.Items, "", h, "test-password", id, false); err != nil {
		t.Fatal(err)
	}
	put(s.Items, "identity/"+id, backup.Identity{Name: "Test", Material: backup.IdentitySecret{Private: []byte("sample-key")}})
	if err := v.save(s); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "vault"))
	if err != nil || bytes.Contains(raw, []byte("test-password")) || bytes.Contains(raw, []byte("sample-key")) {
		t.Fatal("unencrypted vault or missing file", err)
	}
	if _, _, err := openVault(dir, make([]byte, 32)); err == nil {
		t.Fatal("wrong key accepted")
	}
	_, s, err = openVault(dir, key)
	if err != nil || h.login(s.Items).Password != "test-password" || h.identity(s.Items) != id {
		t.Fatal("vault did not reopen", err)
	}
	if err = checkItems((state{Sync: config{Private: true}}).selection(s.Items)); err != nil {
		t.Fatal(err)
	}
	if n := len(s.selection(s.Items)); n != 2 {
		t.Fatal("private records in public selection", n)
	}
	if err = writeHost(s.Items, "", h, "", id, false); err == nil {
		t.Fatal("overwrote host")
	}
	h.Address = "other.test"
	if err = writeHost(s.Items, h.Name, h, "", "", true); err != nil {
		t.Fatal(err)
	}
	if s.Items["login/Demo"] != nil || s.Items["key-link/Demo"] != nil {
		t.Fatal("old authentication retained")
	}
}

func syncState(ctx context.Context, s state) (state, error) {
	return (&cloudClient{s: s}).transfer(ctx, "sync")
}
func TestWebDAVPreservesDesktopAndStopsOnConflict(t *testing.T) {
	h := sampleHost()
	items := backup.Records{}
	if err := writeHost(items, "", h, "private", "", false); err != nil {
		t.Fatal(err)
	}
	archive := backup.Records{}
	put(archive, "host/Remote", map[string]any{"Name": "Remote", "Protocol": "RDP"})
	put(archive, "device/preferences", map[string]bool{"GPU": true})
	page := app.NewNote(archive, "运维/服务器", "巡检")
	page.AppendText("systemctl status")
	if err := app.StoreNote(archive, page); err != nil {
		t.Fatal(err)
	}
	key := "note/" + page.ID
	put(archive, "trust/known_hosts", "unrelated")
	pass := "test-only-pass"
	data, err := backup.Seal(archive, pass)
	if err != nil {
		t.Fatal(err)
	}
	var uploaded []byte
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		if r.Method == "GET" {
			w.Write(data)
			return
		}
		if r.Method != "PUT" || r.Header.Get("If-Match") != `"v1"` {
			t.Error("missing write precondition")
			w.WriteHeader(412)
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		uploaded = raw
	}))
	defer server.Close()
	old := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = old }()
	s, err := syncState(t.Context(), state{Items: items, Sync: config{URL: server.URL + "/data.ssbak", Pass: pass}})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Base) != 5 || len(s.Items) != 6 || !bytes.Equal(s.Items[key], archive[key]) || !bytes.Equal(s.Base[key], archive[key]) || h.login(s.Items).Password != "private" {
		t.Fatal("unexpected local records")
	}
	merged, err := backup.Open(uploaded, pass)
	if err != nil {
		t.Fatal(err)
	}
	if merged["login/Demo"] != nil || merged["host/Demo"] == nil {
		t.Fatal("incorrect scope")
	}
	for k, raw := range archive {
		if !bytes.Equal(merged[k], raw) {
			t.Fatal("modified", k)
		}
	}
	phoneEdit := maps.Clone(s.Items)
	edited := get[note](phoneEdit, key)
	edited.AppendText("phone")
	if err := app.StoreNote(phoneEdit, edited); err != nil {
		t.Fatal(err)
	}
	next, err := app.MergeRecords(s.selection(s.Base), s.selection(phoneEdit), s.selection(merged))
	if err != nil || !bytes.Equal(next[key], phoneEdit[key]) {
		t.Fatal("phone edit was not merged", err)
	}
	page.AppendText("desktop")
	if err := app.StoreNote(merged, page); err != nil {
		t.Fatal(err)
	}
	if _, err := app.MergeRecords(s.selection(s.Base), s.selection(phoneEdit), s.selection(merged)); err == nil {
		t.Fatal("concurrent page edits silently overwritten")
	}
	local := maps.Clone(s.Items)
	h.Address = "changed.test"
	if err = writeHost(local, h.Name, h, "", "", false); err != nil {
		t.Fatal(err)
	}
	s.Items = local
	initial := uploaded
	if _, err = syncState(t.Context(), s); err == nil || !bytes.Equal(initial, uploaded) {
		t.Fatal("conflicting deletion was not stopped")
	}
}
func TestPhonePages(t *testing.T) {
	a := &phone{store: vault{dir: t.TempDir()}, state: state{Items: backup.Records{}}}
	a.init(nil)
	defer func() { a.leave() }()
	tester := ui.NewDocumentTester(a.doc, 360, 720)
	defer tester.Close()
	tester.Step()
	tester.Click(327, 31)
	if a.back == nil {
		t.Fatal("add host is not reachable")
	}
	if e := writeHost(a.Items, "", sampleHost(), "", "", false); e != nil {
		t.Fatal(e)
	}
	s := &session{a: a, h: sampleHost(), screen: term.New(40, 12, 50), reason: "ended"}
	s.view()
	tester.Step()
	if s.canvas == nil {
		t.Fatal("missing terminal canvas")
	}
	a.sessionList()
	if s.canvas != nil {
		t.Fatal("hidden session retained its canvas")
	}
	a.AI = aiConfig{URL: "https://example.invalid", Model: "A B"}
	a.chat = []message{{"user", "hello"}, {"assistant", "reply"}}
	for _, page := range []func(){a.home, a.groups, a.sessionList, a.tools, a.notes, a.settings, a.identities, a.addKey, a.known, a.backups, a.aiSettings, a.assistant,
		a.security, a.about, a.updates, a.terminalSettings, a.credentials, a.exportKeys, a.lockForm,
		func() { a.providerForm(app.AIProvider{}) }, func() { a.importHosts("") }, func() { a.exportHosts("", "") }} {
		page()
		tester.Step()
	}
	for _, kind := range app.SyncKinds() {
		a.syncForm(config{Target: app.SyncTarget{Kind: kind}})
		tester.Step()
	}
}
func TestMalformedInput(t *testing.T) {
	for _, name := range []string{"", "..", "../file", "/path", "a\\b", "a\x00b", "a\nb"} {
		if component(name) {
			t.Fatal(name)
		}
	}
	for k, v := range map[string]string{"identity/x": `{}`, "host/Demo": `{"Name":"Other"}`, "key-link/x": `{}`, "command/x": `{"Name":"x","Command":"test","ShellScript":true}`} {
		if checkItems(backup.Records{k: json.RawMessage(v)}) == nil {
			t.Fatal(k)
		}
	}
}

// The welcome card must fit its content even on a tall screen. Its primary
// action stays near the heading with no full-width logo above it.
func TestWelcomeCard(t *testing.T) {
	for _, width := range []int{320, 384} {
		a := &phone{}
		a.init(nil)
		view := ui.NewDocumentTester(a.doc, width, 720)
		img := view.Snapshot()
		if img.RGBAAt(width/2, 380) != paper {
			t.Fatalf("welcome card fills the screen at %d", width)
		}
		view.Click(float32(width)/2, 190)
		if a.back == nil {
			t.Errorf("welcome action shifted below the fold at %d", width)
		}
		view.Close()
		a.leave()
	}
}

func TestUpdatePreferencesAndForeground(t *testing.T) {
	dir := t.TempDir()
	key := make([]byte, 32)
	v, s, err := openVault(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	a := &phone{store: v, state: s}
	a.init(nil)
	defer func() { a.leave() }()
	a.DisableAutoUpdate = false
	if !a.canAutoUpdate() {
		t.Fatal("home should allow checking for releases")
	}
	for _, flag := range []*bool{&a.DisableAutoUpdate, &a.locked, &a.background, &a.busy, &a.syncing} {
		*flag = true
		if a.canAutoUpdate() {
			t.Fatal("automatic check when disabled or unavailable")
		}
		*flag = false
	}
	a.updates()
	if a.canAutoUpdate() {
		t.Fatal("automatic prompt during editing")
	}
	a.DisableAutoUpdate = true
	put(a.Items, "proxy/preferences", map[string]any{"ProxyURL": "socks5://127.0.0.1:1081", "UseUpdateProxy": true})
	if err := v.save(a.state); err != nil {
		t.Fatal(err)
	}
	_, saved, err := openVault(dir, key)
	if err != nil || !saved.DisableAutoUpdate || !saved.updateProxy() {
		t.Fatal("lost update preferences", err)
	}
}

func TestPhoneMonitorDisks(t *testing.T) {
	p := diskPanel{Element: tile().Hidden(true)}
	display := ui.NewTester(scroll(p.Element), 320, 600)
	defer display.Close()
	disks := []hostmonitor.Disk{
		{Mount: "/", Total: 40 << 30, Used: 9 << 30},
		{Mount: "/data", Total: 2 << 40, IO: hostmonitor.Transfer{Valid: true}},
	}
	p.update(disks)
	display.Step()
	if len(p.rows) != 2 || p.rows[0].read.Text() != "—" || p.rows[1].write.Text() != "0.0 B/s" {
		t.Fatal("unexpected disk list or missing sample shown as zero")
	}
	first := p.rows[0]
	disks[0].IO = hostmonitor.Transfer{Valid: true, Read: 2048, Write: 3 << 20}
	p.update(disks)
	display.Step()
	if p.rows[0] != first || first.read.Text() != "2.0 KiB/s" || first.write.Text() != "3.0 MiB/s" ||
		first.usage.Text() != "9.0 GiB / 40.0 GiB" || first.read.Bounds().Y != first.write.Bounds().Y {
		t.Fatal("wrong rate, layout or row rebuilt")
	}
	p.update(disks[1:])
	display.Step()
	if len(p.rows) != 1 || p.rows[0].usage.Text() != "0.0 B / 2.0 TiB" {
		t.Fatal("removed disk still visible")
	}
	before := display.Snapshot()
	disks[1].Mount = "/another-mount"
	p.update(disks[1:])
	display.Step()
	if !bytes.Equal(before.Pix, display.Snapshot().Pix) {
		t.Fatal("mount path changed the single-disk display")
	}
	p.update(nil)
	display.Step()
	if len(p.rows) != 0 {
		t.Fatal("empty disk section retained old rows")
	}
}

func TestSessionServiceLifetime(t *testing.T) {
	var starts []bool
	a := &phone{sessionService: func(on bool) { starts = append(starts, on) }}
	first, second := &session{a: a}, &session{a: a}
	a.sessions = []*session{first, second}
	a.updateSessionService()
	first.phase = sshconn.PhaseConnected
	a.updateSessionService()
	second.phase = sshconn.PhaseConnected
	a.updateSessionService()
	first.end("disconnected")
	if len(starts) != 1 || !starts[0] {
		t.Fatalf("foreground service should be shared: %v", starts)
	}
	a.remove(second)
	a.remove(first)
	if len(starts) != 2 || starts[1] {
		t.Fatalf("last session did not stop service: %v", starts)
	}
}

func TestPhoneChatChoiceKeepsArrowSeparate(t *testing.T) {
	for _, icon := range []string{"terminal", ""} {
		button := chatChoice("选择连接").Width(134)
		choiceLabel(button, icon, "短名")
		display := ui.NewTester(button, 134, 40)
		before := display.Snapshot()
		choiceLabel(button, icon, strings.Repeat("production-主机", 10))
		display.Step()
		after := display.Snapshot()
		// The last 19 pixels contain only the disclosure icon and right inset.
		changed := false
		for y := 0; y < 40; y++ {
			for x := 0; x < 134; x++ {
				if before.RGBAAt(x, y) != after.RGBAAt(x, y) {
					if x >= 115 {
						t.Fatalf("label overlaps icon at %d,%d", x, y)
					}
					changed = true
				}
			}
		}
		if !changed {
			t.Fatal("selection label did not update")
		}
		display.Close()
	}
}

func TestPhoneChatSessionPicker(t *testing.T) {
	a := &phone{state: state{Items: backup.Records{}, AI: aiConfig{URL: "https://example.invalid", Model: "long-name-chat-model"}}}
	a.init(nil)
	defer func() { a.leave() }()
	s := &session{a: a, h: sampleHost(), phase: sshconn.PhaseConnected}
	s.h.Name = strings.Repeat("server", 9)
	a.sessions = []*session{s}
	a.newChat(false, s)
	test := ui.NewDocumentTester(a.doc, 360, 720)
	defer test.Close()
	test.Click(200, 567)
	if !a.doc.OverlayOpen() {
		t.Fatal("session choices did not open")
	}
	test.Click(100, 347)
	if a.chatSession != nil || a.doc.OverlayOpen() {
		t.Fatal("could not clear selected terminal")
	}
	test.Click(48, 567)
	if !a.doc.OverlayOpen() {
		t.Fatal("mode choices did not open")
	}
	test.Click(100, 409)
	if !a.general || a.chatSession != nil {
		t.Fatal("general chat retained terminal selection")
	}
}
