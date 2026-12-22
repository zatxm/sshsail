package app

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zatxm/sshsail/internal/backup"
)

func TestRepositorySyncThroughProxy(t *testing.T) {
	for _, kind := range []string{"Gitea", "GitLab"} {
		t.Run(kind, func(t *testing.T) {
			gitlab := kind == "GitLab"
			p := syncPrefs{Kind: kind, Endpoint: "http://localhost:1/forge", URL: "team/backup", File: "archives/私密 %.bak"}
			repo := "/forge/api/v1/repos/team/backup"
			file := repo + "/contents/archives/%E7%A7%81%E5%AF%86%20%25.bak"
			if gitlab {
				p.URL = "group/team/backup"
				repo = "/forge/api/v4/projects/group%2Fteam%2Fbackup"
				file = repo + "/repository/files/archives%2F%E7%A7%81%E5%AF%86%20%25.bak"
			}
			var content []byte
			var sha string
			public := false
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !r.URL.IsAbs() || r.Host != "localhost:1" {
					t.Errorf("request bypassed proxy: %s", r.URL)
					http.Error(w, "proxy required", 500)
					return
				}
				if gitlab && r.Header.Get("PRIVATE-TOKEN") != "unit" || !gitlab && r.Header.Get("Authorization") != "token unit" {
					t.Error("missing repository credential")
				}
				switch {
				case r.Method == "GET" && r.URL.EscapedPath() == repo:
					visibility := "private"
					if public {
						visibility = "public"
					}
					json.NewEncoder(w).Encode(map[string]any{"private": !public, "visibility": visibility, "default_branch": "work"})
				case r.URL.EscapedPath() != file:
					t.Errorf("unexpected API path %s", r.URL.EscapedPath())
					w.WriteHeader(404)
				case r.Method == "GET":
					if r.URL.Query().Get("ref") != "work" {
						t.Error("wrong branch")
					}
					if sha == "" {
						w.WriteHeader(404)
						return
					}
					json.NewEncoder(w).Encode(map[string]any{"type": "file", "size": len(content), "content": content, "encoding": "base64", "sha": sha, "last_commit_id": sha})
				case r.Method == "POST" || r.Method == "PUT":
					var payload map[string]string
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Error(err)
					}
					key := "sha"
					if gitlab {
						key = "last_commit_id"
					}
					if r.Method == "POST" && sha != "" || r.Method == "PUT" && payload[key] != sha {
						w.WriteHeader(409)
						return
					}
					if payload["branch"] != "work" || gitlab && payload["encoding"] != "base64" {
						t.Error("invalid commit")
					}
					content, _ = base64.StdEncoding.DecodeString(payload["content"])
					sha = fmt.Sprintf("%x", sha1.Sum(content))
					w.WriteHeader(201)
				default:
					w.WriteHeader(405)
				}
			}))
			defer proxy.Close()
			p.Connection, p.proxyURL = syncProxy, proxy.URL
			call := func(method string, b []byte, prev string) (remoteBackup, error) {
				return remoteObject(t.Context(), p, "unit", method, b, prev)
			}
			first, err := call("probe", nil, "")
			if err != nil {
				t.Fatal(err)
			}
			first, err = call("GET", nil, "")
			if err != nil || first.version != "" {
				t.Fatal(first, err)
			}
			b, err := backup.Seal(portableRecords{}, "example-pass")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = call("PUT", b, ""); err != nil {
				t.Fatal(err)
			}
			first, err = call("GET", nil, "")
			if err != nil {
				t.Fatal(err)
			}
			tag, versionErr := call("version", nil, "")
			if versionErr != nil || tag.data != nil || tag.version == "" || tag.version != first.version {
				t.Fatal("cloud overwrite version", tag.version, versionErr)
			}
			if _, err = unsealBackup(first.data, "example-pass"); err != nil {
				t.Fatal(err)
			}
			if _, err = call("PUT", []byte("new revision"), first.version); err != nil {
				t.Fatal(err)
			}
			if _, err = call("PUT", b, first.version); err == nil {
				t.Fatal("stale write")
			}
			if _, err = call("PUT", b, ""); err == nil {
				t.Fatal("creation race")
			}
			public = true
			if _, err = call("PUT", b, sha); err == nil || !strings.Contains(err.Error(), "私密") {
				t.Fatal("public repository accepted", err)
			}
		})
	}
}
