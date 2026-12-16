package backup

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/httpclient"
)

func StrongETag(tag string) bool {
	return len(tag) >= 2 && tag[0] == '"' && tag[len(tag)-1] == '"' && !strings.ContainsAny(tag[1:len(tag)-1], "\"\r\n")
}

// Query only the WebDAV resource. A CDN ETag belongs to a different object.
func davTag(ctx context.Context, client *http.Client, origin *http.Request) (string, error) {
	const prop = `<propfind xmlns="DAV:"><prop><getetag/></prop></propfind>`
	req, err := http.NewRequestWithContext(ctx, "PROPFIND", origin.URL.String(), strings.NewReader(prop))
	if err != nil {
		return "", err
	}
	req.Header = origin.Header.Clone()
	req.Header.Set("Depth", "0")
	req.Header.Set("Content-Type", "application/xml")
	probe := *client
	probe.Timeout = 15 * time.Second
	res, err := probe.Do(req)
	if err != nil {
		return "", httpclient.RedactError(err)
	}
	defer res.Body.Close()
	if res.StatusCode/100 == 2 {
		var doc struct {
			Responses []struct {
				Href  string `xml:"href"`
				Props []struct {
					Tag    string `xml:"prop>getetag"`
					Status string `xml:"status"`
				} `xml:"propstat"`
			} `xml:"response"`
		}
		if err := xml.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&doc); err == nil {
			for _, r := range doc.Responses {
				href, err := origin.URL.Parse(r.Href)
				if err != nil || r.Href == "" || href.Scheme != origin.URL.Scheme || !strings.EqualFold(href.Host, origin.URL.Host) || href.EscapedPath() != origin.URL.EscapedPath() {
					continue
				}
				for _, p := range r.Props {
					tag := strings.TrimSpace(p.Tag)
					if strings.Contains(p.Status, " 200 ") && StrongETag(tag) {
						return tag, nil
					}
				}
			}
		}
	}
	return "", errors.New("同步服务需要提供强ETag")
}

func readDAVRedirect(ctx context.Context, client *http.Client, origin *http.Request, first *http.Response, allowHTTP bool) (Object, error) {
	current := origin.URL
	location := first.Header.Get("Location")
	tag := first.Header.Get("ETag")
	verify := !StrongETag(tag)
	var err error
	if verify {
		tag, err = davTag(ctx, client, origin)
		if err != nil {
			return Object{}, err
		}
	}
	credentials := true
	for range 5 {
		next, e := current.Parse(location)
		if e != nil || location == "" || next.Hostname() == "" || next.User != nil || next.Fragment != "" || (next.Scheme != "https" && !(next.Scheme == "http" && current.Scheme == "http" && (allowHTTP || next.Hostname() == "localhost" || net.ParseIP(next.Hostname()).IsLoopback()))) {
			return Object{}, errors.New("同步服务返回了无效的下载地址")
		}
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, next.String(), nil)
		if e != nil {
			return Object{}, errors.New("同步服务返回了无效的下载地址")
		}
		credentials = credentials && next.Scheme == origin.URL.Scheme && strings.EqualFold(next.Host, origin.URL.Host)
		if credentials {
			req.Header = origin.Header.Clone()
		}
		res, e := client.Do(req)
		if e != nil {
			return Object{}, httpclient.RedactError(e)
		}
		if davRedirect(res.StatusCode) {
			current = next
			location = res.Header.Get("Location")
			res.Body.Close()
			continue
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			return Object{}, errors.New("下载备份失败")
		}
		content, e := Read(res.Body)
		res.Body.Close()
		if e != nil {
			return Object{}, e
		}
		if verify {
			after, e := davTag(ctx, client, origin)
			if e != nil {
				return Object{}, e
			}
			if after != tag {
				return Object{}, errors.New("远程文件已更改，请重试")
			}
		}
		return Object{content, tag}, nil
	}
	return Object{}, errors.New("同步服务重定向次数过多")
}

func davRedirect(status int) bool {
	switch status {
	case 301, 302, 303, 307, 308:
		return true
	}
	return false
}

// The configured endpoint is the existing DAV root. Only its relative subfolders may be created.
func prepareDAVFolders(ctx context.Context, transport *http.Client, p HTTPStore, password string) error {
	root, err := httpclient.ParseURL(p.Endpoint, p.AllowHTTP)
	if err != nil || !ValidRemoteFile(p.File) {
		return errors.New("请输入有效的远程文件路径")
	}
	client := *transport
	client.Timeout = 15 * time.Second
	call := func(verb string) (int, error) {
		req, err := http.NewRequestWithContext(ctx, verb, root.String(), nil)
		if err != nil {
			return 0, err
		}
		req.Header.Set("Depth", "0")
		if p.User != "" || password != "" {
			req.SetBasicAuth(p.User, password)
		}
		res, err := client.Do(req)
		if err != nil {
			return 0, httpclient.RedactError(err)
		}
		res.Body.Close()
		return res.StatusCode, nil
	}
	status, err := call("PROPFIND")
	if err != nil {
		return err
	}
	if status/100 != 2 {
		return fmt.Errorf("WebDAV HTTP %d", status)
	}
	dirs := strings.Split(p.File, "/")
	for _, dir := range dirs[:len(dirs)-1] {
		root = root.JoinPath(url.PathEscape(dir))
		status, err = call("PROPFIND")
		if err != nil {
			return err
		}
		if status/100 == 2 {
			continue
		}
		if status != http.StatusNotFound {
			return fmt.Errorf("WebDAV %s HTTP %d", dir, status)
		}
		status, err = call("MKCOL")
		if err != nil {
			return err
		}
		if status == http.StatusMethodNotAllowed {
			status, err = call("PROPFIND")
			if err != nil {
				return err
			}
		}
		if status/100 != 2 {
			return fmt.Errorf("WebDAV %s HTTP %d", dir, status)
		}
	}
	return nil
}
