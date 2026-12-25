package app

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"maps"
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
	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/keyidentity"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestFirstSSHTrustSyncMergesCompatibleHostKeys(t *testing.T) {
	newKey := func() ssh.PublicKey {
		t.Helper()
		pub, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		key, err := ssh.NewPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	key, different := newKey(), newKey()
	line := func(host string, key ssh.PublicKey) string { return knownhosts.Line([]string{host}, key) + "\n" }
	trust := func(text string) portableRecords {
		data, _ := json.Marshal(text)
		return portableRecords{sshTrustBackupKey: data}
	}
	shared := line("shared.example:22", key)
	localText := shared + line("local.example:22", key)
	local := trust(localText)
	local["identity/local-key"] = json.RawMessage(`"local only"`)
	for _, extra := range []string{"", line("remote.example:22", different)} {
		merged, err := mergePortable(nil, local, trust(shared+extra))
		if err != nil || !bytes.Equal(merged[sshTrustBackupKey], trust(localText + extra)[sshTrustBackupKey]) ||
			!bytes.Equal(merged["identity/local-key"], local["identity/local-key"]) {
			t.Fatalf("first sync did not retain both devices' records: %v", err)
		}
	}
	for _, conflicting := range []string{line("shared.example:22", different), line("*.example:22", different)} {
		if _, err := mergePortable(nil, local, trust(conflicting)); err == nil || err.Error() != "同步冲突 · "+sshTrustBackupKey {
			t.Fatalf("expected a conflict for incompatible trust records: %v", err)
		}
	}
	if _, err := mergePortable(trust(shared), local, trust(shared+line("remote.example:22", different))); err == nil {
		t.Fatal("previously synced hosts bypassed conflict detection")
	}
}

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
	archive, _ = backup.Seal(remote, pass)
	scope := backupScope{}
	for _, c := range backupSections {
		scope.set(c.id, c.id == "notes")
	}
	local := portableRecords{"host-group/local": []byte(`"local"`), "folder/n": []byte(`"n"`)}
	out, base, e := syncBackup(t.Context(), p, "", pass, dir, local, nil, scope)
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
	if _, _, e = syncBackup(t.Context(), p, "", pass, dir, local, nil, scope); e != nil || puts != 1 {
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
	tunnelPassID := rand.Text()
	if e = keyring.Set(credentialsService, "password-"+tunnelPassID, "tunnel-fixture-password"); e != nil {
		t.Fatal(e)
	}
	host := Profile{Name: "lab", Protocol: "SSH", Address: "localhost", Port: 22, Identity: id.ID, Secret: passID,
		Tunnel: sshTunnel{Address: "bastion.example", Port: 22, Auth: "auto", Identity: id.ID, Secret: tunnelPassID}}
	if e = saveSettings(Settings{Hosts: []Profile{host}}); e != nil {
		t.Fatal(e)
	}
	scope := backupScope{Credentials: true, PrivateKeys: true, Trust: true}
	archive, e := loadPortable(true, scope)
	if e != nil {
		t.Fatal(e)
	}
	if bytes.Contains(archive["host/lab"], []byte(tunnelPassID)) || bytes.Contains(archive["host/lab"], []byte(id.ID)) {
		t.Fatal("custom tunnel credentials leaked into the host-only record")
	}
	val, _ := backup.Seal(archive, "unit backup pass")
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
	tunnel := dst.Hosts[0].Tunnel
	restoredTunnel, e := keyring.Get(credentialsService, "password-"+tunnel.Secret)
	if e != nil || tunnel.Secret == tunnelPassID || restoredTunnel != "tunnel-fixture-password" || tunnel.Identity != id.ID {
		t.Fatal("custom tunnel authentication did not restore correctly", e)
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

func TestUnifiedBackupSectionsExportSyncAndRestore(t *testing.T) {
	old := runningDataDir
	t.Cleanup(func() { runningDataDir = old })
	keyring.MockInit()
	runningDataDir = t.TempDir()
	providerID, cliID := strings.Repeat("A", 26), strings.Repeat("B", 26)
	keyRef := "ai-" + rand.Text()
	settings := Settings{
		Language: "zh-TW", Theme: "dark", StartupWindow: "last", GPU: true, Display: "wayland", AutoCheckUpdates: true,
		ProxyURL: "socks5://localhost:1081", UseUpdateProxy: true,
		ZCode:     zCodePrefs{Enabled: true, AutoMerge: true, Directory: "/work/project", Parallel: new(0), Minutes: 33, Reports: 5, Sessions: 23, TokenLimit: 50000, Paths: map[string]string{"pi": "C:/Tools/pi.exe"}, Defaults: map[string]zCodeOptions{"codex": {Model: "some model", Effort: "high", WorkerModel: "lite", WorkerEffort: "low", Permission: zAuto, UseProxy: true}}},
		Terminal:  terminalDisplay{Palette: "sshsail", CursorShape: "bar", Completion: true, LineSpacing: 14},
		Shortcuts: map[string]shortcutKey{"new": {Key: "j", Control: true}},
		AI:        aiPrefs{DefaultProvider: providerID, ContextLines: 120, MaxSteps: new(15)},
		Providers: []aiProvider{
			{ID: providerID, Kind: "OpenAI", Name: "Demo", Endpoint: "https://example.invalid/v1", Model: "chat", Models: []string{"chat", "fast"}, KeyRef: keyRef, UseProxy: true},
			{ID: cliID, Kind: "Codex CLI", Name: "CLI", Model: "default", CLIPath: `C:\Tools\codex.exe`},
		},
		MCP: mcpPrefs{Enabled: true, Port: 21890, Client: "codex", Transport: "http", Access: "ask", Ask: true,
			Terminal: true, Notes: true, Standalone: true, RemoteJobs: true, Reports: true, Hosts: []string{"lab"}, Roots: []string{"/shared"}},
		Hosts:         []Profile{{Name: "lab", UseProxy: true, Protocol: "SSH", Auth: "auto", Address: "localhost", Port: 22, Group: "Lab"}},
		HostGroups:    []string{"Lab", "Empty"},
		Snippets:      []snippet{{Name: "Example", Command: "pwd", Group: "Examples"}},
		SnippetGroups: []string{"Examples"},
	}
	scripts := []snippet{
		{Name: "Example", Group: "Local", Command: "#!/bin/sh\nprintf 'local\\n'\n", ShellScript: true},
		{Name: "Example", Group: "Remote", Command: "#!/bin/sh\nprintf 'remote\\n'\n", ShellScript: true, SelectFolder: true, LocalFolder: filepath.Join(t.TempDir(), "only-on-another-device")},
	}
	settings.Snippets = append(settings.Snippets, scripts...)
	settings.SnippetGroups = append(settings.SnippetGroups, "Local", "Remote")
	if err := saveSettings(settings); err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	newTrust := knownhosts.Line([]string{"new.example:22"}, hostKey) + "\n"
	trustFile := sshTrustPath(runningDataDir)
	if err := os.MkdirAll(filepath.Dir(trustFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trustFile, []byte(newTrust), 0600); err != nil {
		t.Fatal(err)
	}
	if err := keyring.Set(credentialsService, keyRef, "fixture-api-key"); err != nil {
		t.Fatal(err)
	}
	sourceToken, err := mcpToken(runningDataDir, false)
	if err != nil {
		t.Fatal(err)
	}
	scope := backupScope{}
	scope.set("ai", true)
	scope.set("zcode", true)
	scope.set("mcp", true)
	scope.set("trust", true)
	local, err := loadPortable(true, scope)
	if err != nil {
		t.Fatal(err)
	}
	const password = "example archive password"
	exported := scope.describe(scope.part(local, true))
	sealed, err := backup.Seal(exported, password)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := unsealBackup(sealed, password)
	if err != nil || !reflect.DeepEqual(archive, exported) || bytes.Contains(sealed, []byte("fixture-api-key")) {
		t.Fatal("encrypted backup did not round trip", err)
	}
	localPrefs, _, err := restorePortable(scope.part(archive, true), Settings{}, noteLibrary{})
	if err != nil || localPrefs.Display != settings.Display || !localPrefs.GPU || !localPrefs.AutoCheckUpdates ||
		localPrefs.StartupWindow != settings.StartupWindow || localPrefs.ProxyURL != settings.ProxyURL {
		t.Fatal("local backup did not preserve device settings", err)
	}
	for _, k := range []string{"host/lab", "host-group/Empty", "command/Example", "command-group/Examples", "device/preferences", "ai/preferences", "provider/" + providerID, "api-key/" + providerID, "mcp/preferences", "zcode/preferences", sshTrustBackupKey} {
		if archive[k] == nil {
			t.Fatalf("missing backup record %s", k)
		}
	}
	scope.set("ai", false)
	scope.set("zcode", false)
	scope.set("mcp", false)
	scope.set("commands", false)
	scope.set("trust", false)
	skipped := scope.part(local, true)
	for _, k := range []string{"ai/preferences", "provider/" + providerID, "api-key/" + providerID, "mcp/preferences", "zcode/preferences", sshTrustBackupKey} {
		if skipped[k] != nil {
			t.Fatalf("disabled backup section included %s", k)
		}
	}
	for _, script := range scripts {
		key := "shell-script/" + scriptBackupID(script)
		var entry snippet
		if json.Unmarshal(archive[key], &entry) != nil || entry != script || skipped[key] != nil {
			t.Fatalf("script did not follow the command-set backup scope: %+v", entry)
		}
	}
	scope.set("ai", true)
	scope.set("zcode", true)
	scope.set("mcp", true)
	scope.set("commands", true)
	scope.set("trust", true)
	var uploaded []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		uploaded, _ = io.ReadAll(r.Body)
	}))
	defer server.Close()
	target := syncPrefs{Kind: "WebDAV", URL: server.URL + "/backup.ssbak"}
	if _, _, err := syncBackup(t.Context(), target, "", password, runningDataDir, local, nil, scope); err != nil {
		t.Fatal(err)
	}
	cloud, err := unsealBackup(uploaded, password)
	if err != nil || !bytes.Equal(cloud["api-key/"+providerID], archive["api-key/"+providerID]) || !bytes.Equal(cloud["mcp/preferences"], archive["mcp/preferences"]) || !bytes.Equal(cloud["zcode/preferences"], archive["zcode/preferences"]) || !bytes.Equal(cloud["proxy/preferences"], archive["proxy/preferences"]) {
		t.Fatal("cloud sync omitted AI, ZCode, proxy or MCP preferences", err)
	}
	legacy := maps.Clone(archive)
	legacy["trust/ssh"], _ = json.Marshal(knownhosts.Line([]string{"old.example:22"}, hostKey) + "\n")
	delete(legacy, sshTrustBackupKey)
	legacyData, err := backup.Seal(legacy, password)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err = unsealBackup(legacyData, password)
	if err != nil || legacy["trust/ssh"] != nil || legacy["host/lab"] == nil {
		t.Fatal("legacy backup did not discard only the legacy trust records", err)
	}
	runningDataDir = t.TempDir()
	receiverToken, err := mcpToken(runningDataDir, false)
	if err != nil {
		t.Fatal(err)
	}
	current, err := loadPortable(true, scope)
	if err != nil {
		t.Fatal(err)
	}
	selected, _, _, err := restoreSelection(scope, cloud, current)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := applyPortable(selected, current, true, scope)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(sshTrustPath(runningDataDir)); err != nil || string(data) != newTrust {
		t.Fatalf("restoration did not recreate the app's new trust file: %v, %q", err, data)
	}
	for _, script := range settings.Snippets {
		if !slices.Contains(restored.Snippets, script) {
			t.Fatalf("restore lost command-set entry %q in %q", script.Name, script.Group)
		}
	}
	for _, script := range scripts {
		data, err := os.ReadFile(filepath.Join(runningDataDir, scriptsDirectory, scriptFilename(script.Command)))
		if err != nil || string(data) != script.Command {
			t.Fatalf("restore did not recreate the script file for %q: %v", script.Group, err)
		}
	}
	secret, err := providerKey(restored.Providers[0])
	if err != nil || secret != "fixture-api-key" || restored.Providers[0].KeyRef == keyRef {
		t.Fatal("failed to restore the protected provider key", err)
	}
	if !reflect.DeepEqual(restored.ZCode, settings.ZCode) || !restored.UseUpdateProxy || len(restored.Hosts) == 0 || !restored.Hosts[0].UseProxy || restored.Providers[0].UseProxy != settings.Providers[0].UseProxy || restored.Providers[1].CLIPath != settings.Providers[1].CLIPath ||
		!reflect.DeepEqual(restored.AI, settings.AI) || !reflect.DeepEqual(restored.MCP, settings.MCP) {
		t.Fatal("AI, ZCode, proxy or MCP settings changed during restoration")
	}
	if restored.Terminal != settings.Terminal || !reflect.DeepEqual(restored.Shortcuts, settings.Shortcuts) ||
		restored.Theme != settings.Theme || restored.Display != "" || restored.GPU || restored.AutoCheckUpdates ||
		restored.StartupWindow != "" || restored.ProxyURL != settings.ProxyURL {
		t.Fatal("General, Terminal or Keybindings were not restored")
	}
	if !validMCPToken(runningDataDir, receiverToken) || validMCPToken(runningDataDir, sourceToken) {
		t.Fatal("restoring preferences changed the receiving device's MCP token")
	}
}

func TestCloudSyncKeepsDeviceSettings(t *testing.T) {
	const password = "example archive password"
	const proxy = "socks5://localhost:1081"
	scope := backupScope{ZCode: true}
	service := syncPrefs{Kind: "WebDAV", URL: "https://example.invalid/example", ID: "here"}
	receiver := Settings{SyncServices: []syncPrefs{service}}
	remoteService := service
	remoteService.ID, remoteService.Connection = "there", syncProxy
	cloudOnly := syncPrefs{Kind: "WebDAV", URL: "https://example.invalid/other", ID: "other", Connection: syncDirectFirst}
	base := portable(Settings{Theme: "light", StartupWindow: "last"}, noteLibrary{}, true)
	local := portable(Settings{Theme: "light", GPU: true, Display: "wayland", StartupWindow: "default", AutoCheckUpdates: true, SyncServices: receiver.SyncServices}, noteLibrary{}, true)
	remote := portable(Settings{Theme: "dark", Display: "x11", StartupWindow: "maximized", ProxyURL: proxy, SyncServices: []syncPrefs{remoteService, cloudOnly}, ZCode: zCodePrefs{Enabled: true, Reports: 7}}, noteLibrary{}, true)
	remote["host-group/remote"] = json.RawMessage(`"remote"`)
	archive, err := backup.Seal(remote, password)
	if err != nil {
		t.Fatal(err)
	}
	puts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("ETag", `"cloud"`)
			_, _ = w.Write(archive)
			return
		}
		archive, _ = io.ReadAll(r.Body)
		puts++
	}))
	defer server.Close()
	target := syncPrefs{Kind: "WebDAV", URL: server.URL + "/backup"}
	dir := t.TempDir()
	encoded, err := backup.Seal(base, password)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(syncBasePath(dir, target), encoded, 0600); err != nil {
		t.Fatal(err)
	}
	result, baseline, err := syncBackup(t.Context(), target, "", password, dir, local, nil, scope)
	if err != nil {
		t.Fatal(err)
	}
	prefs, _, err := restorePortable(result, receiver, noteLibrary{})
	if err != nil || prefs.Theme != "dark" || !prefs.GPU || prefs.Display != "wayland" || prefs.StartupWindow != "default" ||
		!prefs.AutoCheckUpdates || prefs.ProxyURL != proxy || !slices.Contains(prefs.HostGroups, "remote") {
		t.Fatalf("sync did not preserve local and merge shared settings: %+v (%v)", prefs, err)
	}
	if !prefs.ZCode.Enabled || prefs.ZCode.Reports != 7 || len(prefs.SyncServices) != 1 || prefs.syncService(service.ID).Connection != syncProxy || prefs.syncService(service.ID).proxyURL != proxy {
		t.Fatal("sync lost ZCode settings or the connection mode for the matching service")
	}
	cloud, err := unsealBackup(archive, password)
	if err != nil {
		t.Fatal(err)
	}
	if cloud["sync-route/"+cloudOnly.routeKey()] == nil {
		t.Fatal("sync erased the route of an unrelated service")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(cloud["device/preferences"], &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"GPU", "Display", "StartupWindow", "Maximized", "AutoCheckUpdates", "ProxyURL"} {
		if _, ok := fields[name]; ok {
			t.Fatalf("cloud backup included the local %s setting", name)
		}
	}
	if err := os.WriteFile(syncBasePath(dir, target), baseline, 0600); err != nil {
		t.Fatal(err)
	}
	_, _, err = syncBackup(t.Context(), target, "", password, dir, portable(prefs, noteLibrary{}, true), nil, scope)
	if err != nil || puts != 1 {
		t.Fatalf("unchanged shared settings were uploaded again: writes=%d, error=%v", puts, err)
	}
	if err := copyBackupDeviceSettings(remote, local); err != nil {
		t.Fatal(err)
	}
	selected, _, _, err := restoreSelection(scope, remote, local)
	if err != nil {
		t.Fatal(err)
	}
	restored, _, err := restorePortable(selected, receiver, noteLibrary{})
	if err != nil || !reflect.DeepEqual(restored, prefs) {
		t.Fatal("cloud restore did not honor the receiver's own device settings", err)
	}
}

func TestLegacyBackupSelectionPreservesLocalUnrecordedSettings(t *testing.T) {
	provider := aiProvider{ID: rand.Text(), Kind: "OpenAI", Name: "Demo", Endpoint: "https://example.invalid/v1", UseProxy: true, KeyRef: "ai-" + rand.Text()}
	apiKey := "api-key/" + provider.ID
	local := Settings{AutoCheckUpdates: true, MCP: mcpPrefs{Enabled: true, Port: 31980}, Providers: []aiProvider{provider}}
	records := portable(local, noteLibrary{}, true)
	records[apiKey] = json.RawMessage(`{"Endpoint":"https://example.invalid/v1","Kind":"OpenAI","Value":"fixture-key"}`)
	legacy := portableRecords{
		backupScopeRecord:    json.RawMessage(`["ai","preferences"]`),
		"device/preferences": json.RawMessage(`{"Theme":"dark"}`),
	}
	legacy["provider/"+provider.ID], _ = json.Marshal(portableProvider(provider))
	scope := backupScope{AI: true, MCP: true}
	chosen, effective, _, err := restoreSelection(scope, legacy, records)
	if err != nil || effective.enabled("api-keys") || effective.enabled("mcp") || !bytes.Equal(chosen[apiKey], records[apiKey]) {
		t.Fatal("legacy restore did not preserve categories absent from the archive", err)
	}
	got, _, err := restorePortable(chosen, local, noteLibrary{})
	if err != nil || len(got.Providers) != 1 || got.Providers[0].KeyRef != provider.KeyRef || got.Providers[0].UseProxy != provider.UseProxy ||
		!got.AutoCheckUpdates || got.Theme != "dark" || !reflect.DeepEqual(got.MCP, local.MCP) {
		t.Fatal("legacy restore overwrote settings missing from the archive", err)
	}
	var prior Settings
	if err = json.Unmarshal([]byte(`{"BackupScope":{"ProviderKeys":true,"Omit":["ai"]}}`), &prior); err != nil ||
		prior.BackupScope.enabled("ai") || prior.BackupScope.enabled("api-keys") {
		t.Fatal("an unchecked legacy AI category was enabled without consent", err)
	}
}

func TestCloudMergeIgnoresAddedDefaultFieldsInLegacyBackup(t *testing.T) {
	base := portableRecords{
		"device/preferences": json.RawMessage(`{"Theme":"light"}`),
		"provider/example":   json.RawMessage(`{"Model":"old"}`),
	}
	local := portableRecords{
		"device/preferences": json.RawMessage(`{"Theme":"light","AutoCheckUpdates":false}`),
		"provider/example":   json.RawMessage(`{"Model":"old","CLIPath":""}`),
	}
	remote := portableRecords{
		"device/preferences": json.RawMessage(`{"Theme":"dark"}`),
		"provider/example":   json.RawMessage(`{"Model":"new"}`),
	}
	got, err := mergePortable(base, local, remote)
	if err != nil || !reflect.DeepEqual(got, remote) {
		t.Fatal("legacy cloud edits conflicted with default settings", err)
	}
	local["device/preferences"] = json.RawMessage(`{"Theme":"light","AutoCheckUpdates":true}`)
	if _, err := mergePortable(base, local, remote); err == nil {
		t.Fatal("a real local settings edit was ignored")
	}
}
func TestAssistantModelListStreamingAndDocument(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("incorrect auth")
		}
		switch r.URL.Path {
		case "/v1/models":
			io.WriteString(w, `{"data":[{"id":"Apex Atlas"},{"id":"Apex  Atlas"},{"id":"Apex Atlas"},{"id":"bad\tid"},{"id":"   "}]}`)
		case "/v1/responses":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req["model"] != "Apex Atlas" || req["input"] == nil || req["stream"] != true || req["messages"] != nil {
				t.Error("wrong format")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":6,\"output_tokens\":2}}}\n\n")
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	p := aiProvider{ID: rand.Text(), Name: "Fixture", Kind: "OpenAI", Endpoint: srv.URL + "/v1", Format: "Responses", Models: []string{"Apex  Atlas", "Apex Atlas"}, Model: "Apex Atlas"}
	ids, e := fetchModelList(t.Context(), p, "fixture")
	if e != nil || !slices.Equal(ids, []string{"Apex  Atlas", "Apex Atlas"}) || p.names()[0] != "Apex Atlas" {
		t.Fatal(ids, e)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	p, err = restoreProvider(raw, p.ID, nil)
	if err != nil || !slices.Equal(p.Models, ids) {
		t.Fatal("restoring model IDs with spaces", err, p.Models)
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
	if _, _, err := readAttachment(file, 100); err == nil {
		t.Fatal("archive exceeded the attachment limit")
	}
	body, _, e := readAttachment(file, 1024)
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
