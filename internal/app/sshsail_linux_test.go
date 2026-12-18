package app

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/zatxm/sshsail/internal/sftpclient"
)

func TestHostArgumentsAndPersistence(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := Profile{Name: "开发", Protocol: "SSH", Address: "::1", Port: 2203, User: "deploy", Key: "/tmp/key with spaces"}
	args, dir, err := ptyCommand(t.Context(), &p)
	if err != nil || dir != filepath.Join(os.Getenv("HOME"), ".sshsail", "ssh") ||
		!slices.Equal(args, []string{"ssh", "-F", "./client.conf", "-p", "2203", "-l", "deploy", "-i", p.Key, "-o", "IdentitiesOnly=yes", "-o", "PreferredAuthentications=publickey", "-a", "--", "::1"}) {
		t.Fatal(args, err)
	}
	if err = saveSettings(Settings{Hosts: []Profile{p}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadSettings()
	if err != nil || !slices.Equal(cfg.Hosts, []Profile{p}) {
		t.Fatal(cfg, err)
	}
	config, _ := settingsPath()
	st, err := os.Stat(config)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	for _, host := range []string{"-proxy", "foo bar", "a\nb", "user@host"} {
		p.Address = host
		if err = p.validate(); err == nil {
			t.Errorf("invalid host %q", host)
		}
	}
}

func TestRenameKeepsHostsAndServerPins(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	old := filepath.Join(root, "termsail")
	if err := os.MkdirAll(filepath.Join(old, "identities"), 0700); err != nil {
		t.Fatal(err)
	}
	host := []byte(`{"Hosts":[{"Name":"dev","Protocol":"SSH","Address":"localhost","Port":22}]}`)
	if err := os.WriteFile(filepath.Join(old, "settings.json"), host, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "identities", "rdp-pin"), []byte("trusted"), 0600); err != nil {
		t.Fatal(err)
	}
	lock, err := prepareStorage("")
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	settings, err := loadSettings()
	if err != nil || len(settings.Hosts) != 1 || settings.Hosts[0].Name != "dev" {
		t.Fatalf("migrated settings = %#v, err = %v", settings, err)
	}
	pin, err := os.ReadFile(filepath.Join(home, ".sshsail", "identities", "rdp-pin"))
	if err != nil || string(pin) != "trusted" {
		t.Fatalf("migrated pin = %q, err = %v", pin, err)
	}
	if err := os.WriteFile(filepath.Join(old, "settings.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	settings, err = loadSettings()
	if err != nil || len(settings.Hosts) != 1 || settings.Hosts[0].Name != "dev" {
		t.Fatalf("existing SshSail settings = %#v, err = %v", settings, err)
	}
}

func TestUnifiedDataDirectoryMigration(t *testing.T) {
	home, cfg, cache := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("XDG_CACHE_HOME", cache)
	dir := filepath.Join(home, ".sshsail")
	put := func(path, contents string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"known_hosts", "keys/key.json", "identities/pin"} {
		put(filepath.Join(cfg, "sshsail", name), name)
	}
	put(filepath.Join(cache, "sshsail", "sshsail.log"), "old log\n")
	put(filepath.Join(dir, "known_hosts"), "newer pins")
	live, err := prepareStorage("")
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	for name, want := range map[string]string{
		"known_hosts": "newer pins", "keys/key.json": "keys/key.json", "identities/pin": "identities/pin",
	} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
	if _, err := os.Stat(sshTrustPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("old trust was imported, stat: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sshsail.log")); !os.IsNotExist(err) {
		t.Fatal("legacy log imported", err)
	}
	name := time.Now().Format(logLayout)
	put(filepath.Join(dir, logsFolder, name), "daily log\n")
	other := filepath.Join(t.TempDir(), "数据", "custom")
	if lock, err := prepareStorage(other); err == nil {
		lock.Close()
		t.Fatal("changed storage while a session was running")
	}
	if err := os.Remove(filepath.Join(dir, "keys/key.json")); err != nil {
		t.Fatal(err)
	}
	if err := initializeDirectory(dir, dir); err != nil {
		t.Fatal(err)
	}
	if err := initializeDirectory(other, dir); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, other} {
		if _, err := os.Stat(filepath.Join(path, "keys/key.json")); !os.IsNotExist(err) {
			t.Fatalf("deleted key was re-imported in %s: %v", path, err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(other, logsFolder, name)); err != nil || string(data) != "daily log\n" {
		t.Fatal("previous log missing after relocation", err)
	}
}

func fileWorkerFixture(t *testing.T) (*sftpclient.Worker, string) {
	t.Helper()
	root := t.TempDir()
	c := newSFTPFixture(t, root)
	w := sftpclient.NewWorker(func() (sftpclient.Remote, error) { return c, nil }, nil)
	t.Cleanup(w.Close)
	return w, root
}

func newSFTPFixture(t *testing.T, root string) sftpclient.Remote {
	t.Helper()
	clientSide, serverSide := net.Pipe()
	server, err := sftp.NewServer(serverSide, sftp.WithServerWorkingDirectory(root))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(); _ = server.Close() }()
	c, err := sftp.NewClientPipe(clientSide, clientSide)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return sftpclient.FromClient(c)
}

func waitFileResult(t *testing.T, w *sftpclient.Worker) sftpclient.Result {
	t.Helper()
	select {
	case result := <-w.Results():
		return result
	case <-time.After(8 * time.Second):
		t.Fatal("timed out waiting for file operation")
		return sftpclient.Result{}
	}
}

func TestUploadDoesNotReplaceExistingFile(t *testing.T) {
	w, root := fileWorkerFixture(t)
	upload := func(local, dir string) error {
		if _, ok := w.QueueUpload(local, filepath.ToSlash(filepath.Join(dir, filepath.Base(local))), false, sftpclient.ExistingFail); !ok {
			t.Fatal("queue full")
		}
		return waitFileResult(t, w).Err
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "中文 file.txt")
	want := bytes.Repeat([]byte("SshSail"), 16384)
	if err := os.WriteFile(file, want, 0600); err != nil {
		t.Fatal(err)
	}
	if err := upload(file, root); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("second"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := upload(file, root); err == nil {
		t.Fatal("overwrote existing file")
	}
	got, err := os.ReadFile(filepath.Join(root, filepath.Base(file)))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("remote contents", err)
	}
}

func TestFilePanelFolderRoundTrip(t *testing.T) {
	w, root := fileWorkerFixture(t)
	check := func(queued bool) {
		t.Helper()
		if !queued {
			t.Fatal("operation was not queued")
		}
		if r := waitFileResult(t, w); r.Err != nil {
			t.Fatalf("operation %v: %v", r.Operation, r.Err)
		}
	}
	parent := filepath.Join(root, "files")
	check(w.CreateDirectory(parent))
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "中文.txt"), []byte("SshSail ✓"), 0600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(parent, "上传")
	_, ok := w.QueueUpload(source, folder, true, sftpclient.ExistingFail)
	check(ok)
	check(w.Rename(filepath.Join(folder, "中文.txt"), filepath.Join(folder, "renamed.txt")))
	if !w.ListWithID(folder, 73) {
		t.Fatal("list was not queued")
	}
	list := waitFileResult(t, w)
	if list.Err != nil || list.ListID != 73 || len(list.Entries) != 1 || list.Entries[0].Name != "renamed.txt" {
		t.Fatal(list)
	}
	dest := filepath.Join(t.TempDir(), "download")
	_, ok = w.QueueDownload(folder, dest, true, sftpclient.ExistingFail)
	check(ok)
	got, err := os.ReadFile(filepath.Join(dest, "renamed.txt"))
	if err != nil || string(got) != "SshSail ✓" {
		t.Fatal(string(got), err)
	}
}

func TestReviewedSFTPWriteAndAppendOnlyReport(t *testing.T) {
	worker, root := fileWorkerFixture(t)
	dest := filepath.Join(root, "draft.txt")
	write := func(body string, replace bool) error {
		t.Helper()
		if !worker.StoreReviewedText(dest, body, replace) {
			t.Fatal("queue full")
		}
		return waitFileResult(t, worker).Err
	}
	if err := write("v1", false); err != nil {
		t.Fatal(err)
	}
	if err := write("v2", false); err == nil {
		t.Fatal("implicit overwrite")
	}
	if err := write("v2", true); err != nil {
		t.Fatal(err)
	}
	b, e := os.ReadFile(dest)
	if e != nil || string(b) != "v2" {
		t.Fatal("bad replacement", e)
	}
	report := func() sftpclient.Result {
		t.Helper()
		if !worker.StoreReport("result") {
			t.Fatal("queue full")
		}
		return waitFileResult(t, worker)
	}
	a := report()
	again := report()
	if a.Err != nil || again.Err != nil || again.Path != a.Path || filepath.Dir(a.Path) != filepath.Join(root, ".sshsail-reports") {
		t.Fatal("report path or retry", a.Err, again.Err)
	}
	if e = os.Remove(a.Path); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(dest, a.Path); e != nil {
		t.Fatal(e)
	}
	if res := report(); res.Err == nil {
		t.Fatal("followed report symlink")
	}
	if data, e := os.ReadFile(dest); e != nil || string(data) != "v2" {
		t.Fatal("modified symlink target")
	}
}

func TestSFTPTreeOperationsKeepLinkTarget(t *testing.T) {
	w, root := fileWorkerFixture(t)
	tree := filepath.Join(root, "selected")
	sub := filepath.Join(tree, "nested")
	target := filepath.Join(root, "outside")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(sub, "link")); err != nil {
		t.Fatal(err)
	}
	if !w.ChmodSelection([]string{tree}, 0750, true) {
		t.Fatal("chmod queue refused")
	}
	if result := waitFileResult(t, w); result.Err != nil {
		t.Fatal(result.Err)
	}
	if info, err := os.Stat(sub); err != nil || info.Mode().Perm() != 0750 {
		t.Fatal("nested folder permissions", info, err)
	}
	if !w.RemoveDirectory(tree) {
		t.Fatal("remove queue refused")
	}
	if result := waitFileResult(t, w); result.Err != nil || result.Removed != 3 {
		t.Fatal(result.Removed, result.Err)
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("link target permissions", info, err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "untouched" {
		t.Fatal("link target", string(data), err)
	}
}

func TestDisplayBackendSelection(t *testing.T) {
	for _, tc := range []struct{ choice, session, display, explicit, want string }{
		{"", "wayland", "wayland-0", "", "wayland"},
		{"", "x11", "", "", ""},
		{"x11", "wayland", "wayland-0", "", "x11"},
		{"wayland", "x11", "", "", "wayland"},
		{"wayland", "wayland", "wayland-0", "x11", "x11"},
	} {
		t.Setenv("XDG_SESSION_TYPE", tc.session)
		t.Setenv("WAYLAND_DISPLAY", tc.display)
		t.Setenv("FEGO_BACKEND", tc.explicit)
		restore := selectDisplayBackend(tc.choice)
		if got := os.Getenv("FEGO_BACKEND"); got != tc.want {
			t.Errorf("%+v: FEGO_BACKEND %q, want %q", tc, got, tc.want)
		}
		restore()
		// Only the backend chosen here is removed, so shells and restarts reapply the setting.
		if got := os.Getenv("FEGO_BACKEND"); got != tc.explicit {
			t.Errorf("%+v: restore left %q, want %q", tc, got, tc.explicit)
		}
	}
}
