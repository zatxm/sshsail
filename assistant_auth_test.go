package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestOpenAIHeadersFollowOrigin(t *testing.T) {
	for _, tc := range []struct{ endpoint, header, want string }{
		{"https://api.openai.com", "x-api-key", "Authorization"},
		{"https://api.openai.com:443/v1", "x-api-key", "Authorization"},
		{"https://compatible.example/v1", "x-api-key", "x-api-key"},
		{"https://api.openai.com.example/v1", "x-api-key", "x-api-key"},
	} {
		p := aiProvider{Kind: "OpenAI", Endpoint: tc.endpoint, AuthHeader: tc.header}
		for _, suffix := range []string{"/models", "/responses"} {
			u, err := providerURL(p, suffix)
			if err != nil {
				t.Fatal(err)
			}
			if u.Path != "/v1"+suffix {
				t.Fatalf("unexpected path %s", u.Path)
			}
			r, _ := http.NewRequest("GET", u.String(), nil)
			p.authorize(r, "fixture")
			if r.Header.Get(tc.want) == "" || (r.Header.Get("Authorization") != "" && r.Header.Get("x-api-key") != "") {
				t.Fatalf("%s: expected only %s", u.Host, tc.want)
			}
		}
	}
}

func TestProviderPresetModelAuth(t *testing.T) {
	for _, preset := range providerPresets {
		for _, endpoint := range []string{preset.endpoint, preset.chinaEndpoint} {
			if endpoint == "" {
				continue
			}
			t.Run(endpoint, func(t *testing.T) {
				p := aiProvider{Kind: preset.kind, Endpoint: endpoint, AuthHeader: "x-api-key"}
				for _, suffix := range []string{"/models", "/chat/completions"} {
					if preset.kind == "Anthropic" && suffix != "/models" {
						suffix = "/messages"
					}
					u, err := providerURL(p, suffix)
					if err != nil || u.String() != endpoint+suffix {
						t.Fatalf("URL %v, error %v", u, err)
					}
					r, _ := http.NewRequest("GET", u.String(), nil)
					key := "fixture"
					if preset.name == "Ollama" {
						key = ""
					}
					p.authorize(r, key)
					switch {
					case preset.kind == "Anthropic":
						if r.Header.Get("x-api-key") != key || r.Header.Get("anthropic-version") == "" || r.Header.Get("Authorization") != "" {
							t.Fatal("expected Anthropic API-key authentication")
						}
					case preset.name == "Ollama":
						if len(r.Header) != 0 {
							t.Fatal("local Ollama without credentials should send no headers")
						}
					default:
						if r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("x-api-key") != "" {
							t.Fatal("expected Bearer authentication")
						}
					}
				}
			})
		}
	}
}

func TestModelCatalogRejectsUnexpectedResponse(t *testing.T) {
	for _, tc := range []struct {
		body      string
		wantError bool
	}{
		{`{"error":{"message":"invalid credentials"}}`, true},
		{`{"base_resp":{"status_code":1004,"status_msg":"login failed"}}`, true},
		{`{"object":"list","data":[]}`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, tc.body) }))
		_, err := fetchModelList(t.Context(), aiProvider{Kind: "OpenAI", Endpoint: srv.URL}, "")
		srv.Close()
		if (err != nil) != tc.wantError {
			t.Errorf("response %s, error %v", tc.body, err)
		}
	}
}

func TestClaudeModelPagesAndSeparateCatalogOrigin(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path == "/catalog" {
			if r.Header.Get("x-api-key") != "" || r.Header.Get("Authorization") != "" {
				t.Error("separate catalog received provider credentials")
			}
			io.WriteString(w, `{"data":[]}`)
			return
		}
		if r.URL.Path != "/v1/models" || r.Header.Get("x-api-key") != "fixture" || r.Header.Get("anthropic-version") == "" {
			t.Error("incorrect Claude list request")
		}
		if r.URL.Query().Get("after_id") == "one" {
			io.WriteString(w, `{"data":[{"id":"two"}],"has_more":false}`)
			return
		}
		io.WriteString(w, `{"data":[{"id":"one"}],"has_more":true,"last_id":"one"}`)
	}))
	defer srv.Close()
	p := aiProvider{Kind: "Anthropic", Endpoint: srv.URL}
	got, err := fetchModelList(t.Context(), p, "fixture")
	if err != nil || requests != 2 || !slices.Equal(got, []string{"one", "two"}) {
		t.Fatal("Claude pagination failed", err)
	}
	p.Endpoint, p.ModelsURL = "https://api.anthropic.com/v1", srv.URL+"/catalog"
	if _, err := fetchModelList(t.Context(), p, "fixture"); err != nil || requests != 3 {
		t.Fatal("separate catalog failed", err)
	}
}
