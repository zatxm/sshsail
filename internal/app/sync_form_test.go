package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestSyncServiceDialog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	keyring.MockInit()
	a := &workspace{w: &fego.Window{}, ctx: context.Background()}
	a.build()
	a.cfg.ProxyURL = "socks5://127.0.0.1:3066"
	a.backupPage()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: minWindowWidth, Height: minWindowHeight, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	action := func(label, action, value string) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 {
			t.Fatalf("missing %s", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: value})
		frame()
	}
	a.syncForm(a.cfg.activeSync())
	frame()
	action("保存", "press", "")
	if h.node("请输入有效的服务地址").ID == 0 {
		t.Fatal("missing validation error")
	}
	action("同步服务", "select", "1")
	if h.node("请输入有效的服务地址").ID != 0 || h.node("路径式寻址").ID == 0 {
		t.Fatal("provider change left stale UI")
	}
	action("端点", "setValue", "https://storage.example")
	action("存储桶", "setValue", "mybucket")
	for _, label := range []string{"端点", "对象键", "区域", "访问密钥ID", "访问密钥", "备份密码", "测试连接", "保存"} {
		if h.node(label).ID == 0 {
			t.Fatal(label)
		}
	}
	if h.node("上一步").ID != 0 || h.node("下一步").ID != 0 || h.node("保存").Bounds.Max.Y > h.Height {
		t.Fatal("S3 should be a single form with visible save action")
	}
	if h.node("代理地址（可选）").ID != 0 || h.node("连接方式").Value != "直连" {
		t.Fatal("unexpected connection settings")
	}
	action("连接方式", "select", "2")
	action("访问密钥ID", "setValue", "example-id")
	action("访问密钥", "setValue", "example-access-secret")
	action("备份密码", "setValue", "example-backup-password")
	action("保存", "press", "")
	if a.cfg.activeSync().Kind != "S3" || a.cfg.activeSync().Connection != syncDirectFirst || a.cfg.activeSync().proxyURL != "socks5://127.0.0.1:3066" || a.cfg.activeSync().URL != "https://storage.example/mybucket/sshsail/backup.ssbak" || a.cfg.activeSync().User != "example-id" || a.cfg.activeSync().PassRef == "" || a.cfg.activeSync().KeyRef == "" {
		t.Fatal("incomplete single-page S3 settings", a.cfg.activeSync())
	}
	a.syncForm(a.cfg.activeSync())
	frame()
	if h.node("连接方式").Value != "优化直连" {
		t.Fatal("editing sync service lost the saved connection mode")
	}
	action("同步服务", "select", "2")
	action("使用GitHub CLI登录", "press", "")
	action("同步服务", "select", "3")
	action("创建私密代码片段", "press", "")
	if h.node("请输入访问令牌").ID == 0 {
		t.Fatal("missing token error")
	}
	action("同步服务", "select", "2")
	if h.node("请输入访问令牌").ID != 0 {
		t.Fatal("stale creation error")
	}
	action("同步服务", "select", "3")
	id, button := h.node("代码片段ID（可选）").Bounds, h.node("创建私密代码片段").Bounds
	if id.Empty() || button.Empty() || button.Dx() != button.Dy() || button.Min.X < id.Max.X || button.Max.X > h.Width || id.Min.Y+id.Max.Y != button.Min.Y+button.Max.Y {
		t.Fatalf("snippet actions not aligned %v %v", id, button)
	}
	// InputGroup centers the actions against the editor inside the floating outline.
	for _, label := range []string{"访问令牌", "备份密码"} {
		field := h.node(label).Bounds
		found := false
		for _, node := range h.nodes {
			b := node.Bounds
			if (node.Label == "显示或隐藏密码" || node.Label == "显示密码") && b.Min.X >= field.Max.X && b.Min.Y+b.Max.Y == field.Min.Y+field.Max.Y && b.Min.X == button.Min.X {
				found = true
			}
		}
		if !found {
			t.Fatalf("visibility icon misaligned with %s: %v", label, field)
		}
	}
	action("访问令牌", "setValue", "test-token-example")
	action("备份密码", "setValue", "test-password-example")
	action("文件名", "setValue", "team.b64")
	action("API地址（可选）", "setValue", "https://api.example/v5")
	action("保存", "press", "")
	p, err := loadSettings()
	if err != nil || p.activeSync().URL != "" || p.activeSync().PassRef == "" || p.activeSync().KeyRef == "" || p.activeSync().File != "team.b64" || p.activeSync().API != "https://api.example/v5" || p.activeSync().AutoRef != "" {
		t.Fatal("sync configuration", p.activeSync(), err)
	}
	path, _ := settingsPath()
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "test-password-example") || strings.Contains(string(raw), "test-token-example") {
		t.Fatal("settings contain a secret", err)
	}
	a.enableAutoSync("")
	a.disableAutoSync()
	if pass, e := keyring.Get(credentialsService, a.cfg.activeSync().PassRef); e != nil || pass != "test-password-example" {
		t.Fatal("disabled auto-sync removed manual sync password", e)
	}
}

func TestSyncTargetAddressing(t *testing.T) {
	p := syncPrefs{Kind: "S3", Endpoint: "https://store.example:9000/path", File: "data/backup %25.ssbak", Bucket: "team"}
	for _, tt := range []struct {
		virtual bool
		url     string
	}{{false, "https://store.example:9000/path/team/data/backup%20%2525.ssbak"}, {true, "https://team.store.example:9000/path/data/backup%20%2525.ssbak"}} {
		p.VirtualHost = tt.virtual
		if err := p.buildObjectURL(); err != nil || p.URL != tt.url {
			t.Fatal(p.URL, err)
		}
	}
	for _, old := range []syncPrefs{{Kind: "WebDAV", URL: "https://dav.example/dav/team/one.ssbak"}, {Kind: "S3", URL: "https://s3.example/team/one.ssbak"}, {Kind: "S3", URL: "https://team.s3.amazonaws.com/dir/one.ssbak"}} {
		new := old.formTarget()
		if err := new.buildObjectURL(); err != nil || old.URL != new.URL {
			t.Fatal(old, new, err)
		}
	}
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path)
		if user, pw, ok := r.BasicAuth(); !ok || user != "user" || pw != "pass" {
			w.WriteHeader(401)
			return
		}
		if r.Method == "PROPFIND" && r.URL.Path == "/dav/team" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	p = syncPrefs{Kind: "WebDAV", Endpoint: srv.URL + "/dav", User: "user", File: "team/backup"}
	if err := p.buildObjectURL(); err != nil {
		t.Fatal(err)
	}
	if _, err := remoteObject(t.Context(), p, "pass", "probe", nil, ""); err != nil || !slices.Equal(seen, []string{"PROPFIND /dav", "PROPFIND /dav/team", "MKCOL /dav/team"}) {
		t.Fatal(seen, err)
	}
}

func TestStartupWindowChoices(t *testing.T) {
	dir := t.TempDir()
	s := Settings{}
	if !s.initialWindow(dir, false).Maximized {
		t.Fatal("fresh default must maximize")
	}
	state := windowState{Width: 1250, Height: 810, Maximized: true}
	data, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, "window.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	s.StartupWindow = "last"
	if got := s.initialWindow(dir, false); got != state {
		t.Fatal(got)
	}
	if got := s.initialWindow(dir, true); got.Maximized || got.Width != 1250 {
		t.Fatal(got)
	}
	s.StartupWindow = "default"
	if got := s.initialWindow(dir, false); got != (windowState{Width: 1120, Height: 720}) {
		t.Fatal(got)
	}
	legacy := false
	s = Settings{Maximized: &legacy}
	if s.initialWindow(dir, false).Maximized {
		t.Fatal("old preference lost")
	}
}

func TestSnippetFileNamesShareOnePrivateSnippet(t *testing.T) {
	files := map[string]snippetFile{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PATCH" {
			var patch remoteSnippet
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				t.Error(err)
			}
			for name, f := range patch.Files {
				files[name] = f
			}
		}
		json.NewEncoder(w).Encode(remoteSnippet{Files: files})
	}))
	defer srv.Close()
	for _, file := range []string{defaultSnippetFile, "team.b64"} {
		p := syncPrefs{Kind: "GitHub Gist", File: file}
		if _, err := snippetAPI(t.Context(), p, srv.URL, "test", "PUT", []byte(file), ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"team.b64", defaultSnippetFile} {
		p := syncPrefs{Kind: "GitHub Gist", File: file}
		remote, err := snippetAPI(t.Context(), p, srv.URL, "test", "GET", nil, "")
		tag, versionErr := snippetAPI(t.Context(), p, srv.URL, "test", "version", nil, "")
		if versionErr != nil || tag.data != nil || tag.version == "" || tag.version != remote.version {
			t.Fatal("snippet overwrite version", versionErr)
		}
		if err != nil || string(remote.data) != file || files[file].Content == "" {
			t.Fatal(file, remote, err)
		}
	}
}

func TestS3ConfiguredBucketAndObjectRequests(t *testing.T) {
	var uploaded []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=example/") || !strings.Contains(r.Header.Get("Authorization"), "/us-west-2/s3/aws4_request") {
			t.Error("missing S3 signature")
		}
		switch {
		case r.Method == "HEAD" && r.URL.Path == "/mybucket/":
			w.WriteHeader(http.StatusOK)
		case r.Method == "PUT" && r.URL.Path == "/mybucket/folder/back up" && r.Header.Get("If-None-Match") == "*":
			uploaded, _ = io.ReadAll(r.Body)
			if r.Header.Get("X-Amz-Content-Sha256") != shaText(uploaded) {
				t.Error("wrong payload digest")
			}
		case r.Method == "HEAD" && r.URL.Path == "/mybucket/folder/back up":
			w.Header().Set("ETag", `"v1"`)
		case r.Method == "GET" && r.URL.Path == "/mybucket/folder/back up":
			w.Header().Set("ETag", `"v1"`)
			w.Write(uploaded)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	p := syncPrefs{Kind: "S3", Endpoint: srv.URL, Region: "us-west-2", Bucket: "mybucket", File: "folder/back up", User: "example"}
	if err := p.buildObjectURL(); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"probe", "PUT", "GET"} {
		remote, err := remoteObject(t.Context(), p, "secret", method, []byte("archive"), "")
		if err != nil || method == "GET" && (remote.version != `"v1"` || string(remote.data) != "archive") {
			t.Fatal(method, remote, err)
		}
	}
	if tag, err := remoteObject(t.Context(), p, "secret", "version", nil, ""); err != nil || tag.version != `"v1"` || tag.data != nil {
		t.Fatal("S3 overwrite version", tag, err)
	}
	p.Bucket = "missing"
	if err := p.buildObjectURL(); err != nil {
		t.Fatal(err)
	}
	if _, err := remoteObject(t.Context(), p, "secret", "probe", nil, ""); err == nil {
		t.Fatal("missing bucket passed the connection test")
	}
}

func TestRepositoryAndCloudSyncForms(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	keyring.MockInit()
	a := &workspace{w: &fego.Window{}, ctx: context.Background()}
	a.build()
	a.cfg.ProxyURL = "socks5://127.0.0.1:3066"
	a.backupPage()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1050, Height: 900, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	paint := func() { v.Event(fego.Event{Kind: fego.Paint}) }
	act := func(label, action, value string) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 {
			t.Fatal("missing", label)
		}
		v.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: value})
		paint()
	}
	for _, kind := range []string{"Gitea", "GitLab", googleDrive, oneDrive, baiduDrive} {
		a.syncForm(a.cfg.activeSync())
		paint()
		act("同步服务", "select", fmt.Sprint(slices.Index(syncKinds, kind)))
		if h.node("连接方式").ID == 0 || h.node("备份密码").ID == 0 {
			t.Fatal("common fields", kind)
		}
		if kind == googleDrive || kind == oneDrive || kind == baiduDrive {
			dir, file := h.node("文件目录"), h.node("文件名")
			if dir.ID == 0 || file.ID == 0 || dir.Bounds.Min.Y != file.Bounds.Min.Y {
				t.Fatal("expected aligned folder and file name fields", kind, dir.Bounds, file.Bounds)
			}
			if kind != googleDrive && dir.Value != "SshSail" {
				t.Fatal("expected a prefilled SshSail folder", kind, dir.Value)
			}
		}
		if kind == baiduDrive {
			if h.node("AppKey").ID == 0 || h.node("应用名称").ID == 0 || h.node("浏览器授权").ID == 0 {
				t.Fatal("missing Baidu app authorization")
			}
			if h.node("登录方式").ID != 0 || h.node("网页登录Cookie").ID != 0 {
				t.Fatal("Baidu offers a removed sign-in method")
			}
			act("应用名称", "setValue", "example-app")
			act("AppKey", "setValue", "example-key")
			act("保存", "press", "")
			if h.node("请先授权云盘账号").ID == 0 {
				t.Fatal("saved unauthorized Baidu drive")
			}
			act("取消", "press", "")
			continue
		}
		if kind == googleDrive || kind == oneDrive {
			status, authorize := h.node("尚未授权").Bounds, h.node("浏览器授权").Bounds
			if status.Empty() || status.Dy() > authorize.Dy() || authorize.Empty() || authorize.Dx() != authorize.Dy() || authorize.Min.X-status.Max.X != 6 ||
				(status.Min.Y+status.Max.Y)/2 != (authorize.Min.Y+authorize.Max.Y)/2 || (h.node("OAuth客户端密钥").ID != 0) != (kind == googleDrive) {
				t.Fatal("OAuth authorization icon must sit next to its status", kind, status, authorize)
			}
			act("浏览器授权", "press", "")
			if h.node("请输入OAuth客户端ID").ID == 0 {
				t.Fatal("authorization action did not validate the client ID", kind)
			}
			act("OAuth客户端ID", "setValue", "registered")
			act("保存", "press", "")
			if h.node("请先授权云盘账号").ID == 0 {
				t.Fatal("saved unauthorized drive", kind)
			}
			act("取消", "press", "")
			continue
		}
		act("仓库", "setValue", "group/backup")
		act("访问令牌", "setValue", "token-example")
		act("备份密码", "setValue", "pass-example")
		act("连接方式", "select", "1")
		act("保存", "press", "")
		a.enableSyncService(a.cfg.SyncServices[len(a.cfg.SyncServices)-1])
		s, err := loadSettings()
		if err != nil || s.activeSync().Kind != kind || s.activeSync().URL != "group/backup" || s.activeSync().File != defaultRemoteFile || s.activeSync().KeyRef == "" || s.activeSync().PassRef == "" || s.activeSync().proxyURL != "socks5://127.0.0.1:3066" {
			t.Fatalf("repository config %s: %v", kind, err)
		}
		a.syncForm(a.cfg.activeSync())
		paint()
		act("仓库", "setValue", "")
		act("停止同步", "press", "")
		if a.cfg.activeSync().Kind != "" || a.cfg.syncService(s.ActiveSyncID).URL != "group/backup" {
			t.Fatal("stopping the active repository should retain its saved settings")
		}
	}
	for _, kind := range []string{oneDrive, baiduDrive} {
		a.syncForm(syncPrefs{ID: "stored", Kind: kind, File: defaultDriveFile})
		paint()
		if dir := h.node("文件目录").Value; dir != "/" {
			t.Fatal("editing an existing root should preserve its location", kind, dir)
		}
		act("取消", "press", "")
	}
}

func TestFileServerSyncForms(t *testing.T) {
	old := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = old })
	keyring.MockInit()
	a := &workspace{w: &fego.Window{}, ctx: context.Background()}
	a.cfg.Hosts = []Profile{
		{Name: "shell", Protocol: "SSH", Address: "shell.test", Port: 2200, User: "demo"},
		{Name: "files", Protocol: "SFTP", Address: "sftp.test", Port: 23, User: "demo"},
		{Name: "plain", Protocol: "FTP", Address: "ftp.test", Port: 21},
	}
	a.build()
	a.backupPage()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1050, Height: 900, Scale: 1}}
	view := a.doc.Mount(h)
	defer view.Close()
	paint := func() { view.Event(fego.Event{Kind: fego.Paint}) }
	act := func(label, action, value string) {
		t.Helper()
		n := h.node(label)
		if n.ID == 0 {
			t.Fatalf("missing field %s", label)
		}
		view.Event(fego.Event{Kind: fego.AccessAction, AccessID: n.ID, Action: action, Text: value})
		paint()
	}
	for _, tc := range []struct {
		kind, host, selection, port string
	}{
		{"SSH", "shell", "1", "22"},
		{"SFTP", "files", "2", "22"},
		{"FTP", "plain", "1", "21"},
	} {
		a.syncForm(syncPrefs{})
		paint()
		act("同步服务", "select", fmt.Sprint(slices.Index(syncKinds, tc.kind)))
		if h.node("文件目录").Value != defaultDriveDirectory || h.node("文件名").Value != defaultDriveFile ||
			h.node("端口").Value != tc.port || h.node("高级设置").ID != 0 || h.node("连接方式").Value != "直连" || h.node("代理地址（可选）").ID != 0 {
			t.Fatalf("unexpected defaults for %s", tc.kind)
		}
		act("选择主机", "select", tc.selection)
		if h.node("主机地址").ID != 0 {
			t.Fatalf("manual fields still displayed for %s", tc.kind)
		}
		act("备份密码", "setValue", "encryption-password")
		act("保存", "press", "")
		p := a.cfg.SyncServices[len(a.cfg.SyncServices)-1]
		if p.Kind != tc.kind || p.Server.Name != tc.host || p.File != defaultDriveDirectory+"/"+defaultDriveFile || p.PassRef == "" || p.KeyRef != "" {
			t.Fatalf("stored target: %+v", p)
		}
		a.syncForm(p)
		paint()
		if h.node("选择主机").Value != tc.host+" · "+tc.kind || h.node("主机地址").ID != 0 {
			t.Fatalf("editing lost the selected %s host", tc.kind)
		}
		act("取消", "press", "")
	}
	a.syncForm(syncPrefs{})
	paint()
	act("同步服务", "select", fmt.Sprint(slices.Index(syncKinds, "SFTP")))
	act("主机地址", "setValue", "manual.test")
	act("用户名", "setValue", "demo")
	act("密码", "setValue", "manual-login-password")
	act("文件目录", "setValue", "Test/backup")
	act("备份密码", "setValue", "encryption-password")
	act("保存", "press", "")
	p := a.cfg.SyncServices[len(a.cfg.SyncServices)-1]
	password, err := p.credential("")
	if p.Server.Address != "manual.test" || p.Server.Name != "" || p.File != "Test/backup/"+defaultDriveFile || err != nil || password != "manual-login-password" {
		t.Fatalf("manual SFTP service was not saved: %+v, %v", p, err)
	}
	file := filepath.Join(runningDataDir, "id_ed25519")
	a.syncForm(p)
	paint()
	act("认证方式", "select", "2")
	act("SSH私钥", "select", "1")
	checkKeyFileFields(t, h)
	act("私钥文件", "setValue", file)
	act("私钥口令", "setValue", " manual-key-pass ")
	act("保存", "press", "")
	saved := a.cfg.syncService(p.ID)
	phrase, err := saved.credential("")
	if err != nil || phrase != " manual-key-pass " || saved.Server.Key != file || saved.KeyRef == p.KeyRef || saved.PassRef != p.PassRef {
		t.Fatal("file passphrase mixed with login or backup password", err)
	}
	a.syncForm(saved)
	paint()
	act("保存", "press", "")
	if a.cfg.syncService(p.ID).KeyRef != saved.KeyRef {
		t.Fatal("unchanged file lost its saved passphrase")
	}
	a.syncForm(saved)
	paint()
	act("私钥文件", "setValue", file+".other")
	act("保存", "press", "")
	if a.cfg.syncService(p.ID).KeyRef != "" || saved.fileCredentialRef(p.Server) != "" {
		t.Fatal("file passphrase reused for another key or password login")
	}
}

func checkKeyFileFields(t *testing.T, h *historyTestHost) {
	t.Helper()
	file, browse := h.node("私钥文件").Bounds, h.node("浏览…").Bounds
	pass, eye := h.node("私钥口令").Bounds, h.node("显示私钥口令").Bounds
	if file.Empty() || pass.Empty() || browse.Empty() || eye.Empty() || file.Max.Y > pass.Min.Y ||
		file.Min.X != pass.Min.X || file.Max.X != pass.Max.X || browse.Min.X != eye.Min.X || browse.Max.X != eye.Max.X {
		t.Fatalf("misaligned key file controls: %v %v %v %v", file, browse, pass, eye)
	}
}
