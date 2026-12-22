package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
	"github.com/zatxm/sshsail/internal/backup"
)

type driveTestTransport func(*http.Request) (*http.Response, error)

func (f driveTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func driveReply(r *http.Request, code int, body string) *http.Response {
	return &http.Response{Request: r, StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestDriveBrowserAndTokenRefresh(t *testing.T) {
	for _, kind := range []string{googleDrive, oneDrive} {
		t.Run(kind, func(t *testing.T) {
			keyring.MockInit()
			p := syncPrefs{Kind: kind, User: "desktop", File: defaultDriveFile}
			cfg := p.driveOAuth("")
			if kind == googleDrive {
				cfg.ClientSecret = "client secret"
			}
			var challenge string
			client := &http.Client{Transport: driveTestTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != cfg.TokenURL || r.Method != "POST" {
					t.Fatalf("unexpected token endpoint %s", r.URL)
				}
				if e := r.ParseForm(); e != nil {
					t.Fatal(e)
				}
				if r.Form.Get("client_id") != p.User || r.Form.Get("client_secret") != cfg.ClientSecret {
					t.Fatal("client credentials")
				}
				if r.Form.Get("grant_type") == "authorization_code" {
					hash := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
					if base64.RawURLEncoding.EncodeToString(hash[:]) != challenge || r.Form.Get("code") != "test-code" {
						t.Fatal("invalid PKCE exchange")
					}
					return driveReply(r, 200, fmt.Sprintf(`{"access_token":"initial","refresh_token":"offline","token_type":"Bearer","expires_in":3600,"scope":%q}`, cfg.Scope)), nil
				}
				if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "offline" {
					t.Fatal("refresh grant")
				}
				return driveReply(r, 200, `{"access_token":"renewed","refresh_token":"rotated","token_type":"Bearer","expires_in":3600}`), nil
			})}
			open := func(target string) error {
				u, err := url.Parse(target)
				if err != nil {
					return err
				}
				q := u.Query()
				challenge = q.Get("code_challenge")
				if q.Get("code_challenge_method") != "S256" || q.Get("scope") != cfg.Scope || q.Get("state") == "" {
					return fmt.Errorf("invalid authorization URL")
				}
				if kind == googleDrive && (q.Get("access_type") != "offline" || q.Get("scope") != "https://www.googleapis.com/auth/drive.file") {
					return fmt.Errorf("offline access missing")
				}
				callback, _ := url.Parse(q.Get("redirect_uri"))
				c := http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: time.Second * 3}
				defer c.CloseIdleConnections()
				for _, state := range []string{"bad-state", q.Get("state")} {
					callback.RawQuery = url.Values{"code": {"test-code"}, "state": {state}}.Encode()
					r, e := c.Get(callback.String())
					if e != nil {
						return e
					}
					r.Body.Close()
					if (r.StatusCode == 200) != (state == q.Get("state")) {
						return fmt.Errorf("callback state check: %d", r.StatusCode)
					}
				}
				return nil
			}
			token, e := driveAuthorize(t.Context(), kind, cfg, client, open)
			if e != nil {
				t.Fatal(e)
			}
			token.Expiry = time.Now().Add(-time.Minute)
			p.KeyRef = "drive-test"
			raw, _ := json.Marshal(driveLogin{cfg.ClientSecret, token})
			keyring.Set(credentialsService, p.KeyRef, string(raw))
			for range 2 {
				access, e := driveAccess(t.Context(), p, "", client)
				if e != nil || access != "renewed" {
					t.Fatal(access, e)
				}
			}
			saved, e := keyring.Get(credentialsService, p.KeyRef)
			if e != nil || !strings.Contains(saved, "rotated") {
				t.Fatal("refresh credential was not saved")
			}
		})
	}
}

func TestCloudDriveBackupLifecycle(t *testing.T) {
	for _, tc := range []struct {
		label, kind, file string
		googleVisible     bool
	}{
		{"Google hidden", googleDrive, defaultDriveFile, false},
		{"Google folder", googleDrive, "aaa/团队/" + defaultDriveFile, true},
		{"OneDrive root", oneDrive, defaultDriveFile, false},
		{"OneDrive folder", oneDrive, "aaa/团队/" + defaultDriveFile, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			kind := tc.kind
			var stored []byte
			var rev int
			etag := func() string { return fmt.Sprintf("\"v%d\"", rev) }
			seenParent := false
			var incoming bytes.Buffer
			p := syncPrefs{Kind: kind, File: tc.file, GoogleVisible: tc.googleVisible}
			folders := map[string]string{}
			fixture := func(r *http.Request) (*http.Response, error) {
				path := r.URL.Path
				h := r.Header
				reply := func(code int, s string) (*http.Response, error) { return driveReply(r, code, s), nil }
				if r.URL.Host == "transfer.example" || r.URL.Host == "www.googleapis.com" && path == "/session" {
					if h.Get("Authorization") != "" {
						t.Fatal("bearer token forwarded to transfer URL")
					}
					if r.Method == "GET" {
						return reply(200, string(stored))
					}
					io.Copy(&incoming, r.Body)
					if kind == oneDrive && strings.HasPrefix(h.Get("Content-Range"), "bytes 0-10485759/") {
						return reply(202, "{}")
					}
					stored = bytes.Clone(incoming.Bytes())
					rev++
					return reply(200, "{}")
				}
				if h.Get("Authorization") != "Bearer token" {
					t.Fatal("missing Bearer header")
				}
				switch {
				case path == "/drive/v3/about":
					return reply(200, `{"user":{"permissionId":"account"}}`)
				case path == "/v1.0/me/drive/special/approot":
					return reply(200, `{"id":"root","parentReference":{"driveId":"id"}}`)
				case path == "/drive/v2/files":
					q := r.URL.Query().Get("q")
					space := "appDataFolder"
					if tc.googleVisible {
						space = "drive"
					}
					if r.URL.Query().Get("spaces") != space || !strings.Contains(q, "trashed = false") {
						t.Fatal("incorrect Google space")
					}
					if strings.Contains(q, googleFolderMIME) {
						name, parent := "aaa", "root"
						if strings.Contains(q, "'团队'") {
							name, parent = "团队", "dir-aaa"
						}
						if !strings.Contains(q, "'"+name+"'") || !strings.Contains(q, "'"+parent+"' in parents") {
							t.Fatal("incorrect Google parent", q)
						}
						if id := folders[name]; id != "" {
							return reply(200, fmt.Sprintf(`{"items":[{"id":%q}]}`, id))
						}
						return reply(200, `{"items":[]}`)
					}
					if tc.googleVisible && (!strings.Contains(q, "'dir-团队' in parents") || !strings.Contains(q, "sshsailSync")) {
						t.Fatal("incorrect Google backup query", q)
					}
					if rev == 0 {
						return reply(200, `{"items":[]}`)
					}
					return reply(200, fmt.Sprintf(`{"items":[{"id":"file","etag":%q}]}`, etag()))
				case r.Method == "POST" && path == "/drive/v3/files":
					var folder struct {
						Name, MimeType string
						Parents        []string
					}
					if err := json.NewDecoder(r.Body).Decode(&folder); err != nil || folder.MimeType != googleFolderMIME ||
						len(folder.Parents) != 1 || folder.Name == "aaa" && folder.Parents[0] != "root" ||
						folder.Name == "团队" && folder.Parents[0] != "dir-aaa" {
						t.Fatal("incorrect folder creation", folder, err)
					}
					folders[folder.Name] = "dir-" + folder.Name
					return reply(200, fmt.Sprintf(`{"id":%q}`, folders[folder.Name]))
				case kind == oneDrive && strings.HasSuffix(path, "/children"):
					var folder struct {
						Name     string
						Conflict string `json:"@microsoft.graph.conflictBehavior"`
					}
					if err := json.NewDecoder(r.Body).Decode(&folder); err != nil || folder.Conflict != "fail" ||
						folder.Name == "aaa" && path != "/v1.0/me/drive/items/root/children" ||
						folder.Name == "团队" && path != "/v1.0/me/drive/items/dir-aaa/children" {
						t.Fatal("incorrect OneDrive folder creation", folder, err)
					}
					folders[folder.Name] = "dir-" + folder.Name
					return reply(201, fmt.Sprintf(`{"id":%q,"folder":{}}`, folders[folder.Name]))
				case kind == oneDrive && r.Method == "GET" && r.URL.Query().Get("$select") == "id,folder":
					name := path[strings.LastIndexByte(path, '/')+1:]
					if id := folders[name]; id != "" {
						return reply(200, fmt.Sprintf(`{"id":%q,"folder":{}}`, id))
					}
					return reply(404, "")
				case r.Method == "GET" && strings.HasPrefix(path, "/v1.0/me/drive/special/approot:/"):
					if !strings.HasSuffix(path, "/"+p.File) {
						t.Fatal("incorrect OneDrive lookup path", path)
					}
					if rev == 0 {
						return reply(404, "")
					}
					return reply(200, fmt.Sprintf(`{"id":"file","eTag":%q}`, etag()))
				case r.Method == "GET" && (path == "/drive/v2/files/file" || path == "/v1.0/me/drive/items/file/content"):
					if h.Get("If-Match") != etag() {
						return reply(412, "")
					}
					if kind == oneDrive {
						res := driveReply(r, 302, "")
						res.Header.Set("Location", "https://transfer.example/download")
						return res, nil
					}
					return reply(200, string(stored))
				case strings.HasPrefix(path, "/upload/drive/") || strings.HasSuffix(path, "/createUploadSession"):
					if rev > 0 && h.Get("If-Match") != etag() {
						return reply(412, "")
					}
					body, _ := io.ReadAll(r.Body)
					incoming.Reset()
					if kind == googleDrive {
						if rev == 0 {
							if tc.googleVisible {
								seenParent = strings.Contains(string(body), `"parents":["dir-团队"]`) &&
									strings.Contains(string(body), `"appProperties":{"sshsailSync":"1"}`)
							} else {
								seenParent = strings.Contains(string(body), `"parents":["appDataFolder"]`)
							}
						}
						res := driveReply(r, 200, "")
						res.Header.Set("Location", "https://www.googleapis.com/session")
						return res, nil
					}
					if rev == 0 {
						seenParent = strings.HasSuffix(path, "special/approot:/"+p.File+":/createUploadSession") &&
							strings.Contains(string(body), `"fail"`) && strings.Contains(string(body), `"name":"`+defaultDriveFile+`"`)
						if strings.Contains(p.File, "/") && folders["团队"] == "" {
							t.Fatal("upload started before creating OneDrive folder")
						}
					}
					return reply(200, `{"uploadUrl":"https://transfer.example/upload"}`)
				default:
					t.Fatalf("unexpected Drive request %s %s", r.Method, r.URL)
					return nil, nil
				}
			}
			a := driveAPI{kind, "token", &http.Client{Transport: driveTestTransport(fixture), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
			call := func(method string, b []byte, prev string) (remoteBackup, error) {
				return a.object(t.Context(), p, method, b, prev)
			}
			if _, err := call("probe", nil, ""); err != nil || len(folders) != 0 {
				t.Fatal(err)
			}
			missing, err := call("GET", nil, "")
			if err != nil || missing.version != "" {
				t.Fatal(missing, err)
			}
			b, err := backup.Seal(portableRecords{}, "example-pass")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := call("PUT", b, ""); err != nil || !seenParent {
				t.Fatal("first upload", err)
			}
			first, err := call("GET", nil, "")
			if err != nil {
				t.Fatal(err)
			}
			tag, versionErr := call("version", nil, "")
			if versionErr != nil || tag.data != nil || tag.version == "" || tag.version != first.version {
				t.Fatal("cloud overwrite version", tag.version, versionErr)
			}
			if _, err := unsealBackup(first.data, "example-pass"); err != nil {
				t.Fatal(err)
			}
			large := bytes.Repeat([]byte("x"), (10<<20)+64)
			if _, err := call("PUT", large, first.version); err != nil || !bytes.Equal(stored, large) {
				t.Fatal("large update", err)
			}
			if _, err := call("PUT", b, first.version); err == nil {
				t.Fatal("stale write accepted")
			}
		})
	}
}

func TestCloudDriveProxyAndCancellation(t *testing.T) {
	for _, kind := range []string{googleDrive, oneDrive} {
		seen := make(chan string, 2)
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen <- r.Host; w.WriteHeader(502) }))
		p := syncPrefs{Kind: kind, User: "unit", File: defaultDriveFile, Connection: syncProxy, proxyURL: proxy.URL}
		cred, _ := json.Marshal(driveLogin{Token: driveToken{"test", "offline", time.Now().Add(time.Hour)}})
		if _, e := remoteObject(t.Context(), p, string(cred), "probe", nil, ""); e == nil {
			t.Fatal("proxy error ignored")
		}
		select {
		case <-seen:
		default:
			t.Fatal("explicit proxy bypassed")
		}
		proxy.Close()
		ctx, cancel := context.WithCancel(t.Context())
		_, e := driveAuthorize(ctx, kind, p.driveOAuth(""), http.DefaultClient, func(string) error { cancel(); return nil })
		if e != context.Canceled {
			t.Fatal(e)
		}
	}
}
