package mobile

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/sshconn"
)

func TestHostTreeExchange(t *testing.T) {
	h := sampleHost()
	h.Group = "Lab/East"
	r := backup.Records{}
	if err := writeHost(r, "", h, "fixture-password", "", false); err != nil {
		t.Fatal(err)
	}
	collapsed := map[string]bool{"Lab": true}
	if rows := hostTree(r, "", collapsed); len(rows) != 1 || rows[0].count != 1 {
		t.Fatal(rows)
	}
	if rows := hostTree(r, "server.test", collapsed); len(rows) != 3 || rows[2].depth != 2 {
		t.Fatal(rows)
	}
	k := app.NewHostKeys()
	for _, key := range []*app.HostKeys{nil, &k} {
		raw, err := app.ExportHostRecords(r, "Lab", "", key)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte("fixture-password")) {
			t.Fatal("secret exported as plaintext")
		}
		if key != nil {
			if _, _, e := app.ReadHostDocument("SshSail", "demo.json", raw, app.NewHostKeys(), "", false); e == nil {
				t.Fatal("incorrect keys succeeded")
			}
		}
		b, _, err := app.ReadHostDocument("SshSail", "demo.json", raw, k, "", false)
		if err != nil {
			t.Fatal(err)
		}
		target := backup.Records{}
		if n, e := b.ImportRecords(target, "", "SshSail", false); e != nil || n != 1 {
			t.Fatal(n, e)
		}
		if e := checkItems(target); e != nil {
			t.Fatal(e)
		}
		if (h.login(target).Password != "") == (key == nil) {
			t.Fatal("unexpected credentials")
		}
		if n, e := b.ImportRecords(target, "", "SshSail", false); e != nil || n != 0 {
			t.Fatal("duplicate import", n, e)
		}
		if e := app.ChangeHostFolder(target, "Lab", "", "Servers", false); e != nil {
			t.Fatal(e)
		}
		if got := get[host](target, "host/Demo").Group; got != "Servers/East" {
			t.Fatal(got)
		}
		if e := app.ChangeHostFolder(target, "Servers", "", "", true); e != nil {
			t.Fatal(e)
		}
		if got := get[host](target, "host/Demo"); got.Group != "" || got.Name == "" {
			t.Fatal(got)
		}
		dropHost(target, "Demo")
		if len(target) != 0 {
			t.Fatal("orphaned records", len(target))
		}
	}
}
func TestPhoneArchiveScopeAndLock(t *testing.T) {
	v, s, e := openVault(t.TempDir(), make([]byte, 32))
	if e != nil {
		t.Fatal(e)
	}
	s.Lock, e = s.Lock.Change("", "phone-test", false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Lock.Change("incorrect", "", true); e == nil {
		t.Fatal("lock removed")
	}
	setPalette(s.Items, app.PaletteNames()[0])
	storeProvider(s.Items, app.AIProvider{ID: rand.Text(), Kind: "OpenAI", Name: "test", Endpoint: "https://example.invalid/v1", Model: "Test Name"}, "test-api-key")
	put(s.Items, "export-keys/hosts", app.NewHostKeys())
	if e = v.save(s); e != nil {
		t.Fatal(e)
	}
	_, s, e = openVault(v.dir, make([]byte, 32))
	if e != nil || !s.Lock.Check("phone-test") {
		t.Fatal(e)
	}
	if got := s.selection(s.Items); len(got) != 1 || got["device/preferences"] == nil {
		t.Fatal("private data in public backup")
	}
	s.Scope.AI = true
	s.Scope.ExportKeys = true
	storeProvider(s.Items, app.AIProvider{ID: "cli", Kind: "Codex CLI"}, "unused")
	if got := s.selection(s.Items); got["provider/cli"] != nil || got["api-key/cli"] != nil {
		t.Fatal("CLI data in backup")
	}

	data, e := backup.Seal(s.Scope.Describe(s.Scope.SelectRecords(s.Items)), "backup-test")
	if e != nil {
		t.Fatal(e)
	}
	r, e := app.OpenArchiveInPlace(data, "backup-test")
	if e != nil {
		t.Fatal(e)
	}
	restore := state{Items: s.Scope.SelectRecords(r)}
	if err := checkItems(restore.Items); err != nil {
		t.Fatal(err)
	}
	p := restore.providers()[0]
	if restore.apiKey(p) != "test-api-key" || restore.paletteName() != s.paletteName() {
		t.Fatal("restore failed")
	}
	p.Endpoint = "https://other.invalid"
	if restore.apiKey(p) != "" {
		t.Fatal("key reused after endpoint switch")
	}
	desktop := backup.Records{}
	put(desktop, "device/preferences", map[string]any{"Theme": "classic", "GPU": true})
	applySelection(desktop, nil, s.selection(s.Items))
	if f := get[backup.Records](desktop, "device/preferences"); get[string](f, "Theme") != "classic" || !get[bool](f, "GPU") {
		t.Fatal("lost desktop preferences")
	}
}
func TestMobileAgentAndGeneral(t *testing.T) {
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			io.WriteString(w, `{"data":[{"id":"Test Name"}]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		i := n.Add(1)
		general := i == 4
		if r.URL.Path != "/v1/chat/completions" || !bytes.Contains(b, []byte("Test Name")) || bytes.Contains(b, []byte("new_terminal")) || (bytes.Contains(b, []byte("open_host")) == general) {
			t.Error("incorrect mobile tools or model")
		}
		if general {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\ndata: [DONE]\n\n")
			return
		}
		name, arguments := "open_host", `{"host":"Dem"}`
		if i == 5 {
			name, arguments = "set_preferences", `{"terminal_palette":"SshSail"}`
		}
		if i == 6 {
			name, arguments = "set_preferences", `{"theme":"dark"}`
		}
		if i == 3 {
			name = "new_terminal"
			arguments = "{}"
		}
		call := map[string]any{"type": "function", "function": map[string]string{"name": name, "arguments": arguments}}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"tool_calls": []any{call}}}}})
	}))
	defer server.Close()
	a := &phone{state: state{Items: backup.Records{}}}
	if e := writeHost(a.Items, "", sampleHost(), "", "", false); e != nil {
		t.Fatal(e)
	}
	job := &aiTask{a: a}
	p := app.AIProvider{Kind: "OpenAI", Name: "test", Endpoint: server.URL + "/v1", Model: "Test Name"}
	ctx := t.Context()
	if models, e := p.MobileModels(ctx, "", ""); e != nil || !slices.Contains(models, p.Model) {
		t.Fatal(models, e)
	}
	question := []app.AIMessage{{Role: "user", Content: "test"}}
	ask := func(app.AIAction) error { return context.Canceled }
	if _, _, e := p.MobileAnswer(ctx, "", "", false, question, app.AIPreferences{}, nil, ask, job.apply); !errors.Is(e, context.Canceled) || job.navigate != nil {
		t.Fatal("denied action executed", e)
	}
	allow := app.AIPreferences{Permission: 2}
	if answer, _, e := p.MobileAnswer(ctx, "", "", false, question, allow, nil, ask, job.apply); e != nil || job.navigate == nil || !strings.Contains(answer, "Demo") {
		t.Fatal(answer, e)
	}
	if _, _, e := p.MobileAnswer(ctx, "", "", false, question, allow, nil, ask, job.apply); e == nil {
		t.Fatal("desktop tool accepted")
	}
	partial := ""
	if answer, _, e := p.MobileAnswer(ctx, "", "", true, question, allow, func(s string) { partial = s }, nil, nil); e != nil || partial != "Hi" || answer != "Hi" {
		t.Fatal(answer, partial, e)
	}
	var err error
	a.store, a.state, err = openVault(t.TempDir(), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	setPalette(a.Items, app.PaletteNames()[0])
	if _, _, e := p.MobileAnswer(ctx, "", "", false, question, allow, nil, ask, job.apply); e != nil || a.paletteName() != "" {
		t.Fatal("palette not changed", e)
	}
	if _, _, e := p.MobileAnswer(ctx, "", "", false, question, allow, nil, ask, job.apply); e == nil {
		t.Fatal("desktop setting accepted")
	}
	p.Kind = "Codex CLI"
	if _, _, e := p.MobileAnswer(ctx, "", "", true, question, allow, nil, nil, nil); e == nil {
		t.Fatal("CLI accepted")
	}
}

func TestSSHRouteCredentials(t *testing.T) {
	h := sampleHost()
	hop := h
	hop.Name, hop.Address = "Gateway", "gw.test"
	h.JumpHost = hop.Name
	r := backup.Records{}
	if err := writeHost(r, "", hop, "hop", "", false); err != nil {
		t.Fatal(err)
	}
	if err := writeHost(r, "", h, "target", "", false); err != nil {
		t.Fatal(err)
	}
	if dropHost(r, hop.Name) == nil {
		t.Fatal("removed an active jump host")
	}
	hop.Name = "Renamed"
	if err := writeHost(r, "Gateway", hop, "", "", true); err != nil {
		t.Fatal(err)
	}
	h = get[host](r, "host/"+h.Name)
	check := func() {
		t.Helper()
		cfg, set, e := connectionConfig(h, r, "", "", nil)
		if e != nil {
			t.Fatal(e)
		}
		if !slices.Equal(cfg.ProxyJumps, []sshconn.Endpoint{hop.endpoint()}) || set[h.endpoint()].pass != "target" || set[hop.endpoint()].pass != "hop" {
			t.Fatal("incorrect hop or login")
		}
	}
	check()
	hop.JumpHost = h.Name
	put(r, "host/"+hop.Name, hop)
	if _, _, e := connectionConfig(h, r, "", "", nil); e == nil {
		t.Fatal("cyclic route accepted")
	}
	h.JumpHost = ""
	h.Tunnel = tunnel{Address: hop.Address, User: hop.User, Port: hop.Port, Auth: "password"}
	put(r, "tunnel-login/"+h.Name, backup.Login{Account: hop.Account, Password: "hop"})
	check()
}

func TestPhonePaletteFirstSync(t *testing.T) {
	remote := backup.Records{}
	setPalette(remote, "Blue")
	local := backup.Records{}
	put(local, "device/preferences", map[string]any{"Theme": "dark", "Terminal": map[string]any{"Family": "Mono"}})
	result, e := app.MergeRecords(nil, local, remote)
	if e != nil || (state{Items: result}).paletteName() != "Blue" {
		t.Fatal("phone palette conflict", e)
	}
	setPalette(local, "Local")
	if _, err := app.MergeRecords(nil, local, remote); err == nil {
		t.Fatal("different palettes silently overwritten")
	}
}

func TestPhoneAgentEditsKeepOtherData(t *testing.T) {
	v, s, err := openVault(t.TempDir(), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	a := &phone{store: v, state: s}
	job := aiTask{a: a}
	h := sampleHost()
	if err = writeHost(a.Items, "", h, "private", "", false); err != nil {
		t.Fatal(err)
	}
	put(a.Items, "command/List", map[string]string{"Name": "List", "Command": "ls", "Group": "Tools"})
	for _, action := range []app.AIAction{
		{Name: "relocate_host_folder", Folder: "Lab", Destination: "Ops"},
		{Name: "rename_host", Host: h.Name, Destination: "New"},
		{Name: "rename_snippet", Snippet: "List", Destination: "Show"},
		{Name: "create_note", Title: "Before", Content: "text"},
		{Name: "rename_note", Title: "Before", Destination: "After"},
	} {
		if _, err := job.apply(action); err != nil {
			t.Fatal(action.Name, err)
		}
	}
	_, s, err = openVault(v.dir, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	got := get[host](s.Items, "host/New")
	if got.Group != "Ops" || got.login(s.Items).Password != "private" || s.Items["login/Demo"] != nil {
		t.Fatal("lost login or host folder")
	}
	if c := get[command](s.Items, "command/Show"); c.Group != "Tools" || c.Command != "ls" {
		t.Fatal("command lost metadata")
	}
	if body, e := job.apply(app.AIAction{Name: "read_note", Title: "After"}); e != nil || body != "text" {
		t.Fatal("note text lost", e)
	}
	if _, e := job.apply(app.AIAction{Name: "delete_snippet", Snippet: "Show", Folder: "Wrong"}); e == nil || a.Items["command/Show"] == nil {
		t.Fatal("ignored folder")
	}
}
