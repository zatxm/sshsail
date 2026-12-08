package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

func TestBaiduBrowserAuthorizationAndRefresh(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	p := syncPrefs{Kind: baiduDrive, User: "example-key", URL: "txmwp", File: defaultDriveFile}
	cfg := p.driveOAuth("example-secret")
	calls := 0
	client := &http.Client{Transport: driveTestTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var body map[string]string
		if r.URL.Host != "pan.baidu.com" || r.Method != "POST" || r.URL.RawQuery != "" ||
			r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&body) != nil ||
			body["client_id"] != "example-key" || body["client_secret"] != "example-secret" {
			t.Fatal("invalid Baidu OAuth request")
		}
		if calls == 1 {
			if r.URL.Path != "/xpan/oauth/code2token" || body["code"] != "example-code" || body["redirect_uri"] != baiduCallback || body["state"] == "" {
				t.Fatal("authorization code exchange")
			}
			return driveReply(r, 200, `{"errno":0,"access_token":"oauth-access","refresh_token":"oauth-refresh","expires_in":3600,"authorized_paths":["/apps/txmwp"]}`), nil
		}
		if r.URL.Path != "/xpan/oauth/refreshtoken" || body["refresh_token"] != "oauth-refresh" {
			t.Fatal("refresh exchange")
		}
		return driveReply(r, 200, `{"errno":0,"access_token":"new-access","refresh_token":"new-refresh","expires_in":3600,"authorized_paths":["/apps/txmwp"]}`), nil
	})}
	token, err := driveAuthorize(ctx, p.Kind, cfg, client, func(target string) error {
		u, err := url.Parse(target)
		if err != nil {
			return err
		}
		q := u.Query()
		if u.Host != "pan.baidu.com" || u.Path != "/union/oauth/authorize" || q.Get("show_dir") != "1" ||
			q.Get("redirect_uri") != baiduCallback || q.Get("state") == "" {
			t.Fatal("invalid browser authorization URL")
		}
		for _, wanted := range []struct {
			state string
			code  int
		}{{"wrong", http.StatusBadRequest}, {q.Get("state"), http.StatusOK}} {
			callback, _ := url.Parse(baiduCallback)
			callback.RawQuery = url.Values{"code": {"example-code"}, "state": {wanted.state}}.Encode()
			r, err := http.NewRequestWithContext(ctx, "GET", callback.String(), nil)
			if err != nil {
				return err
			}
			resp, err := http.DefaultClient.Do(r)
			if err != nil {
				return err
			}
			resp.Body.Close()
			if resp.StatusCode != wanted.code {
				t.Fatal("callback", resp.StatusCode, wanted.code)
			}
		}
		return nil
	})
	if err != nil || token.AccessToken != "oauth-access" {
		t.Fatalf("authorization failed: %v", err)
	}
	keyring.MockInit()
	p.KeyRef = "test-baidu-oauth"
	raw, _ := json.Marshal(driveLogin{Secret: "example-secret", Token: driveToken{RefreshToken: token.RefreshToken}})
	if err := keyring.Set(credentialsService, p.KeyRef, string(raw)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if access, err := driveAccess(ctx, p, "", client); err != nil || access != "new-access" {
			t.Fatalf("refresh failed: %v", err)
		}
	}
	stored, _ := keyring.Get(credentialsService, p.KeyRef)
	var auth driveLogin
	if err := json.Unmarshal([]byte(stored), &auth); err != nil || auth.Token.RefreshToken != "new-refresh" || calls != 2 {
		t.Fatal("rotated refresh token was not stored", err)
	}
}

func TestBaiduBackupLifecycle(t *testing.T) {
	ctx := context.Background()
	p := syncPrefs{Kind: baiduDrive, Account: "123", URL: "test-app", User: "test-key", File: "backups/backup.ssbak"}
	dir := "/apps/test-app/backups"
	hasDir := false
	files := map[string][]byte{}
	var planned string
	var parts [][]byte
	uploads := 0
	api := baiduAPI{token: "oauth-access", client: &http.Client{Transport: driveTestTransport(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.Header.Get("Cookie") != "" || q.Get("access_token") != "oauth-access" {
			t.Fatal("missing app token")
		}
		reply := func(v any) (*http.Response, error) {
			encoded, _ := json.Marshal(v)
			return driveReply(r, 200, string(encoded)), nil
		}
		switch {
		case q.Get("method") == "uinfo":
			return driveReply(r, 200, `{"uk":123}`), nil
		case q.Get("method") == "list":
			if q.Get("dir") != dir {
				t.Fatal("backup folder", q.Get("dir"))
			}
			if !hasDir {
				return driveReply(r, 200, `{"errno":-9}`), nil
			}
			list := []map[string]any{}
			for f := range files {
				list = append(list, map[string]any{"path": f, "fs_id": 10})
			}
			return reply(map[string]any{"list": list})
		case q.Get("method") == "create" && r.FormValue("isdir") == "1":
			got := r.FormValue("path")
			if got != dir {
				t.Fatal("mkdir path", got)
			}
			hasDir = true
			return driveReply(r, 200, "{}"), nil
		case q.Get("method") == "precreate":
			planned = r.FormValue("path")
			if path.Dir(planned) != dir || !hasDir {
				t.Fatal("precreate location")
			}
			var sums []string
			if err := json.Unmarshal([]byte(r.FormValue("block_list")), &sums); err != nil || len(sums) != 2 {
				t.Fatal("part hashes", err, sums)
			}
			parts = make([][]byte, len(sums))
			return driveReply(r, 200, `{"uploadid":"upload-id","block_list":[0,1]}`), nil
		case q.Get("method") == "locateupload":
			return driveReply(r, 200, `{"servers":[{"server":"https://c.pcs.baidu.com"}]}`), nil
		case q.Get("method") == "upload":
			f, _, err := r.FormFile("file")
			if err != nil || r.ContentLength <= 0 || r.GetBody == nil {
				t.Fatal("bad multipart upload", err)
			}
			data, err := io.ReadAll(f)
			f.Close()
			if err != nil {
				t.Fatal(err)
			}
			index, _ := strconv.Atoi(q.Get("partseq"))
			parts[index] = data
			return reply(map[string]any{"md5": fmt.Sprintf("%x", md5.Sum(data))})
		case q.Get("method") == "create":
			if r.FormValue("path") != planned || r.FormValue("rtype") != "0" {
				t.Fatal("revision creation")
			}
			files[planned] = bytes.Join(parts, nil)
			uploads++
			return reply(map[string]any{"path": planned})
		case q.Get("method") == "filemetas":
			return driveReply(r, 200, `{"list":[{"dlink":"https://c.pcs.baidu.com/blob"}]}`), nil
		case r.URL.Path == "/blob":
			return driveReply(r, 200, string(files[planned])), nil
		default:
			t.Fatal("unexpected Baidu request", r.URL.Path)
			return nil, nil
		}
	})}}
	if _, err := api.object(ctx, p, "probe", nil, ""); err != nil || hasDir {
		t.Fatalf("probe should be read-only: %v", err)
	}
	data := bytes.Repeat([]byte{'x'}, (4<<20)+1)
	for i, previous := 0, ""; i < 2; i++ {
		data[0] = byte(i)
		written, err := api.object(ctx, p, "PUT", data, previous)
		if err != nil || written.version == "" {
			t.Fatalf("backup: %v", err)
		}
		read, err := api.object(ctx, p, "GET", nil, "")
		if err != nil || read.version != written.version || !bytes.Equal(read.data, data) {
			t.Fatalf("restore: %v", err)
		}
		previous = read.version
	}
	if _, err := api.object(ctx, p, "PUT", data, "stale"); err == nil || uploads != 2 {
		t.Fatal("stale update was allowed")
	}
	for name := range files {
		parts := strings.Split(name, "-")
		if !strings.HasSuffix(parts[len(parts)-2], ".root") {
			files[strings.TrimSuffix(name, ".bak")+"1.bak"] = nil
			break
		}
	}
	if _, err := api.object(ctx, p, "GET", nil, ""); err == nil {
		t.Fatal("invalid remote revision ignored")
	}
}
