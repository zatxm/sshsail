package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestAppUpdateProxyRoutesCheckAndDownload(t *testing.T) {
	const payload = "verified installer"
	const remote = "http://updates.invalid"
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "updates.invalid" {
			t.Errorf("unexpected update proxy target %q", r.URL.Host)
			http.Error(w, "unexpected target", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/latest":
			fmt.Fprint(w, `{"tag_name":"v26.1211.120000"}`)
		case "/installer":
			io.WriteString(w, payload)
		case "/redirect":
			http.Redirect(w, r, "https://example.invalid/installer", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer proxy.Close()
	client, release, err := appUpdateClient(true, proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	update, err := fetchAppUpdate(t.Context(), client, remote+"/latest", "26.1210.120000", "linux", "amd64", "deb")
	if err != nil || !update.Newer || update.Version != "26.1211.120000" {
		t.Fatal(update, err)
	}
	asset := updateAsset{URL: remote + "/installer", Size: int64(len(payload)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))}
	path := filepath.Join(t.TempDir(), "installer.deb")
	if err := downloadAppUpdate(t.Context(), client, asset, path, nil); err != nil {
		t.Fatal(err)
	}
	asset.URL = remote + "/redirect"
	if err := downloadAppUpdate(t.Context(), client, asset, path, nil); err == nil || !strings.Contains(err.Error(), "GitHub更新地址重定向无效") {
		t.Fatalf("the proxied client did not enforce release redirect rules: %v", err)
	}
}

func TestAppUpdateProxySwitchRequiresAddress(t *testing.T) {
	const address = "socks5://127.0.0.1:1081"
	oldDir := runningDataDir
	t.Cleanup(func() { runningDataDir = oldDir })
	runningDataDir = t.TempDir()
	a := &workspace{status: ui.Text("")}
	body, _ := a.appUpdateSection()
	a.doc = ui.View(ui.Column(a.generalProxyRow(), body))
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1036, Height: 640, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	paint := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	proxySwitch := func() fego.AccessNode {
		for _, node := range h.nodes {
			if node.Label == "代理" && node.Role == "switch" {
				return node
			}
		}
		return fego.AccessNode{}
	}
	action := func(label, act, value string) {
		t.Helper()
		node := h.node(label)
		if label == "代理地址" {
			for _, field := range h.nodes {
				if field.Label == label && field.Role != "text" {
					node = field
				}
			}
		}
		if label == "代理" {
			node = proxySwitch()
		}
		if node.ID == 0 || node.Disabled {
			t.Fatalf("missing action %q", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: node.ID, Action: act, Text: value})
		paint()
	}
	paint()
	if node := proxySwitch(); node.ID == 0 || node.Checked || h.node("设置更新代理").ID != 0 {
		t.Fatal("update proxy is not off by default")
	}
	action("代理", "press", "")
	if a.cfg.UseUpdateProxy || proxySwitch().Checked {
		t.Fatal("enabled without an address")
	}
	action("代理地址", "setValue", "127.0.0.1:1081")
	if !h.node("保存代理地址").Disabled || h.node("请输入有效的代理地址").ID == 0 {
		t.Fatalf("invalid address, save=%+v warning=%+v field=%+v", h.node("保存代理地址"), h.node("请输入有效的代理地址"), h.node("代理地址"))
	}
	action("代理地址", "setValue", " "+address+" ")
	action("保存代理地址", "press", "")
	action("代理", "press", "")
	if saved, err := loadSettings(); err != nil || saved.ProxyURL != address || !saved.UseUpdateProxy || !proxySwitch().Checked {
		t.Fatal("enable update proxy", err)
	}
	action("代理", "press", "")
	if saved, err := loadSettings(); err != nil || saved.ProxyURL != address || saved.UseUpdateProxy || proxySwitch().Checked {
		t.Fatal("disable update proxy", err)
	}
}

func TestAppUpdateSelectsVerifiedInstaller(t *testing.T) {
	const latest = "26.1202.100005"
	const name = "SshSail-" + latest + "-macos-arm64.pkg"
	const armAPK = "sshsail-" + latest + "-android-arm64.apk"
	const amdAPK = "sshsail-" + latest + "-android-amd64.apk"
	const size = 1000
	digest := strings.Repeat("a", 64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"tag_name":"v%s","assets":[
			{"name":"%s","state":"starter","size":%d,"digest":"sha256:%s"},
			{"name":"SshSail-%s-macos-amd64.pkg","state":"uploaded","size":%d,"digest":"sha256:%s"},
			{"name":"%s","state":"uploaded","size":%d,"digest":"sha256:invalid"},
			{"name":"%s","state":"uploaded","size":%d,"digest":"sha256:%s"},
			{"name":"%s","state":"uploaded","size":%d,"digest":"sha256:%s"},
			{"name":"%s","state":"uploaded","size":%d,"digest":"sha256:%s"}
		]}`, latest, name, size, digest, latest, size, digest, name, size, name, size, digest, armAPK, size, digest, amdAPK, size, digest)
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
		{"26.1201.100005", "android", "arm64", armAPK, true},
		{"26.1201.100005", "android", "amd64", amdAPK, true},
		{latest, "android", "arm64", "", false},
		{"26.1203.100005", "android", "arm64", "", false},
		{"26.1201.100005", "android", "arm", "", true},
	} {
		update, err := fetchAppUpdate(t.Context(), server.Client(), server.URL, tc.current, tc.system, tc.arch, "")
		if err != nil || update.Version != latest || update.Newer != tc.newer || update.Asset.Name != tc.want {
			t.Fatalf("%+v returned %+v, %v", tc, update, err)
		}
		if tc.want != "" && (update.Asset.SHA256 != digest || update.Asset.Size != size ||
			update.Asset.URL != updateReleasesURL+"/download/v"+latest+"/"+tc.want) {
			t.Fatalf("wrong asset %+v", update.Asset)
		}
	}
}

func TestAppUpdateCheckIconAndStatus(t *testing.T) {
	a := &workspace{}
	section, refresh := a.appUpdateSection()
	a.doc = ui.View(section)
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1036, Height: 640, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	render := func() {
		refresh()
		v.Event(fego.Event{Kind: fego.Paint})
	}
	render()
	if check := h.node("检查更新"); check.ID == 0 || check.Role == "text" || check.Bounds.Dx() != 34 {
		t.Fatalf("expected a compact check icon: %+v", check)
	}
	a.update.checking = true
	render()
	if !h.node("检查更新").Disabled {
		t.Fatal("the check action can be repeated while busy")
	}
	a.update.checking, a.update.checkErr = false, os.ErrPermission
	render()
	if h.node(a.trf("检查更新失败：%s", a.tr(os.ErrPermission.Error()))).ID == 0 || h.node("更新状态").ID != 0 {
		t.Fatal("check errors should appear inline without a status action")
	}
	a.update.checkErr, a.update.phase = nil, updateInstalled
	render()
	if h.node("检查更新").ID != 0 || h.node("重启").ID == 0 {
		t.Fatal("installation should offer the restart action")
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
	a.update.release = AppUpdate{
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

func TestAppStoreUpdateOnlyAcceptsSshSail(t *testing.T) {
	for _, tc := range []struct {
		records string
		want    bool
	}{
		{`{"bundleId":"io.github.zatxm.sshsail","version":"26.1224.113000","trackId":101}`, true},
		{`{"bundleId":"io.github.zatxm.other","version":"26.1224.113000","trackId":101}`, false},
		{`{"bundleId":"io.github.zatxm.sshsail","version":"26.1224.113000","trackId":0}`, false},
		{"", false},
	} {
		client := &http.Client{Transport: driveTestTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "itunes.apple.com" || r.URL.Query().Get("bundleId") != "io.github.zatxm.sshsail" {
				t.Fatal(r.URL)
			}
			return driveReply(r, 200, `{"results":[`+tc.records+`]}`), nil
		})}
		u, err := checkAppStore(t.Context(), client, "26.1224.100000")
		if tc.want != (err == nil) || tc.want && (!u.Newer || u.NotesURL != "https://apps.apple.com/app/id101" || u.Asset.Name != "") {
			t.Fatalf("got %+v, %v", u, err)
		}
	}
}

func TestAppUpdateCanceledDownload(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "start")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	dir := t.TempDir()
	u := AppUpdate{Asset: updateAsset{URL: server.URL, Size: 100}}
	err := u.Download(ctx, false, "", filepath.Join(dir, "update.apk"), func(int) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) > 0 {
		t.Fatal("partial APK left on disk", err)
	}
}
