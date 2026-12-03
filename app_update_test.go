package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zatxm/fego/v26/ui"
)

func TestAppUpdateSelectsVerifiedInstaller(t *testing.T) {
	const latest = "26.1202.100005"
	const name = "SshSail-" + latest + "-macos-arm64.pkg"
	const size = 1000
	digest := strings.Repeat("a", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"tag_name":"v%s","assets":[
			{"name":"%s","state":"starter","size":%d,"digest":"sha256:%s"},
			{"name":"SshSail-%s-macos-amd64.pkg","state":"uploaded","size":%d,"digest":"sha256:%s"},
			{"name":"%s","state":"uploaded","size":%d,"digest":"sha256:invalid"},
			{"name":"%s","state":"uploaded","size":%d,"digest":"sha256:%s"}
		]}`, latest, name, size, digest, latest, size, digest, name, size, name, size, digest)
	}))
	defer server.Close()

	for _, tc := range []struct {
		current, system, arch, want string
		newer                       bool
	}{
		{"0.1.108", "darwin", "arm64", name, true},
		{"26.1202.090005", "darwin", "arm64", name, true},
		{latest, "darwin", "arm64", "", false},
		{"26.1202.110005", "darwin", "arm64", "", false},
		{"0.1.108", "windows", "arm64", "", true},
	} {
		update, err := fetchAppUpdate(t.Context(), server.Client(), server.URL, tc.current, tc.system, tc.arch, "")
		if err != nil || update.Version != latest || update.Newer != tc.newer || update.Asset.Name != tc.want {
			t.Fatalf("%+v returned %+v, %v", tc, update, err)
		}
		if tc.want != "" && (update.Asset.SHA256 != digest || update.Asset.Size != size ||
			update.Asset.URL != updateReleasesURL+"/download/v"+latest+"/"+name) {
			t.Fatalf("wrong asset %+v", update.Asset)
		}
	}
}

func TestAppUpdateLinuxPackageFollowsInstallation(t *testing.T) {
	const version = "26.1202.185339"
	for _, test := range []struct {
		executable, osRelease, arch, packageName string
	}{
		{"/usr/bin/sshsail", "ID=linuxmint\nID_LIKE=\"ubuntu debian\"", "amd64", "sshsail_" + version + "_amd64.deb"},
		{"/bin/sshsail", "ID=opensuse-tumbleweed\nID_LIKE=\"opensuse suse\"", "arm64", "sshsail-" + version + "-1.aarch64.rpm"},
		{"/usr/bin/sshsail", "ID=manjaro\nID_LIKE=arch", "amd64", "sshsail-" + version + "-1-x86_64.pkg.tar.zst"},
		{"/home/test/.local/bin/sshsail", "ID=ubuntu", "arm64", "sshsail-" + version + "-linux-arm64.tar.gz"},
	} {
		format := linuxUpdateFormat(test.executable, test.osRelease)
		if got := updatePackage(version, "linux", test.arch, format); got != test.packageName {
			t.Errorf("%+v produced %q", test, got)
		}
	}
}

func TestAppUpdateDownloadVerifiesBeforeReplacing(t *testing.T) {
	const payload = "verified installer contents"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, payload)
	}))
	defer server.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "installer.deb")
	if err := os.WriteFile(path, []byte("existing installer"), 0600); err != nil {
		t.Fatal(err)
	}
	asset := updateAsset{URL: server.URL, Size: int64(len(payload)), SHA256: strings.Repeat("0", 64)}
	var progress []int
	report := func(percent int) { progress = append(progress, percent) }
	if err := downloadAppUpdate(t.Context(), server.Client(), asset, path, report); err == nil {
		t.Fatal("checksum mismatch was accepted")
	}
	if len(progress) == 0 || progress[len(progress)-1] >= 100 {
		t.Fatalf("failed download reported invalid progress: %v", progress)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "existing installer" {
		t.Fatalf("download replaced the old file on failure: %q, %v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("download left temporary files: %v, %v", entries, err)
	}
	asset.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
	progress = nil
	if err := downloadAppUpdate(t.Context(), server.Client(), asset, path, report); err != nil {
		t.Fatal(err)
	}
	if len(progress) < 2 || progress[len(progress)-1] != 100 {
		t.Fatalf("verified download progress: %v", progress)
	}
	for i := 1; i < len(progress); i++ {
		if progress[i] <= progress[i-1] {
			t.Fatalf("download progress regressed: %v", progress)
		}
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != payload {
		t.Fatalf("verified download contents %q, %v", got, err)
	}
}

func TestAppUpdatePromptShowsAfterAnotherDialog(t *testing.T) {
	a := &workspace{}
	a.doc = ui.View(ui.Box())
	host := ui.NewDocumentTester(a.doc, 1060, 640)
	defer host.Close()

	current := ui.Dialog("Existing dialog", ui.Text("Keep this interaction"))
	a.showDialog(current, nil)
	a.update.release = appUpdate{
		Version: "26.1202.235959",
		Newer:   true,
		Asset:   updateAsset{Name: "sshsail.deb", Size: 1000},
	}
	a.update.prompt = true
	a.showPendingAppUpdate()
	if a.currentDialog() != current || !a.update.prompt {
		t.Fatal("the updater replaced the current dialog")
	}
	a.doc.CloseDialog()
	if a.currentDialog() == nil || a.currentDialog() == current || a.update.prompt {
		t.Fatal("the update confirmation did not open after dismissal")
	}
	a.doc.CloseDialog()
	if a.currentDialog() != nil || a.update.phase != updateIdle || a.update.release.Asset.Name == "" {
		t.Fatal("dismissing the update lost the offer or started installation")
	}
}

func TestAppUpdateProgressCanBeDismissedDuringDownload(t *testing.T) {
	a := &workspace{update: appUpdateState{phase: updateDownloading}}
	layer := a.buildAppUpdateProgress()
	host := ui.NewTester(ui.Stack(ui.Box().Fill(), layer).AlignItems(ui.End).Justify(ui.End).Fill(), 1120, 675)
	defer host.Close()

	progress := &a.update.progress
	progress.show("正在下载并校验安装包", "关闭")
	progress.set(62)
	host.Step()
	if progress.bar.Value() != .62 || progress.percent.Text() != "62%" {
		t.Fatal("progress bar and percentage do not reflect the download")
	}
	card := progress.card.Bounds()
	if card.W <= 0 || card.W >= 300 || card.X+card.W != 1120-14 || card.Y+card.H != 675-14 {
		t.Fatalf("download popup has unexpected bounds: %+v", card)
	}
	closeButton := progress.close.Bounds()
	host.Click(closeButton.X+closeButton.W/2, closeButton.Y+closeButton.H/2)
	progress.set(84)
	if progress.shown || a.update.phase != updateDownloading {
		t.Fatal("closing the progress popup altered the download")
	}
}
