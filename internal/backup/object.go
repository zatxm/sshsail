package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"
)

// HTTPStore is a WebDAV or S3 backup destination. The caller owns authentication
// settings, proxy configuration and the lifetime of the HTTP client.
type HTTPStore struct {
	Kind, URL, Endpoint, File, User, Region string
	AllowHTTP                               bool
}

type Object struct {
	Data    []byte
	Version string
}

func ValidRemoteFile(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.HasPrefix(s, "../") && !strings.HasPrefix(s, "/") && path.Clean(s) == s && !strings.Contains(s, "\\") && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Request checks, downloads or updates an object using the provider's ETag.
func (p HTTPStore) Request(ctx context.Context, client *http.Client, secret, method string, data []byte, previous string) (Object, error) {
	if p.Kind == "WebDAV" && p.Endpoint != "" && (method == "probe" || method == "PUT") {
		if err := prepareDAVFolders(ctx, client, p, secret); err != nil || method == "probe" {
			return Object{}, err
		}
	}
	verb, target := method, p.URL
	if method == "version" {
		verb = "HEAD"
	}
	if verb == "probe" {
		verb = "GET"
		if p.Kind == "S3" && p.Endpoint != "" {
			bucket, _ := url.Parse(p.URL)
			bucket.Path = strings.TrimSuffix(bucket.Path, "/"+p.File) + "/"
			bucket.RawPath = ""
			target, verb = bucket.String(), "HEAD"
		}
	}
	req, e := http.NewRequestWithContext(ctx, verb, target, bytes.NewReader(data))
	if e != nil {
		return Object{}, e
	}
	if method == "PUT" {
		req.Header.Set("Content-Type", "application/octet-stream")
		if previous == "" {
			req.Header.Set("If-None-Match", "*")
		} else {
			req.Header.Set("If-Match", previous)
		}
	}
	if p.Kind == "S3" {
		signS3(req, p, secret, data, time.Now())
	} else if p.User != "" || secret != "" {
		req.SetBasicAuth(p.User, secret)
	}
	res, e := client.Do(req)
	if e != nil {
		return Object{}, e
	}
	defer res.Body.Close()
	if p.Kind == "WebDAV" && method == "version" && (davRedirect(res.StatusCode) || res.StatusCode == 405 || res.StatusCode == 501 || res.StatusCode/100 == 2 && !StrongETag(res.Header.Get("ETag"))) {
		tag, err := davTag(ctx, client, req)
		return Object{Version: tag}, err
	}
	if p.Kind == "WebDAV" && method == "GET" && davRedirect(res.StatusCode) {
		return readDAVRedirect(ctx, client, req, res, p.AllowHTTP)
	}
	if (verb == "GET" || method == "version") && res.StatusCode == 404 {
		return Object{}, nil
	}
	if res.StatusCode == 409 || res.StatusCode == 412 {
		return Object{}, errors.New("远程文件已更改，请重试")
	}
	if res.StatusCode/100 != 2 {
		return Object{}, fmt.Errorf("%s HTTP %d", p.Kind, res.StatusCode)
	}
	if method == "version" {
		tag := res.Header.Get("ETag")
		if !StrongETag(tag) {
			return Object{}, errors.New("同步服务需要提供强ETag")
		}
		return Object{Version: tag}, nil
	}
	if method != "GET" {
		return Object{}, nil
	}
	tag := res.Header.Get("ETag")
	if !StrongETag(tag) {
		return Object{}, errors.New("同步服务需要提供强ETag")
	}
	b, e := Read(res.Body)
	return Object{b, tag}, e
}
