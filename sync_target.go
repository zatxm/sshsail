package main

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
)

func httpProxyURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || u.Path != "" && u.Path != "/" {
		return nil, errors.New("请输入有效的代理地址")
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, errors.New("请输入有效的代理地址")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, errors.New("请输入有效的代理地址")
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("请输入有效的代理地址")
	}
	return u, nil
}

func (p syncPrefs) httpClient(timeout time.Duration) (*http.Client, error) {
	u, err := httpProxyURL(p.Proxy)
	if err != nil {
		return nil, err
	}
	client := privateClient(timeout)
	if u == nil && !p.PreferDirect {
		return client, nil
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyURL(u)
	client.Transport = tr
	if p.PreferDirect && u != nil {
		direct := tr.Clone()
		direct.Proxy = nil
		direct.DialContext = (&net.Dialer{Timeout: 4 * time.Second, KeepAlive: 30 * time.Second}).DialContext
		direct.TLSHandshakeTimeout = 4 * time.Second
		client.Transport = &directFirstTransport{direct: direct, proxy: tr}
	}
	return client, nil
}

type directFirstTransport struct {
	direct, proxy *http.Transport
}

func (t *directFirstTransport) CloseIdleConnections() {
	t.direct.CloseIdleConnections()
	t.proxy.CloseIdleConnections()
}

func (t *directFirstTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var connected atomic.Bool
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	resp, err := t.direct.RoundTrip(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	if err == nil || req.Context().Err() != nil {
		return resp, err
	}
	// A lost reply from an upload, token exchange or snippet creation must not replay the write.
	if connected.Load() && req.Method != "GET" && req.Method != "HEAD" && req.Method != "PROPFIND" {
		return nil, err
	}
	retry := req.Clone(req.Context())
	if req.Body != nil && req.Body != http.NoBody {
		if req.GetBody == nil {
			return nil, err
		}
		retry.Body, err = req.GetBody()
		if err != nil {
			return nil, err
		}
	}
	return t.proxy.RoundTrip(retry)
}

const defaultRemoteFile = "sshsail/backup.ssbak"
const defaultSnippetFile = "sshsail-backup.ssbak.b64"

func (p syncPrefs) isSnippet() bool { return p.Kind == "GitHub Gist" || p.Kind == "Gitee" }

func (p syncPrefs) isRepository() bool       { return p.Kind == "Gitea" || p.Kind == "GitLab" }
func (p syncPrefs) isDrive() bool            { return p.Kind == googleDrive || p.Kind == oneDrive }
func (p syncPrefs) describesObjectURL() bool { return p.Kind == "S3" || p.Kind == "WebDAV" }

func validRemoteFile(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.HasPrefix(s, "../") && !strings.HasPrefix(s, "/") && path.Clean(s) == s && !strings.Contains(s, "\\") && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Older configurations stored the complete object URL. Split it only when opening the editor.
func (p syncPrefs) formTarget() syncPrefs {
	if p.Endpoint != "" || p.URL == "" || !p.describesObjectURL() {
		return p
	}
	u, err := url.Parse(p.URL)
	if err != nil {
		return p
	}
	dir, file := path.Split(u.Path)
	p.File = file
	if p.Kind == "S3" {
		address := strings.TrimPrefix(u.Path, "/")
		bucket, object, found := strings.Cut(address, "/")
		host := u.Hostname()
		i := strings.Index(host, ".s3")
		if i > 0 && (strings.HasSuffix(host, ".amazonaws.com") || !found) {
			p.Bucket, p.VirtualHost, p.File = host[:i], true, address
			u.Host = strings.TrimPrefix(u.Host, host[:i]+".")
		} else if found {
			p.Bucket, p.File = bucket, object
		} else if i := strings.IndexByte(host, '.'); i > 0 && net.ParseIP(host) == nil {
			p.Bucket, p.VirtualHost = host[:i], true
			u.Host = strings.TrimPrefix(u.Host, p.Bucket+".")
		}
		dir = ""
	}
	u.Path, u.RawPath = strings.TrimSuffix(dir, "/"), ""
	p.Endpoint = u.String()
	return p
}

func (p *syncPrefs) buildObjectURL() error {
	u, err := serviceURL(p.Endpoint, p.AllowHTTP)
	if err != nil {
		return err
	}
	if u.RawQuery != "" || u.ForceQuery {
		return errors.New("请输入有效的服务地址")
	}
	if !validRemoteFile(p.File) {
		return errors.New("请输入有效的远程文件路径")
	}
	if p.Kind == "S3" {
		if p.Bucket == "" || strings.Trim(p.Bucket, "abcdefghijklmnopqrstuvwxyz0123456789.-") != "" || strings.Contains(p.Bucket, "..") || strings.HasPrefix(p.Bucket, ".") || strings.HasSuffix(p.Bucket, ".") {
			return errors.New("请输入有效的存储桶名称")
		}
		if p.VirtualHost {
			if net.ParseIP(u.Hostname()) != nil {
				return errors.New("IP端点请使用路径式寻址")
			}
			u.Host = p.Bucket + "." + u.Host
		} else {
			u = u.JoinPath(p.Bucket)
		}
	}
	parts := strings.Split(p.File, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	p.URL = u.JoinPath(parts...).String()
	return nil
}

func (p syncPrefs) targetLabel() string {
	if p.isFileServer() {
		address := net.JoinHostPort(p.Server.Address, strconv.Itoa(p.Server.Port))
		if p.Server.Name != "" {
			address = p.Server.Name + " · " + address
		}
		return address + " · " + p.File
	}
	if p.Kind == baiduDrive {
		if p.URL == "" {
			return p.File
		}
		return p.URL + " · " + p.File
	}
	if p.isDrive() {
		if p.Account != "" {
			return p.Account + " · " + p.File
		}
		return p.File
	}
	if p.isSnippet() {
		var details []string
		for _, part := range []string{p.API, p.URL, p.File} {
			if part != "" {
				details = append(details, part)
			}
		}
		if len(details) == 0 {
			return defaultSnippetFile
		}
		return strings.Join(details, " · ")
	}
	if p.isRepository() {
		return p.repositoryServer() + "/" + p.URL + " · " + p.File
	}
	return p.URL
}
