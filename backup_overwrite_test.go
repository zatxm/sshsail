package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestOverwriteCloudBackup(t *testing.T) {
	const password = "new backup password"
	scope := backupScope{Omit: []string{"hosts"}}
	local := portableRecords{"folder/local": []byte(`"local"`), "host-group/omitted": []byte(`"omitted"`)}
	for _, tc := range []struct {
		name             string
		exists, conflict bool
	}{{"replace", true, false}, {"create", false, false}, {"concurrent edit", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			var uploaded []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/active" {
					t.Errorf("wrong destination %s", r.URL.Path)
					w.WriteHeader(404)
					return
				}
				switch r.Method {
				case http.MethodHead:
					if !tc.exists {
						w.WriteHeader(404)
						return
					}
					w.Header().Set("ETag", `"v1"`)
				case http.MethodPut:
					if tc.exists && r.Header.Get("If-Match") != `"v1"` || !tc.exists && r.Header.Get("If-None-Match") != "*" {
						t.Error("missing version guard")
					}
					if tc.conflict {
						w.WriteHeader(412)
						return
					}
					var err error
					uploaded, err = io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
					}
				default:
					t.Errorf("unexpected %s", r.Method)
					w.WriteHeader(405)
				}
			}))
			defer srv.Close()
			p := syncPrefs{ID: "active", Kind: "WebDAV", URL: srv.URL + "/active"}
			base, err := overwriteCloudBackup(t.Context(), p, "", password, local, scope)
			if tc.conflict {
				if err == nil || len(base) != 0 || uploaded != nil {
					t.Fatal("accepted stale write")
				}
				return
			}
			if err != nil || len(base) == 0 || !bytes.Equal(base, uploaded) {
				t.Fatal("baseline must match the uploaded ciphertext", err)
			}
			records, err := unsealBackup(base, password)
			if err != nil || !reflect.DeepEqual(records, scope.describe(scope.part(local, true))) {
				t.Fatal("unexpected cloud contents", err)
			}
			if len(local) != 2 {
				t.Fatal("changed local records")
			}
		})
	}
}
