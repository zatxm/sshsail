package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type snippetFile struct {
	Content   string
	Truncated bool
	RawURL    string `json:"raw_url"`
}
type remoteSnippet struct {
	Files  map[string]snippetFile
	Public bool
}

// Keep immutable, parent-linked revisions: simultaneous PATCHes add distinct files.
// A fork is visible instead of silently overwriting another device's edits.
func snippetTip(files map[string]snippetFile, prefixes ...string) (string, snippetFile, error) {
	prefix := "sshsail-"
	if len(prefixes) > 0 {
		prefix = prefixes[0]
	}
	heads := map[string]snippetFile{}
	parents := map[string]bool{}
	for name, f := range files {
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".bak") {
			continue
		}
		parent, id, ok := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".bak"), "-")
		if !ok || len(id) != 32 || parent != "root" && len(parent) != 32 {
			return "", snippetFile{}, errors.New("无效的同步版本")
		}
		heads[id] = f
		parents[parent] = true
	}
	for id := range parents {
		delete(heads, id)
	}
	if len(heads) > 1 {
		return "", snippetFile{}, errors.New("代码片段存在并发修改，请保留需要的分支后重试")
	}
	for id, f := range heads {
		return id, f, nil
	}
	return "", snippetFile{}, nil
}
func (p syncPrefs) snippetEndpoint() (*url.URL, error) {
	base := "https://api.github.com"
	switch p.Kind {
	case "GitHub Gist":
	case "Gitee":
		base = "https://gitee.com/api/v5"
	default:
		return nil, errors.New("请选择同步服务")
	}
	if p.API != "" {
		base = p.API
	}
	u, e := endpointURL(base)
	if e != nil || u.Scheme != "https" || u.RawQuery != "" {
		return nil, errors.New("请输入有效的HTTPS API地址")
	}
	return u.JoinPath("gists"), nil
}

func snippetCredential(ctx context.Context, p syncPrefs, endpoint *url.URL, token string) (string, error) {
	if token != "" {
		return token, nil
	}
	if p.Kind != "GitHub Gist" {
		return "", errors.New("请输入访问令牌")
	}
	host := endpoint.Hostname()
	if strings.EqualFold(endpoint.Host, "api.github.com") {
		host = "github.com"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	b, e := backgroundCommand(ctx, "gh", "auth", "token", "--hostname", host).Output()
	if e != nil || len(b) > 16384 || len(bytes.TrimSpace(b)) == 0 {
		return "", errors.New("请先登录GitHub CLI或填写访问令牌")
	}
	return strings.TrimSpace(string(b)), nil
}
func snippetObject(ctx context.Context, p syncPrefs, token, method string, data []byte, previous string) (remoteBackup, error) {
	endpoint, e := p.snippetEndpoint()
	if e != nil {
		return remoteBackup{}, e
	}
	token, e = snippetCredential(ctx, p, endpoint, token)
	if e != nil {
		return remoteBackup{}, e
	}
	if method == "probe" {
		if p.URL == "" {
			return snippetAPI(ctx, p, endpoint.JoinPath("..", "user").String(), token, "probe", nil, "")
		}
		method = "GET"
	}
	return snippetAPI(ctx, p, endpoint.JoinPath(p.URL).String(), token, method, data, previous)
}
func snippetAPI(ctx context.Context, p syncPrefs, endpoint, token, method string, data []byte, previous string) (remoteBackup, error) {
	client, err := p.httpClient(90 * time.Second)
	if err != nil {
		return remoteBackup{}, err
	}
	if client.Transport != nil {
		defer client.CloseIdleConnections()
	}
	request := func(verb, target string, body []byte, auth bool) (*http.Response, error) {
		u, e := url.Parse(target)
		if e != nil {
			return nil, e
		}
		if auth && p.Kind == "Gitee" && token != "" {
			q := u.Query()
			q.Set("access_token", token)
			u.RawQuery = q.Encode()
		}
		req, e := http.NewRequestWithContext(ctx, verb, u.String(), bytes.NewReader(body))
		if e != nil {
			return nil, e
		}
		if auth && p.Kind != "Gitee" && token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, e := client.Do(req)
		if e != nil {
			return nil, fmt.Errorf("%s: %w", p.Kind, redactTransport(e))
		}
		if res.StatusCode/100 != 2 {
			res.Body.Close()
			return nil, fmt.Errorf("%s HTTP %d", p.Kind, res.StatusCode)
		}
		return res, nil
	}
	if method == "probe" {
		res, err := request("GET", endpoint, nil, true)
		if err == nil {
			res.Body.Close()
		}
		return remoteBackup{}, err
	}
	filename := p.File
	if filename == "" {
		filename = defaultSnippetFile
	}
	prefix := "sshsail-"
	if filename != defaultSnippetFile {
		prefix = "sshsail.rev." + shaText([]byte(filename))[:16] + "."
	}
	loadFiles := func(limit int64) (map[string]snippetFile, error) {
		res, e := request("GET", endpoint, nil, true)
		if e != nil {
			return nil, e
		}
		defer res.Body.Close()
		var s remoteSnippet
		if err := json.NewDecoder(io.LimitReader(res.Body, limit)).Decode(&s); err != nil {
			return nil, err
		}
		if s.Public {
			return nil, errors.New("同步目标需要设为私密")
		}
		return s.Files, nil
	}
	readFile := func(f snippetFile, limit int64) ([]byte, error) {
		var src io.Reader = strings.NewReader(f.Content)
		if f.Truncated || f.Content == "" {
			u, e := url.Parse(f.RawURL)
			api, _ := url.Parse(endpoint)
			sameAPI := u != nil && strings.EqualFold(u.Host, api.Host)
			if e != nil || u.Scheme != "https" || u.User != nil || !(sameAPI || p.Kind == "GitHub Gist" && u.Host == "gist.githubusercontent.com") {
				return nil, errors.New("无效的代码片段文件地址")
			}
			res, e := request("GET", u.String(), nil, sameAPI)
			if e != nil {
				return nil, e
			}
			defer res.Body.Close()
			src = res.Body
		}
		reader := base64.NewDecoder(base64.StdEncoding, src)
		raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
		if int64(len(raw)) > limit {
			return nil, errors.New("代码片段文件超过大小限制")
		}
		return raw, err
	}
	if method == "notebook-attachment" {
		files, err := loadFiles(maxBackup)
		if err != nil {
			return remoteBackup{}, err
		}
		if len(files) == 0 || len(files) > notebookCloudAttachmentLimit/notebookSnippetPart+1 {
			return remoteBackup{}, errors.New("无效的笔记附件")
		}
		raw := make([]byte, 0, min(len(files)*notebookSnippetPart, notebookCloudCipherLimit))
		for part := range len(files) {
			f, ok := files[notebookSnippetName(part)]
			if !ok {
				return remoteBackup{}, errors.New("云端附件不存在")
			}
			chunk, err := readFile(f, notebookSnippetPart)
			if err != nil {
				return remoteBackup{}, err
			}
			if len(raw)+len(chunk) > cap(raw) {
				return remoteBackup{}, errors.New("无效的笔记附件")
			}
			raw = append(raw, chunk...)
		}
		return remoteBackup{data: raw}, nil
	}
	load := func() (string, snippetFile, error) {
		files, err := loadFiles(16 << 20)
		if err != nil {
			return "", snippetFile{}, err
		}
		id, rev, err := snippetTip(files, prefix)
		if named, ok := files[filename]; ok && (id == "" || prefix != "sshsail-") {
			rev = named
		}
		return id, rev, err
	}
	id, f, e := load()
	if e != nil {
		return remoteBackup{}, e
	}
	if method == "version" && (id != "" || f == (snippetFile{})) {
		return remoteBackup{version: id}, nil
	}
	if id == "" && f == (snippetFile{}) {
		if method == "GET" {
			return remoteBackup{}, nil
		}
	} else {
		b, e := readFile(f, maxBackup)
		if e != nil {
			return remoteBackup{}, e
		}
		digest := shaText(b)[:32]
		if id != "" && digest != id {
			return remoteBackup{}, errors.New("无效的同步版本")
		}
		id = digest
		if method == "version" {
			return remoteBackup{version: id}, nil
		}
		if method == "GET" {
			return remoteBackup{b, id}, nil
		}
	}
	if previous != id {
		return remoteBackup{}, errors.New("远程文件已更改，请重试")
	}
	parent := id
	if parent == "" {
		parent = "root"
	}
	next := shaText(data)[:32]
	name := prefix + parent + "-" + next + ".bak"
	content := base64.StdEncoding.EncodeToString(data)
	files := map[string]any{filename: map[string]string{"content": content}}
	if prefix != "sshsail-" {
		content = next
	}
	files[name] = map[string]string{"content": content}
	doc, _ := json.Marshal(map[string]any{"files": files})
	res, e := request("PATCH", endpoint, doc, true)
	if e != nil {
		return remoteBackup{}, e
	}
	res.Body.Close()
	tip, _, e := load()
	if e != nil {
		return remoteBackup{}, backupFailureAt("verify-remote", e)
	}
	if tip != next {
		return remoteBackup{}, backupFailureAt("verify-remote", errors.New("远程文件已更改，请重试"))
	}
	return remoteBackup{}, nil
}
func redactTransport(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}

func createSnippet(ctx context.Context, p syncPrefs, token string) (string, error) {
	return createSnippetFiles(ctx, p, token, "SshSail", map[string]map[string]any{"sshsail.txt": {"content": "SshSail encrypted backup"}})
}

func createSnippetFiles(ctx context.Context, p syncPrefs, token, description string, files map[string]map[string]any) (string, error) {
	endpoint, e := p.snippetEndpoint()
	if e != nil {
		return "", e
	}
	token, e = snippetCredential(ctx, p, endpoint, token)
	if e != nil {
		return "", e
	}
	kind := p.Kind
	body := map[string]any{"public": false, "description": description, "files": files}
	if kind == "Gitee" {
		body["access_token"] = token
	} else if kind != "GitHub Gist" {
		return "", errors.New("请选择同步服务")
	}
	data, _ := json.Marshal(body)
	req, e := http.NewRequestWithContext(ctx, "POST", endpoint.String(), bytes.NewReader(data))
	if e != nil {
		return "", e
	}
	req.Header.Set("Content-Type", "application/json")
	if kind != "Gitee" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client, e := p.httpClient(30 * time.Second)
	if e != nil {
		return "", e
	}
	if client.Transport != nil {
		defer client.CloseIdleConnections()
	}
	res, e := client.Do(req)
	if e != nil {
		return "", redactTransport(e)
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return "", fmt.Errorf("%s HTTP %d", kind, res.StatusCode)
	}
	var v struct {
		ID     string
		Public bool
	}
	if e = json.NewDecoder(io.LimitReader(res.Body, int64(len(data))+1<<20)).Decode(&v); e != nil {
		return "", e
	}
	if v.ID == "" {
		return "", errors.New("请输入代码片段ID")
	}
	if v.Public {
		return "", errors.New("同步目标需要设为私密")
	}
	e = (syncPrefs{Kind: kind, URL: v.ID}).validate()
	return v.ID, e
}
