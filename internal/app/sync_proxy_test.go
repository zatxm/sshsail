package app

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSyncPrefersDirectAndFallsBack(t *testing.T) {
	var proxyRequests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyRequests.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "backup" || r.Method != http.MethodPost {
			t.Errorf("proxy received incomplete fallback request: %s %q %v", r.Method, body, err)
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer proxy.Close()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.WriteHeader(http.StatusOK)
		case "/denied":
			w.WriteHeader(http.StatusForbidden)
		case "/lost":
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
		}
	}))
	defer target.Close()
	client, err := (syncPrefs{Connection: syncDirectFirst, proxyURL: proxy.URL}).httpClient(5 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	for path, status := range map[string]int{"/ok": 200, "/denied": 403} {
		resp, err := client.Get(target.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatal(path, resp.Status)
		}
	}
	if resp, err := client.Post(target.URL+"/lost", "text/plain", strings.NewReader("backup")); err == nil {
		resp.Body.Close()
		t.Fatal("replayed write with lost response")
	}
	if proxyRequests.Load() != 0 {
		t.Fatal("used proxy despite reaching the destination")
	}
	target.Close() // new direct connections are refused; the original POST is safe to send via the proxy
	resp, err := client.Post(target.URL, "text/plain", strings.NewReader("backup"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || proxyRequests.Load() != 1 {
		t.Fatal("missing proxy fallback")
	}
}

func TestBackupSOCKS5(t *testing.T) {
	// The destination exists only inside this proxy. Its reply exercises the actual backup GET path.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan error, 1)
	go func() {
		done <- func() error {
			c, err := ln.Accept()
			if err != nil {
				return err
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(4 * time.Second))
			expect := func(want []byte) error {
				got := make([]byte, len(want))
				if _, err := io.ReadFull(c, got); err != nil {
					return err
				}
				if !bytes.Equal(got, want) {
					return fmt.Errorf("unexpected SOCKS frame %x", got)
				}
				return nil
			}
			if err := expect([]byte{5, 1, 0}); err != nil {
				return err
			}
			if _, err := c.Write([]byte{5, 0}); err != nil {
				return err
			}
			const host = "backup.invalid"
			header := append([]byte{5, 1, 0, 3, byte(len(host))}, host...)
			if err := expect(append(header, 0, 80)); err != nil {
				return err
			}
			if _, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80}); err != nil {
				return err
			}
			r, err := http.ReadRequest(bufio.NewReader(c))
			if err != nil {
				return err
			}
			defer r.Body.Close()
			if r.Method != "GET" || r.Host != host || r.URL.Path != "/backup" {
				return fmt.Errorf("unexpected request %s %s", r.Method, r.URL)
			}
			_, err = io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 7\r\nETag: \"v1\"\r\nConnection: close\r\n\r\nfixture")
			return err
		}()
	}()
	p := syncPrefs{Kind: "WebDAV", URL: "http://backup.invalid/backup", AllowHTTP: true, Connection: syncProxy, proxyURL: "socks5://" + ln.Addr().String()}
	v, err := remoteObject(t.Context(), p, "", "GET", nil, "")
	ln.Close()
	if serverErr := <-done; serverErr != nil {
		t.Fatal(serverErr)
	}
	if err != nil || string(v.data) != "fixture" {
		t.Fatal(v, err)
	}
}

func TestBackupProxyRoutes(t *testing.T) {
	seen := make(chan string, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Method + " " + r.Host
		if r.Method == "CONNECT" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer proxy.Close()
	expect := func(want string) {
		t.Helper()
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("got %s, want %s", got, want)
			}
		default:
			t.Fatal("proxy bypassed:", want)
		}
	}
	for _, kind := range []string{"WebDAV", "S3"} {
		p := syncPrefs{Kind: kind, Endpoint: "http://storage.invalid", File: "archive", Bucket: "backups", Region: "test", User: "test", AllowHTTP: true, Connection: syncProxy, proxyURL: proxy.URL}
		if err := p.buildObjectURL(); err != nil {
			t.Fatal(err)
		}
		if _, err := remoteObject(t.Context(), p, "test", "probe", nil, ""); err != nil {
			t.Fatal(err)
		}
		method := "PROPFIND"
		if kind == "S3" {
			method = "HEAD"
		}
		expect(method + " storage.invalid")
		// No Endpoint here to exercise a direct object PUT independently of DAV directory setup.
		p.Endpoint = ""
		if _, err := remoteObject(t.Context(), p, "test", "PUT", []byte("fixture"), ""); err != nil {
			t.Fatal(err)
		}
		expect("PUT storage.invalid")
	}
	for _, kind := range []string{"GitHub Gist", "Gitee"} {
		p := syncPrefs{Kind: kind, API: "https://snippet.invalid", Connection: syncProxy, proxyURL: proxy.URL}
		if _, err := remoteObject(t.Context(), p, "test", "probe", nil, ""); err == nil {
			t.Fatal("proxy rejection ignored")
		}
		expect("CONNECT snippet.invalid:443")
		if _, err := createSnippet(t.Context(), p, "test"); err == nil {
			t.Fatal("created snippet despite proxy rejection")
		}
		expect("CONNECT snippet.invalid:443")
	}
	for _, raw := range []string{"127.0.0.1:80", "ftp://localhost:21", "socks5://localhost:70000", "socks5://user:pw@localhost:1080"} {
		if _, err := httpProxyURL(raw); err == nil {
			t.Fatal("accepted invalid proxy", raw)
		}
	}
}
