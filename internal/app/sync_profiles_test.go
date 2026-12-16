package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/sshsail/internal/backup"
)

func TestSyncProfileMigrationAndSelection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	keyring.MockInit()
	legacy := syncPrefs{Kind: "WebDAV", URL: "https://example.invalid/archive", KeyRef: "old-login", AutoRef: "old-backup"}
	if err := keyring.Set(credentialsService, legacy.KeyRef, "first-login"); err != nil {
		t.Fatal(err)
	}
	if err := keyring.Set(credentialsService, legacy.AutoRef, "first-password"); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(map[string]any{"Sync": legacy, "Language": "en"})
	if err != nil {
		t.Fatal(err)
	}
	var a workspace
	if err = json.Unmarshal(b, &a.cfg); err != nil {
		t.Fatal(err)
	}
	first := a.cfg.activeSync()
	if a.cfg.Language != "en" || first.ID == "" || first.PassRef != legacy.AutoRef || first.KeyRef != legacy.KeyRef || syncBasePath("", first) != syncBasePath("", legacy) {
		t.Fatal("existing profile or merge baseline was lost")
	}
	if err = a.persistSync(syncPrefs{Kind: first.Kind, URL: first.URL}, "second-login", "second-password", false); err != nil {
		t.Fatal(err)
	}
	second := a.cfg.SyncServices[1]
	if first == second || a.cfg.activeSync() != first || syncBasePath("", first) == syncBasePath("", second) {
		t.Fatal("adding a second profile changed the active profile or shared its baseline")
	}
	if err = a.persistSync(second, "replacement-login", "", false); err != nil {
		t.Fatal(err)
	}
	updated := a.cfg.syncService(second.ID)
	if p, err := first.credential(""); err != nil || p != "first-login" {
		t.Fatal("editing one profile affected another's login")
	}
	if _, err := second.credential(""); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("old credential survived replacement")
	}
	if p, err := keyring.Get(credentialsService, updated.PassRef); err != nil || p != "second-password" {
		t.Fatal("backup password lost during edit")
	}
	if !a.backupTargetValid("upload", updated) || a.backupTargetValid("auto", updated) || a.backupTargetValid("remote", updated) || a.backupTargetValid("sync", updated) {
		t.Fatal("inactive service accepted an active-only operation")
	}
	a.enableSyncService(updated)
	saved, err := loadSettings()
	if err != nil || saved.activeSync() != updated || saved.syncService(first.ID) != first || saved.activeSync().AutoRef != "" {
		t.Fatal("selection and per-profile auto-sync did not survive reload", err)
	}
	if err = a.deleteSyncService(updated); err != nil {
		t.Fatal(err)
	}
	saved, err = loadSettings()
	if err != nil || saved.activeSync().Kind != "" || len(saved.SyncServices) != 1 || saved.SyncServices[0] != first {
		t.Fatal("deleting the active profile implicitly activated another service", err)
	}
	if a.backupTargetValid("upload", updated) || a.backupTargetValid("auto", first) {
		t.Fatal("deleted or inactive target accepted")
	}
	for _, ref := range []string{updated.KeyRef, updated.PassRef} {
		if _, err := keyring.Get(credentialsService, ref); !errors.Is(err, keyring.ErrNotFound) {
			t.Fatal("deleted profile's credential still present")
		}
	}
	a.enableSyncService(first)
	if a.cfg.activeSync().AutoRef != first.PassRef {
		t.Fatal("lost auto-sync preference on reactivation")
	}
}

func TestBackupToInactiveService(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	keyring.MockInit()
	const password = "second-backup-password"
	remote := portableRecords{"folder/remote": []byte(`"remote"`), "host-group/keep": []byte(`"keep"`)}
	archive, err := backup.Seal(remote, password)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		user, secret, ok := r.BasicAuth()
		if r.URL.Path != "/second" || !ok || user != "second" || secret != "second-login" {
			w.WriteHeader(401)
			return
		}
		switch r.Method {
		case "GET":
			w.Header().Set("ETag", `"v1"`)
			w.Write(archive)
		case "PUT":
			if r.Header.Get("If-Match") != `"v1"` {
				w.WriteHeader(412)
				return
			}
			archive, err = io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
		default:
			w.WriteHeader(405)
		}
	}))
	defer server.Close()
	var a workspace
	for _, name := range []string{"first", "second"} {
		p := syncPrefs{Kind: "WebDAV", URL: server.URL + "/" + name, User: name}
		if err := a.persistSync(p, name+"-login", name+"-backup-password", false); err != nil {
			t.Fatal(err)
		}
	}
	target := a.cfg.SyncServices[1]
	if !a.backupTargetValid("upload", target) || a.cfg.activeSync().ID == target.ID {
		t.Fatal("wrong target for upload")
	}
	if err := testSyncTarget(t.Context(), target, ""); err != nil {
		t.Fatal(err)
	}
	login, err := target.credential("")
	if err != nil {
		t.Fatal(err)
	}
	pass, err := keyring.Get(credentialsService, target.PassRef)
	if err != nil {
		t.Fatal(err)
	}
	scope := backupScope{}
	for _, c := range backupSections {
		scope.set(c.id, c.id == "notes")
	}
	local := portableRecords{"folder/local": []byte(`"local"`)}
	for _, unapproved := range []string{"", `"stale"`} {
		if _, _, err := syncBackup(t.Context(), target, login, pass, t.TempDir(), local, &unapproved, scope); err == nil {
			t.Fatal("overwrote an unapproved cloud version")
		}
	}
	confirmed := `"v1"`
	result, baseline, err := syncBackup(t.Context(), target, login, pass, t.TempDir(), local, &confirmed, scope)
	if err != nil || !reflect.DeepEqual(local, result) {
		t.Fatal("backup imported remote changes", err)
	}
	cloud, err := unsealBackup(archive, password)
	if err != nil || cloud["folder/remote"] != nil || !bytes.Equal(cloud["folder/local"], local["folder/local"]) || !bytes.Equal(cloud["host-group/keep"], remote["host-group/keep"]) {
		t.Fatal("wrong scoped backup", err)
	}
	base, err := unsealBackup(baseline, password)
	if err != nil || base["folder/local"] == nil || base["host-group/keep"] != nil {
		t.Fatal("incorrect sync baseline", err)
	}
	if got := strings.Join(paths, ","); got != "GET /second,GET /second,GET /second,GET /second,PUT /second" {
		t.Fatal(got)
	}
}
