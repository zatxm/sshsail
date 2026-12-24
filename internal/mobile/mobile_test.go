package mobile

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/backup"
)

func sampleHost() host {
	return host{Name: "Demo", Group: "Lab", Account: backup.Account{Address: "server.test", Protocol: "SSH", User: "demo", Port: 22}}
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
	if err = checkItems(selected(s.Items, true)); err != nil {
		t.Fatal(err)
	}
	if n := len(selected(s.Items, false)); n != 2 {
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

func TestWebDAVPreservesDesktopAndStopsOnConflict(t *testing.T) {
	h := sampleHost()
	items := backup.Records{}
	if err := writeHost(items, "", h, "private", "", false); err != nil {
		t.Fatal(err)
	}
	archive := backup.Records{}
	put(archive, "host/Remote", map[string]any{"Name": "Remote", "Protocol": "RDP"})
	put(archive, "device/preferences", map[string]bool{"GPU": true})
	put(archive, "note/Canvas", map[string]any{"ID": "Canvas", "Canvas": true, "Document": map[string]any{}})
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
	if len(s.Base) != 2 || len(s.Items) != 3 || h.login(s.Items).Password != "private" {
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
	a.AI = aiConfig{URL: "https://example.invalid", Model: "A B"}
	a.chat = []message{{"user", "hello"}, {"assistant", "reply"}}
	for _, page := range []func(){a.home, a.groups, a.sessionList, a.tools, a.notes, a.settings, a.identities, a.addKey, a.known, a.backups, a.aiSettings, a.assistant} {
		page()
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
