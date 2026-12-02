package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/sshsail/internal/keyidentity"
)

func TestLocalTerminalSharedNoteAcrossWriters(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "notes.json")
	source := filepath.Join(dir, "Local.md")
	if err := os.WriteFile(source, []byte("shared"), 0600); err != nil {
		t.Fatal(err)
	}
	ids := make(chan string, 4)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			_, e := changeNotes(file, func(l *noteLibrary) error {
				id, err := l.importNote(source, "", true)
				if err == nil {
					l.Notes[l.index(id)].LocalTerminal = true
					ids <- id
				}
				return err
			})
			if e != nil {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	close(ids)
	l, e := readNoteLibrary(file)
	if e != nil || len(l.Notes) != 1 {
		t.Fatal(e, len(l.Notes))
	}
	local := l.Notes[0]
	for id := range ids {
		if id != local.ID {
			t.Fatal("multiple local note IDs")
		}
	}
	other := libraryNote{ID: "two", Title: "manual"}
	l.Notes = append(l.Notes, other)
	draft := other
	draft.LocalTerminal = true
	v, e := l.saveDraft(other, draft, "conflict")
	if e != nil || !v.forSession(&tab{}) || !l.Notes[0].LocalTerminal || v.forSession(&tab{profile: &Profile{Name: "Local"}}) {
		t.Fatal("linking a second local note changed another association", e)
	}
	conflict, e := l.saveDraft(other, v, "conflict")
	if e != nil || conflict.LocalTerminal {
		t.Fatal("conflict claimed a local session", e)
	}
}
func TestSelectedCloudBackupPreservesUnselectedCategories(t *testing.T) {
	var archive []byte
	puts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			if archive == nil {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("ETag", `"cloud"`)
			w.Write(archive)
			return
		}
		archive, _ = io.ReadAll(r.Body)
		puts++
	}))
	defer server.Close()
	p := syncPrefs{Kind: "WebDAV", URL: server.URL + "/test"}
	pass := "test archive password"
	dir := t.TempDir()
	remote := portableRecords{"host-group/remote": []byte(`"remote"`)}
	archive, _ = sealBackup(remote, pass)
	scope := backupScope{}
	for _, c := range backupSections {
		scope.set(c.id, c.id == "notes")
	}
	local := portableRecords{"host-group/local": []byte(`"local"`), "folder/n": []byte(`"n"`)}
	out, base, e := syncBackup(t.Context(), p, "", pass, dir, local, false, scope)
	if e != nil || !reflect.DeepEqual(out, local) {
		t.Fatal(e, out)
	}
	if e = os.WriteFile(syncBasePath(dir, p), base, 0600); e != nil {
		t.Fatal(e)
	}
	cloud, e := unsealBackup(archive, pass)
	if e != nil || cloud["host-group/local"] != nil || cloud["host-group/remote"] == nil {
		t.Fatal(e, cloud)
	}
	if _, _, e = syncBackup(t.Context(), p, "", pass, dir, local, false, scope); e != nil || puts != 1 {
		t.Fatal("unexpected cloud mutation", e, puts)
	}
	partial := scope.describe(scope.part(local, true))
	restored, _, _, e := restoreSelection(backupScope{}, partial, remote)
	if e != nil || restored["host-group/remote"] == nil || restored["folder/n"] == nil {
		t.Fatal("partial restore removed host", e, restored)
	}
}
func TestSelectedSecretBackupAcrossDevices(t *testing.T) {
	old := runningDataDir
	t.Cleanup(func() { runningDataDir = old })
	keyring.MockInit()
	runningDataDir = t.TempDir()
	src := runningDataDir
	generated, e := keyidentity.Generate("unit", nil)
	if e != nil {
		t.Fatal(e)
	}
	id, e := storeIdentity("sample", generated.Private, nil, "")
	if e != nil {
		t.Fatal(e)
	}
	passID := rand.Text()
	if e = keyring.Set(credentialsService, "password-"+passID, "fixture-password"); e != nil {
		t.Fatal(e)
	}
	host := Profile{Name: "lab", Protocol: "SSH", Address: "localhost", Port: 22, Identity: id.ID, Secret: passID}
	if e = saveSettings(Settings{Hosts: []Profile{host}}); e != nil {
		t.Fatal(e)
	}
	scope := backupScope{Credentials: true, PrivateKeys: true, Trust: true}
	archive, e := loadPortable(true, scope)
	if e != nil {
		t.Fatal(e)
	}
	val, _ := sealBackup(archive, "unit backup pass")
	if bytes.Contains(val, []byte("fixture-password")) {
		t.Fatal("unencrypted password")
	}
	runningDataDir = t.TempDir()
	keyring.MockInit()
	empty, e := loadPortable(true, scope)
	if e != nil {
		t.Fatal(e)
	}
	dst, e := applyPortable(archive, empty, true, scope)
	if e != nil {
		t.Fatal(e)
	}
	if len(dst.Hosts) != 1 || dst.Hosts[0].Secret == passID {
		t.Fatal("did not remap the credential")
	}
	restored, e := keyring.Get(credentialsService, "password-"+dst.Hosts[0].Secret)
	if e != nil || restored != "fixture-password" {
		t.Fatal("wrong restored secret", e)
	}
	_, material, e := identityMaterial(dst.Hosts[0].Identity)
	if e != nil || !bytes.Equal(material.Private, generated.Private) {
		t.Fatal("failed to restore identity", e)
	}
	if src == runningDataDir {
		t.Fatal("test directories must differ")
	}
	again, e := loadPortable(true, scope)
	if e != nil || !reflect.DeepEqual(archive, again) {
		t.Fatal("restoring changed portable records", e)
	}
	for _, name := range []string{"settings.json", filepath.Join("keys", id.ID+".json")} {
		b, e := os.ReadFile(filepath.Join(runningDataDir, name))
		if e != nil || bytes.Contains(b, []byte("fixture-password")) || bytes.Contains(b, generated.Private) {
			t.Fatal("plaintext in persisted state", name, e)
		}
	}
}
func TestAssistantModelListStreamingAndDocument(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("incorrect auth")
		}
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"m2"},{"id":"m1"},{"id":"m2"}]}`)
		case "/v1/responses":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req["input"] == nil || req["stream"] != true || req["messages"] != nil {
				t.Error("wrong format")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":6,\"output_tokens\":2}}}\n\n")
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	p := aiProvider{Kind: "OpenAI", Endpoint: srv.URL + "/v1", Format: "Responses", Models: []string{"m1", "m2"}, Model: "m2"}
	ids, e := fetchModelList(t.Context(), p, "fixture")
	if e != nil || !slices.Equal(ids, []string{"m1", "m2"}) || p.names()[0] != "m2" {
		t.Fatal(ids, e)
	}
	var usage tokenUsage
	text, e := answerProgress(t.Context(), p, "fixture", []chatTurn{{Role: "user", Content: "hi"}}, func(string) {}, &usage)
	if e != nil || text != "hello" || usage.Input != 6 || usage.Output != 2 {
		t.Fatal(text, e)
	}
	file := filepath.Join(t.TempDir(), "doc.docx")
	f, e := os.Create(file)
	if e != nil {
		t.Fatal(e)
	}
	w := zip.NewWriter(f)
	entry, _ := w.Create("word/document.xml")
	io.WriteString(entry, "<document><p><t>示例</t></p></document>")
	w.Close()
	f.Close()
	body, _, e := readAttachment(file, 100)
	if e != nil || strings.TrimSpace(body) != "示例" {
		t.Fatal(body, e)
	}
}
func TestMCPDirectoryLimitsAndClientConfig(t *testing.T) {
	dir := t.TempDir()
	old := runningDataDir
	runningDataDir = dir
	t.Cleanup(func() { runningDataDir = old })
	host := Profile{Name: "visible", Protocol: "SSH", Address: "localhost", Port: 22}
	cfg := Settings{Hosts: []Profile{host, {Name: "hidden", Protocol: "SSH", Address: "localhost", Port: 23}}, MCP: mcpPrefs{Standalone: true, Hosts: []string{mcpHostID(host)}}}
	if e := saveSettings(cfg); e != nil {
		t.Fatal(e)
	}
	token, e := mcpToken(dir, false)
	if e != nil {
		t.Fatal(e)
	}
	q := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_hosts"}}` + "\n"
	var out bytes.Buffer
	t.Setenv("SSHSAIL_MCP_TOKEN", "bad")
	if e = mcpDirectory(strings.NewReader(q), &out); e == nil {
		t.Fatal("bad token accepted")
	}
	t.Setenv("SSHSAIL_MCP_TOKEN", token)
	if e = mcpDirectory(strings.NewReader(q), &out); e != nil || !strings.Contains(out.String(), "visible") || strings.Contains(out.String(), "hidden") {
		t.Fatal(out.String(), e)
	}
	records, e := mcpLogLines(filepath.Join(dir, "mcp-activity.log"))
	if e != nil || len(records) != 1 || !strings.Contains(records[0], "stdio   list_hosts   0") || !strings.Contains(out.String(), mcpHostID(host)) {
		t.Fatal("directory audit or host identifier missing", e)
	}
	g, e := newGuard(dir)
	if e != nil {
		t.Fatal(e)
	}
	if e = g.change("", "master test", false); e != nil {
		t.Fatal(e)
	}
	if e = mcpDirectory(strings.NewReader(q), &out); e == nil {
		t.Fatal("master password bypass")
	}
	for _, client := range mcpClients {
		v := mcpClientConfig(client, "stdio", "/path with spaces/sshsail", "http://127.0.0.1:80/mcp", token)
		if !strings.Contains(v, "mcp-bridge") || !strings.Contains(v, token) {
			t.Error(client)
		}
	}
}
func TestImportedProvidersAndTransferRoot(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	os.Mkdir(root, 0700)
	f := filepath.Join(dir, "config.json")
	data := `{"apps":{"claude":{"providers":{"a":{"name":"lab","settingsConfig":{"env":{"ANTHROPIC_BASE_URL":"http://localhost:2345/v1","ANTHROPIC_AUTH_TOKEN":"fixture","ANTHROPIC_MODEL":"local-test"}}}}}}}`
	os.WriteFile(f, []byte(data), 0600)
	got, e := importCandidates(f)
	if e != nil || len(got) != 1 || got[0].p.AuthHeader != "Bearer" || got[0].key != "fixture" {
		t.Fatal(e, len(got))
	}
	if withinTransferRoot(f, []string{root}) || !withinTransferRoot(root, []string{root}) {
		t.Fatal("bad scope")
	}
	if e = os.Symlink(f, filepath.Join(root, "outside")); e == nil && withinTransferRoot(filepath.Join(root, "outside"), []string{root}) {
		t.Fatal("symlink escape")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = fetchModelList(ctx, aiProvider{Kind: "OpenAI", Endpoint: "http://127.0.0.1:1/v1"}, ""); e == nil {
		t.Fatal("request continued after cancel")
	}
}

func TestMergeTwoOfflineLocalNotesKeepsBothBodies(t *testing.T) {
	a := libraryNote{ID: "a", Body: "left", LocalTerminal: true}
	b := libraryNote{ID: "b", Body: "right", LocalTerminal: true}
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	merged, err := mergePortable(nil, portableRecords{"note/a": left}, portableRecords{"note/b": right})
	if err != nil {
		t.Fatal(err)
	}
	_, lib, err := restorePortable(merged, Settings{}, noteLibrary{})
	if err != nil || len(lib.Notes) != 2 {
		t.Fatal("restoring merged notes", err)
	}
	for _, want := range []libraryNote{a, b} {
		i := lib.index(want.ID)
		if i < 0 || !lib.Notes[i].forSession(&tab{}) || lib.Notes[i].Body != want.Body {
			t.Fatalf("lost local note or its association: %s", want.ID)
		}
	}
}

func TestDAVRedirectKeepsOriginVersionAndCredentials(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint(changed), func(t *testing.T) {
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" {
					t.Error("cross-origin credential leak")
				}
				w.Header().Set("ETag", `"download"`)
				io.WriteString(w, "fixture")
			}))
			defer target.Close()
			var probes atomic.Int32
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if u, p, ok := r.BasicAuth(); !ok || u != "demo" || p != "fixture" {
					w.WriteHeader(401)
					return
				}
				if r.Method == "PROPFIND" {
					version := "origin"
					if probes.Add(1) == 2 && changed {
						version = "changed"
					}
					w.WriteHeader(207)
					fmt.Fprintf(w, `<multistatus xmlns="DAV:"><response><href>/archive</href><propstat><prop><getetag>"%s"</getetag></prop><status>HTTP/1.1 200 OK</status></propstat></response></multistatus>`, version)
					return
				}
				http.Redirect(w, r, target.URL+"/file?signature=fixture", 302)
			}))
			defer origin.Close()
			p := syncPrefs{Kind: "WebDAV", URL: origin.URL + "/archive", User: "demo"}
			obj, err := remoteObject(t.Context(), p, "fixture", "GET", nil, "")
			if probes.Load() != 2 || changed != (err != nil) {
				t.Fatal("version verification", probes.Load(), err)
			}
			if !changed && (obj.version != `"origin"` || string(obj.data) != "fixture") {
				t.Fatal("wrong object", obj)
			}
			if _, err := remoteObject(t.Context(), p, "fixture", "probe", nil, ""); err == nil {
				t.Fatal("probe followed external redirect")
			}
		})
	}
	p := syncPrefs{Kind: "WebDAV", URL: "http://storage.example/archive"}
	if p.validate() == nil {
		t.Fatal("remote HTTP enabled by default")
	}
	p.AllowHTTP = true
	if err := p.validate(); err != nil {
		t.Fatal(err)
	}
}
