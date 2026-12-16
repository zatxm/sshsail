package app

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/httpclient"
)

func (p syncPrefs) repositoryServer() string {
	if p.Endpoint != "" {
		return strings.TrimRight(p.Endpoint, "/")
	}
	if p.Kind == "GitLab" {
		return "https://gitlab.com"
	}
	return "https://gitea.com"
}

func (p syncPrefs) repositoryURL() (*url.URL, error) {
	u, err := endpointURL(p.repositoryServer())
	if err != nil || u.RawQuery != "" || u.ForceQuery {
		return nil, errors.New("请输入有效的服务地址")
	}
	names := strings.Split(p.URL, "/")
	if !backup.ValidRemoteFile(p.URL) || len(names) < 2 || p.Kind == "Gitea" && len(names) != 2 {
		return nil, errors.New("请输入完整的仓库路径")
	}
	if !backup.ValidRemoteFile(p.File) {
		return nil, errors.New("请输入有效的远程文件路径")
	}
	if p.Kind == "GitLab" {
		return u.JoinPath("api/v4/projects", url.PathEscape(p.URL)), nil
	}
	return u.JoinPath("api/v1/repos", url.PathEscape(names[0]), url.PathEscape(names[1])), nil
}

// Never include request URLs or server response bodies in credential-related errors.
func backupRequest(ctx context.Context, client *http.Client, method, target string, body io.Reader, headers http.Header) (*http.Response, error) {
	req, e := http.NewRequestWithContext(ctx, method, target, body)
	if e != nil {
		return nil, e
	}
	req.Header = headers.Clone()
	res, e := client.Do(req)
	if e != nil {
		return nil, httpclient.RedactError(e)
	}
	return res, nil
}

func syncHTTPError(kind string, code int) error {
	if code == 409 || code == 412 {
		return errors.New("远程文件已更改，请重试")
	}
	return fmt.Errorf("%s HTTP %d", kind, code)
}

func repositoryObject(ctx context.Context, p syncPrefs, token, method string, data []byte, previous string) (remoteBackup, error) {
	var empty remoteBackup
	if token == "" {
		return empty, errors.New("请输入访问令牌")
	}
	repo, err := p.repositoryURL()
	if err != nil {
		return empty, err
	}
	client, err := p.httpClient(90 * time.Second)
	if err != nil {
		return empty, err
	}
	if client.Transport != nil {
		defer client.CloseIdleConnections()
	}
	gitlab := p.Kind == "GitLab"
	headers := make(http.Header)
	if gitlab {
		headers.Set("PRIVATE-TOKEN", token)
	} else {
		headers.Set("Authorization", "token "+token)
	}
	get := func(target *url.URL) (*http.Response, error) {
		return backupRequest(ctx, client, "GET", target.String(), nil, headers)
	}
	res, err := get(repo)
	if err != nil {
		return empty, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return empty, syncHTTPError(p.Kind, res.StatusCode)
	}
	var info struct {
		Private    bool
		Visibility string
		Branch     string `json:"default_branch"`
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&info); err != nil {
		return empty, err
	}
	if gitlab && info.Visibility != "private" || !gitlab && !info.Private {
		return empty, errors.New("同步目标需要设为私密")
	}
	if method == "probe" {
		return empty, nil
	}
	if info.Branch == "" {
		info.Branch = "main"
	}
	var file *url.URL
	if gitlab {
		file = repo.JoinPath("repository/files", url.PathEscape(p.File))
	} else {
		file = repo.JoinPath("contents", strings.Join(escapePathParts(p.File), "/"))
	}
	switch method {
	case "GET", "version":
		q := url.Values{"ref": {info.Branch}}
		file.RawQuery = q.Encode()
		res, err := get(file)
		if err != nil {
			return empty, err
		}
		defer res.Body.Close()
		if res.StatusCode == 404 {
			return empty, nil
		}
		if res.StatusCode != 200 {
			return empty, syncHTTPError(p.Kind, res.StatusCode)
		}
		var record struct {
			SHA, Encoding, Type string
			Size                int64
			Content             []byte
			Commit              string `json:"last_commit_id"`
		}
		if err := json.NewDecoder(io.LimitReader(res.Body, backup.MaxSize*4/3+1<<20)).Decode(&record); err != nil {
			return empty, err
		}
		if record.Size > backup.MaxSize || len(record.Content) > backup.MaxSize {
			return empty, errors.New("备份超过64MiB")
		}
		id := record.SHA
		if gitlab {
			id = record.Commit
		} else if record.Type != "file" {
			return empty, errors.New("无效的同步版本")
		}
		if !validGitID(id) {
			return empty, errors.New("无效的同步版本")
		}
		if method == "version" {
			return remoteBackup{version: id}, nil
		}
		// Gitea omits inline content above the server's configured blob size.
		if !gitlab && record.Encoding == "" && record.Size > 0 {
			raw := repo.JoinPath("raw", strings.Join(escapePathParts(p.File), "/"))
			raw.RawQuery = q.Encode()
			res, e := get(raw)
			if e != nil {
				return empty, e
			}
			defer res.Body.Close()
			if res.StatusCode != 200 {
				return empty, syncHTTPError(p.Kind, res.StatusCode)
			}
			record.Content, e = backup.Read(res.Body)
			if e != nil {
				return empty, e
			}
			var digest hash.Hash = sha1.New()
			if len(id) == 64 {
				digest = sha256.New()
			}
			fmt.Fprintf(digest, "blob %d%c", len(record.Content), 0)
			digest.Write(record.Content)
			if hex.EncodeToString(digest.Sum(nil)) != id {
				return empty, errors.New("远程文件已更改，请重试")
			}
		} else if record.Encoding != "base64" {
			return empty, errors.New("无效的同步版本")
		}
		if int64(len(record.Content)) != record.Size {
			return empty, errors.New("无效的同步版本")
		}
		return remoteBackup{record.Content, id}, nil
	case "PUT":
		verb := "POST"
		payload := map[string]any{"branch": info.Branch, "content": data}
		if gitlab {
			payload["commit_message"] = "SshSail backup"
			payload["encoding"] = "base64"
		} else {
			payload["message"] = "SshSail backup"
		}
		if previous != "" {
			if !validGitID(previous) {
				return empty, errors.New("无效的同步版本")
			}
			verb = "PUT"
			if gitlab {
				payload["last_commit_id"] = previous
			} else {
				payload["sha"] = previous
			}
		}
		b, err := json.Marshal(payload)
		if err != nil {
			return empty, err
		}
		headers.Set("Content-Type", "application/json")
		res, err := backupRequest(ctx, client, verb, file.String(), bytes.NewReader(b), headers)
		if err != nil {
			return empty, err
		}
		defer res.Body.Close()
		if res.StatusCode/100 != 2 {
			return empty, syncHTTPError(p.Kind, res.StatusCode)
		}
		return empty, nil
	default:
		return empty, errors.New("无效的同步操作")
	}
}

func escapePathParts(path string) []string {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return parts
}
func validGitID(s string) bool {
	return (len(s) == 40 || len(s) == 64) && strings.Trim(s, "0123456789abcdef") == ""
}
