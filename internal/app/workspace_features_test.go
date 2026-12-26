package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/zatxm/sshsail/internal/backup"
)

func TestLocalFileReadLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample")
	if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	tooLarge := errors.New("too large")
	if data, err := readLocalFile(path, 4, tooLarge); err != nil || string(data) != "data" {
		t.Fatal(data, err)
	}
	if data, err := readLocalFile(path, 3, tooLarge); err != tooLarge || data != nil {
		t.Fatal(data, err)
	}
	for _, hint := range []int64{0, 1, 4, 8} {
		data, err := readSized(strings.NewReader("abcdef"), hint, 4)
		if err != nil || string(data) != "abcde" {
			t.Fatalf("size hint %d lost overflow byte: %q, %v", hint, data, err)
		}
	}
	r := io.MultiReader(strings.NewReader("ab"), iotest.ErrReader(io.ErrUnexpectedEOF))
	if _, err := readSized(r, 4, 4); err != io.ErrUnexpectedEOF {
		t.Fatalf("lost read error: %v", err)
	}
}

func TestNotesConflictAndExport(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "notes.json")
	linked := filepath.Join(dir, "guide.md")
	if e := os.WriteFile(linked, []byte("first version"), 0600); e != nil {
		t.Fatal(e)
	}
	var id string
	l, e := changeNotes(file, func(l *noteLibrary) error {
		f, e := l.addFolder("", "work")
		if e != nil {
			return e
		}
		id, e = l.importNote(linked, f, true)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	original := l.Notes[l.index(id)]
	draft := original
	draft.Body = "local edit"
	if e = os.WriteFile(linked, []byte("external edit"), 0600); e != nil {
		t.Fatal(e)
	}
	l, e = changeNotes(file, func(l *noteLibrary) error { _, e := l.saveDraft(original, draft, "conflict"); return e })
	if e != nil || len(l.Notes) != 2 || l.Notes[0].Body != "external edit" || l.Notes[1].Body != "local edit" || l.Notes[1].Link != "" {
		t.Fatalf("conflict: %#v %v", l, e)
	}
	if e = l.moveFolder("work", "", false); e != nil {
		t.Fatal(e)
	}
	b, e := l.exportZIP()
	if e != nil {
		t.Fatal(e)
	}
	archive, e := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if e != nil || len(archive.File) != 2 {
		t.Fatalf("zip %v", e)
	}
	for _, f := range archive.File {
		if !filepath.IsLocal(f.Name) {
			t.Fatal(f.Name)
		}
	}
}
func TestPortableBackupRestoreAndStaleEdit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	old := runningDataDir
	runningDataDir = dir
	t.Cleanup(func() { runningDataDir = old })
	s := Settings{Hosts: []Profile{{Name: "demo", Protocol: "SSH", Address: "localhost", Port: 22, Key: "/private/id", Secret: "AAAAAAAAAAAAAAAAAAAAAAAAAA"}}}
	if e := saveSettings(s); e != nil {
		t.Fatal(e)
	}
	restored, e := loadPortable(true)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(restored)
	if bytes.Contains(raw, []byte("/private/id")) || bytes.Contains(raw, []byte("AAAAAAAAAAAAAAAAAAAAAAAAAA")) {
		t.Fatalf("secrets in backup %s", raw)
	}
	pass := "abcdefgh"
	sealed, e := backup.Seal(restored, pass)
	if e != nil {
		t.Fatal(e)
	}
	v, e := unsealBackup(sealed, pass)
	if e != nil || !reflect.DeepEqual(v, restored) {
		t.Fatalf("roundtrip %v", e)
	}
	if _, e = unsealBackup(sealed, "bad pass"); e == nil {
		t.Fatal("wrong pass accepted")
	}
	sealed[len(sealed)-1] ^= 1
	if _, e = unsealBackup(sealed, pass); e == nil {
		t.Fatal("tampered backup accepted")
	}
	dst, e := applyPortable(v, restored, true)
	if e != nil || dst.Hosts[0].Key != "/private/id" {
		t.Fatalf("credential not preserved %v", e)
	}
	v["host-group/New"] = json.RawMessage(`"New"`)
	if _, e = applyPortable(v, restored, true); e != nil {
		t.Fatal(e)
	}
	if _, e = applyPortable(restored, restored, true); e == nil {
		t.Fatal("concurrent edit overwritten")
	}
	j := restoreJournal{Settings: Settings{Theme: "dark"}, Notes: noteLibrary{Folders: []string{"ok"}}}
	b, _ := json.Marshal(j)
	if e = os.WriteFile(filepath.Join(dir, ".restore-pending"), b, 0600); e != nil {
		t.Fatal(e)
	}
	if e = recoverRestore(dir); e != nil {
		t.Fatal(e)
	}
	if got, _ := loadSettings(); got.Theme != "dark" {
		t.Fatal(got)
	}
	if l, _ := readNoteLibrary(filepath.Join(dir, notebookIndex)); len(l.Folders) != 1 {
		t.Fatal(l)
	}
}
func TestConditionalSyncAndRecordConflict(t *testing.T) {
	var store []byte
	etag := ""
	puts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			if etag == "" {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("ETag", etag)
			w.Write(store)
			return
		}
		if etag == "" && r.Header.Get("If-None-Match") != "*" || etag != "" && r.Header.Get("If-Match") != etag {
			w.WriteHeader(412)
			return
		}
		store, _ = io.ReadAll(r.Body)
		puts++
		etag = fmt.Sprintf("\"%d\"", puts)
	}))
	defer srv.Close()
	p := syncPrefs{Kind: "WebDAV", URL: srv.URL + "/backup"}
	da, db := t.TempDir(), t.TempDir()
	run := func(dir string, records portableRecords) portableRecords {
		t.Helper()
		got, b, e := syncBackup(t.Context(), p, "", "sync-test-password", dir, records, nil)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(syncBasePath(dir, p), b, 0600); e != nil {
			t.Fatal(e)
		}
		return got
	}
	a := portableRecords{"host-group/A": json.RawMessage(`"A"`)}
	b := portableRecords{"host-group/B": json.RawMessage(`"B"`)}
	run(da, a)
	both := run(db, b)
	if len(both) != 2 || len(run(da, a)) != 2 || puts != 2 {
		t.Fatalf("merge failed %v puts %d", both, puts)
	}
	if _, e := remoteObject(t.Context(), p, "", "PUT", []byte("stale"), "\"old\""); e == nil {
		t.Fatal("stale write allowed")
	}
	if _, e := mergePortable(portableRecords{"n": []byte("1")}, portableRecords{"n": []byte("2")}, portableRecords{"n": []byte("3")}); e == nil {
		t.Fatal("conflict lost")
	}
	if _, e := mergePortable(portableRecords{"n": []byte("1")}, portableRecords{}, portableRecords{"n": []byte("2")}); e == nil {
		t.Fatal("delete won over edit")
	}
}
func TestSnippetRevisions(t *testing.T) {
	for _, kind := range []string{"GitHub Gist", "Gitee"} {
		t.Run(kind, func(t *testing.T) {
			files := map[string]snippetFile{}
			demo := "dummy-access-token"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if kind == "Gitee" && r.URL.Query().Get("access_token") != demo || kind != "Gitee" && r.Header.Get("Authorization") != "Bearer "+demo {
					w.WriteHeader(401)
					return
				}
				if r.Method == "PATCH" {
					var update remoteSnippet
					if e := json.NewDecoder(r.Body).Decode(&update); e != nil {
						t.Error(e)
					}
					for k, f := range update.Files {
						files[k] = f
					}
				}
				json.NewEncoder(w).Encode(remoteSnippet{Files: files})
			}))
			defer srv.Close()
			p := syncPrefs{Kind: kind}
			b := []byte("encrypted fixture")
			if _, e := snippetAPI(t.Context(), p, srv.URL, demo, "PUT", b, ""); e != nil {
				t.Fatal(e)
			}
			obj, e := snippetAPI(t.Context(), p, srv.URL, demo, "GET", nil, "")
			if e != nil || !bytes.Equal(b, obj.data) {
				t.Fatalf("%v %v", obj, e)
			}
			if _, e = snippetAPI(t.Context(), p, srv.URL, demo, "PUT", nil, "stale"); e == nil {
				t.Fatal("stale write")
			}
			files["sshsail-root-00000000000000000000000000000000.bak"] = snippetFile{Content: base64.StdEncoding.EncodeToString(b)}
			if _, _, e = snippetTip(files); e == nil {
				t.Fatal("fork lost")
			}
		})
	}
}
func TestApplicationLockAcrossInstances(t *testing.T) {
	dir := t.TempDir()
	g, e := newGuard(dir)
	if e != nil || g.locked {
		t.Fatal(g, e)
	}
	if e = g.change("", "mypassword", false); e != nil {
		t.Fatal(e)
	}
	other, e := newGuard(dir)
	if e != nil || !other.locked || !verifies(other.record, "mypassword") {
		t.Fatal(e)
	}
	if e = other.change("wrong pass", "", true); e == nil {
		t.Fatal("wrong password disabled lock")
	}
	other.switchLock(false)
	if e = g.lock(); e != nil {
		t.Fatal(e)
	}
	other.check()
	if !g.locked || !other.locked {
		t.Fatal("second process not locked")
	}
	if e = g.change("mypassword", "", true); e != nil {
		t.Fatal(e)
	}
	other.check()
	if other.locked {
		t.Fatal("disable was not applied")
	}
}
func TestAssistantProviderAndContext(t *testing.T) {
	for _, kind := range []string{"OpenAI", "Anthropic"} {
		t.Run(kind, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var args struct {
					Model    string
					Messages []chatTurn
				}
				json.NewDecoder(r.Body).Decode(&args)
				if args.Model != "unit-model" || len(args.Messages) != 1 {
					t.Error(args)
				}
				if kind == "Anthropic" {
					if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "test" {
						t.Error(r.URL.Path)
					}
					io.WriteString(w, `{"content":[{"type":"text","text":"reply"}]}`)
				} else {
					if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test" {
						t.Error(r.URL.Path)
					}
					io.WriteString(w, `{"choices":[{"message":{"content":"reply"}}]}`)
				}
			}))
			defer srv.Close()
			p := aiProvider{Kind: kind, Endpoint: srv.URL + "/v1", Model: "unit-model"}
			h := []chatTurn{{Role: "user", Content: "hello"}}
			if reply, e := requestAnswer(t.Context(), p, "test", h); e != nil || reply != "reply" {
				t.Fatal(reply, e)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, e := requestAnswer(ctx, p, "test", h); !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
		})
	}
	msg := terminalContext("API_KEY=fixture_key\nhttps://user:fixture_password@example.com/a\n-----BEGIN OPENSSH PRIVATE KEY-----\nfixture-pem\n")
	if strings.Contains(msg, "fixture") || !strings.Contains(msg, "example.com") {
		t.Fatal(msg)
	}
}
func TestMCPAuthorizationPreferencesAndTokenRotation(t *testing.T) {
	dir := t.TempDir()
	token, e := mcpToken(dir, false)
	if e != nil {
		t.Fatal(e)
	}
	if got, _ := mcpToken(dir, false); got != token {
		t.Fatal("unstable token")
	}

	a := workspace{}
	m, e := runMCP(0, dir, func(ctx context.Context, _ *mcpService, r rpcRequest) (any, int, string) { return a.callMCP(r) })
	if e != nil {
		t.Fatal(e)
	}
	defer m.server.Close()
	call := func(key, origin, method, params string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest("POST", m.address, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":`+params+`}`))
		req.Header.Set("Authorization", "Bearer "+key)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, _ := call("wrong", "", "tools/list", "{}"); code != 401 {
		t.Fatal(code)
	}
	if code, _ := call(token, "http://other.invalid", "tools/list", "{}"); code != 403 {
		t.Fatal(code)
	}
	if code, s := call(token, "", "initialize", `{"protocolVersion":"2025-06-18"}`); code != 200 || !strings.Contains(s, "2025-06-18") {
		t.Fatal(code, s)
	}
	if _, s := call(token, "", "tools/list", "{}"); !strings.Contains(s, "list_sessions") || strings.Contains(s, "terminal_read") {
		t.Fatal(s)
	}
	if _, s := call(token, "", "tools/call", `{"name":"terminal_read"}`); !strings.Contains(s, "Tool disabled") {
		t.Fatal(s)
	}
	newToken, err := mcpToken(dir, true)
	if err != nil || newToken == token {
		t.Fatal("token not rotated", err)
	}
	if code, _ := call(token, "", "ping", "{}"); code != 401 {
		t.Fatal("revoked token accepted", code)
	}
	if code, _ := call(newToken, "", "ping", "{}"); code != 200 {
		t.Fatal("rotated token rejected", code)
	}
	a.mcp = m
	a.stopMCP()
	client := http.Client{Timeout: time.Second}
	if res, e := client.Get(m.address); e == nil {
		res.Body.Close()
		t.Fatal("server not stopped")
	}
}
func TestSharedCredentialResolution(t *testing.T) {
	const ref = "BBBBBBBBBBBBBBBBBBBBBBBBBB"
	s := Settings{Credentials: []sharedCredential{{ID: "AAAAAAAAAAAAAAAAAAAAAAAAAA", Name: "shared", User: "demo", Secret: ref}}}
	p := Profile{Credential: s.Credentials[0].ID}
	r, e := s.credentialProfile(p)
	if e != nil || r.User != "demo" || r.Secret != ref || p.User != "" || p.Secret != "" {
		t.Fatal(r, e)
	}
	p.User = "legacy-override"
	r, e = s.credentialProfile(p)
	if e != nil || r.User != "demo" {
		t.Fatal(r, e)
	}
	p.Credential = "missing"
	if _, e = s.credentialProfile(p); e == nil {
		t.Fatal("unknown credential accepted")
	}
}
func TestJournalRetention(t *testing.T) {
	file := filepath.Join(t.TempDir(), "journal.json")
	e := editVisits(file, func(v []visit) []visit {
		for i := range 1002 {
			v = append(v, visit{ID: fmt.Sprint(i), Star: i == 0})
		}
		return v
	})
	if e != nil {
		t.Fatal(e)
	}
	v, e := readVisits(file)
	if e != nil || len(v) != 1000 || !v[0].Star || v[1].ID != "3" {
		t.Fatal(len(v), e)
	}
}
