package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zatxm/sshsail/internal/sshconn"
)

func TestProxySettingsAppliedAtConnectionTime(t *testing.T) {
	old := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = old })
	host := Profile{UseProxy: true}
	if _, err := host.proxy(); !errors.Is(err, errMissingProxy) {
		t.Fatalf("unchecked proxy: %v", err)
	}
	for _, tc := range []struct {
		url  string
		kind sshconn.ProxyKind
		tls  bool
	}{
		{"socks5://localhost:1081", sshconn.ProxySOCKS5, false},
		{"https://localhost:1081", sshconn.ProxyHTTPConnect, true},
		{"http://localhost:1081", sshconn.ProxyHTTPConnect, false},
	} {
		if err := saveSettings(Settings{ProxyURL: tc.url}); err != nil {
			t.Fatal(err)
		}
		got, err := host.proxy()
		if err != nil || got == nil || got.Kind != tc.kind || got.Address != "localhost:1081" || got.TLS != tc.tls {
			t.Fatalf("%+v %v", got, err)
		}
	}
	if got, err := (Profile{}).proxy(); got != nil || err != nil {
		t.Fatal("host inherited a proxy without opting in")
	}
	var cfg Settings
	if err := json.Unmarshal([]byte(`{"UpdateProxy":"http://localhost:80","Hosts":[{"ProxyType":"SOCKS5","ProxyAddress":"localhost:1080"}],"Providers":[{"Proxy":"http://localhost:80"}],"SyncServices":[{"Proxy":"http://localhost:80","PreferDirect":true}]}`), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.ProxyURL != "" || cfg.UseUpdateProxy || cfg.Hosts[0].UseProxy || cfg.Providers[0].UseProxy || cfg.SyncServices[0].Connection != syncDirect {
		t.Fatal("legacy proxy configuration was reused")
	}
}

func TestProxyModesAndAIClient(t *testing.T) {
	for _, kind := range syncKinds {
		p := syncPrefs{Kind: kind, Connection: syncProxy}
		if !errors.Is(p.validate(), errMissingProxy) {
			t.Errorf("%s accepted missing proxy", kind)
		}
		p.Connection = syncDirectFirst
		if err := p.checkConnection(); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "provider.invalid" || r.URL.Path != "/models" || !r.URL.IsAbs() {
			t.Error("unexpected proxy request")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	p := aiProvider{UseProxy: true, proxyURL: srv.URL}
	client, err := p.client()
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	res, err := client.Get("http://provider.invalid/models")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatal(res.Status)
	}
	t.Setenv("HTTP_PROXY", srv.URL)
	if tr, err := proxyTransport(false, srv.URL); err != nil || tr.Proxy != nil {
		t.Fatal("direct transport inherited a proxy")
	}
}

func TestProxyRoutesMatchDestinationsAndPreserveSecrets(t *testing.T) {
	service := syncPrefs{Kind: "WebDAV", ID: "original", URL: "https://site.invalid/backup", User: "alice", KeyRef: "source-secret", Connection: syncProxy}
	src := Settings{ProxyURL: "socks5://localhost:1081", UseUpdateProxy: true, SyncServices: []syncPrefs{service}}
	records := portable(src, noteLibrary{}, true)
	data, _ := json.Marshal(records)
	if strings.Contains(string(data), "source-secret") || strings.Contains(string(data), "site.invalid") {
		t.Fatal("service credentials or URL exported")
	}
	other := service
	other.User = "bob"
	other.Connection = syncDirectFirst
	service.ID, service.KeyRef, service.Connection = "local", "local-secret", syncDirect
	local := Settings{SyncServices: []syncPrefs{other, service}, ActiveSyncID: service.ID}
	got, _, err := restorePortable(records, local, noteLibrary{})
	if err != nil {
		t.Fatal(err)
	}
	target := got.activeSync()
	if !got.UseUpdateProxy || target.Connection != syncProxy || target.proxyURL != src.ProxyURL || target.KeyRef != "local-secret" || got.SyncServices[0] != other || local.activeSync().Connection != syncDirect {
		t.Fatal("wrong service or settings changed in place")
	}
	disabled := backupScope{Omit: []string{"preferences"}}
	if got, _, err = restorePortable(disabled.part(records, true), local, noteLibrary{}); err != nil || got.UseUpdateProxy || got.ProxyURL != "" || got.activeSync().Connection != syncDirect {
		t.Fatal("disabled preferences restored", err)
	}
}

func TestZCodeProxyPerCLI(t *testing.T) {
	const address = "socks5://127.0.0.1:1081"
	t.Setenv("HTTPS_PROXY", "ambient")
	t.Setenv("http_proxy", "ambient")
	t.Setenv("NO_PROXY", "*")
	dir := t.TempDir()
	fixture := zCodeFixture(t, filepath.Join(dir, "mock"), `printf '{"upper":"%s","lower":"%s","all":"%s","bypass":"%s"}\n' "${HTTPS_PROXY-}" "${http_proxy-}" "${ALL_PROXY-}" "${NO_PROXY-}"`)
	cfg := zCodePrefs{Enabled: true, Defaults: map[string]zCodeOptions{}}
	agents := slices.Clone(zCodeCLIs)
	selection := zCodeSelection{Directory: dir}
	for i, a := range agents {
		agents[i].path = fixture
		selection.Programs = append(selection.Programs, a.program)
		cfg.Defaults[a.program] = zCodeOptions{UseProxy: i%2 == 0}
	}
	if _, err := cfg.task(selection, agents, nil); !errors.Is(err, errMissingProxy) {
		t.Fatal("missing proxy permitted", err)
	}
	for i := range agents {
		agents[i].proxyURL = address
	}
	task, err := cfg.task(selection, agents, map[string]zCodeOptions{"claude": {UseProxy: true}})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range task.agents {
		use := cfg.Defaults[a.program].UseProxy || a.program == "claude"
		if use != a.options.UseProxy {
			t.Fatal("wrong proxy flag", a.program)
		}
		s := zCodeWire{ctx: t.Context(), dir: dir, agent: a}
		err = s.connect(nil, "", func(string) error {
			row, err := s.next()
			if err != nil {
				return err
			}
			want, bypass := "", ""
			if use {
				want, bypass = address, "localhost,127.0.0.1,::1"
			}
			if row["upper"] != want || row["lower"] != want || row["all"] != want || row["bypass"] != bypass {
				t.Errorf("incorrect CLI environment for %s", a.program)
			}
			return nil
		})
		if err != nil {
			t.Fatal(a.program, err)
		}
	}
	if os.Getenv("HTTPS_PROXY") != "ambient" || cfg.Defaults["claude"].UseProxy {
		t.Fatal("override escaped its task")
	}
}

func TestRejectInvalidZCodeAndProxyBackup(t *testing.T) {
	for _, v := range []string{`{"Paths":{"codex":"not-absolute"}}`, `{"Defaults":{"pi":{"Permission":99}}}`, `{"Defaults":{"unknown":{}}}`, `{"Directory":"bad\u0000path"}`, `{"Parallel":101}`} {
		if _, _, err := restorePortable(portableRecords{"zcode/preferences": json.RawMessage(v)}, Settings{}, noteLibrary{}); err == nil {
			t.Fatal("invalid ZCode backup accepted", v)
		}
	}
	for k, v := range map[string]string{"proxy/preferences": `{"ProxyURL":"http://test:80/path"}`, "sync-route/" + strings.Repeat("f", 32): `"invalid"`} {
		if _, _, err := restorePortable(portableRecords{k: json.RawMessage(v)}, Settings{}, noteLibrary{}); err == nil {
			t.Fatal("invalid route accepted", k)
		}
	}
}
