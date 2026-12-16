package app

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/httpclient"
)

const baiduPan = "https://pan.baidu.com"
const baiduPCS = "https://d.pcs.baidu.com/rest/2.0/pcs/file"

type baiduAPI struct {
	client *http.Client
	token  string
}

type baiduUploadBody struct {
	io.Reader
	head, data, tail []byte
}

func (b *baiduUploadBody) reader() io.ReadCloser {
	return io.NopCloser(io.MultiReader(bytes.NewReader(b.head), bytes.NewReader(b.data), bytes.NewReader(b.tail)))
}

type baiduStatus struct {
	Errno     int `json:"errno"`
	ErrorCode int `json:"error_code"`
}

func (e baiduStatus) code() int {
	if e.Errno != 0 {
		return e.Errno
	}
	return e.ErrorCode
}

func baiduError(operation string, code int) error {
	return fmt.Errorf("Baidu Netdisk %s (%d)", operation, code)
}

// All credential-bearing calls go to fixed Baidu endpoints or trusted Baidu PCS hosts.
func baiduFileHost(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Port() != "" && u.Port() != "443" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.HasSuffix(host, ".pcs.baidu.com") || host == "pcs.baidu.com" || strings.HasSuffix(host, ".baidupcs.com")
}

func (a baiduAPI) request(ctx context.Context, operation, method, target string, query url.Values, body io.Reader, contentType string) (*http.Response, error) {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || u.Host != "pan.baidu.com" && !baiduFileHost(u) {
		return nil, errors.New("无效的百度网盘服务地址")
	}
	q := u.Query()
	for key, value := range query {
		q[key] = value
	}
	h := http.Header{"User-Agent": {"pan.baidu.com"}}
	if a.token != "" {
		q.Set("access_token", a.token)
	}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, errors.New("无效的百度网盘服务地址")
	}
	req.Header = h
	if b, ok := body.(*baiduUploadBody); ok {
		req.ContentLength = int64(len(b.head) + len(b.data) + len(b.tail))
		req.GetBody = func() (io.ReadCloser, error) { return b.reader(), nil }
	}
	r, err := a.client.Do(req)
	if err != nil {
		return nil, httpclient.RedactError(err)
	}
	if r.StatusCode/100 != 2 && !(operation == "download" && r.StatusCode/100 == 3) {
		defer r.Body.Close()
		var status baiduStatus
		if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&status) == nil && status.code() != 0 {
			return nil, baiduError(operation, status.code())
		}
		return nil, baiduError(operation, r.StatusCode)
	}
	return r, nil
}

func (a baiduAPI) json(ctx context.Context, operation, method, target string, query url.Values, body io.Reader, contentType string, out any) error {
	r, err := a.request(ctx, operation, method, target, query, body, contentType)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(out); err != nil {
		return errors.New("无效的百度网盘响应")
	}
	return nil
}

func (cfg driveOAuthConfig) baiduToken(ctx context.Context, client *http.Client, form url.Values) (driveToken, error) {
	endpoint := "/code2token"
	fields := map[string]string{"client_id": cfg.ClientID, "client_secret": cfg.ClientSecret}
	if form.Get("grant_type") == "refresh_token" {
		endpoint = "/refreshtoken"
		fields["refresh_token"] = form.Get("refresh_token")
	} else {
		fields["code"] = form.Get("code")
		fields["redirect_uri"] = form.Get("redirect_uri")
		fields["state"] = form.Get("state")
	}
	payload, _ := json.Marshal(fields)
	var result struct {
		baiduStatus
		Access  string   `json:"access_token"`
		Refresh string   `json:"refresh_token"`
		Seconds int64    `json:"expires_in"`
		Paths   []string `json:"authorized_paths"`
	}
	a := baiduAPI{client: client}
	err := a.json(ctx, "OAuth", http.MethodPost, cfg.TokenURL+endpoint, nil, bytes.NewReader(payload), "application/json", &result)
	if err != nil {
		return driveToken{}, err
	}
	if result.code() != 0 {
		return driveToken{}, baiduError("OAuth", result.code())
	}
	if result.Access == "" || result.Refresh == "" || result.Seconds <= 0 || result.Seconds > 365*24*60*60 {
		return driveToken{}, errors.New("无效的授权响应")
	}
	root := path.Join("/apps", cfg.BaiduApp)
	for _, allowed := range result.Paths {
		if allowed == "" || !strings.HasPrefix(allowed, "/") {
			continue
		}
		allowed = path.Clean(allowed)
		if allowed == "/" || root == allowed || strings.HasPrefix(root, allowed+"/") {
			return driveToken{result.Access, result.Refresh, time.Now().Add(time.Duration(result.Seconds) * time.Second)}, nil
		}
	}
	return driveToken{}, errors.New("请授权百度网盘应用专用目录")
}

func (a baiduAPI) account(ctx context.Context) (string, error) {
	var result struct {
		baiduStatus
		UK int64 `json:"uk"`
	}
	endpoint := baiduPan + "/rest/2.0/xpan/nas"
	params := url.Values{"method": {"uinfo"}}
	if err := a.json(ctx, "account", http.MethodGet, endpoint, params, nil, "", &result); err != nil {
		return "", err
	}
	if result.code() != 0 {
		return "", baiduError("account", result.code())
	}
	if result.UK <= 0 {
		return "", errors.New("无效的百度网盘响应")
	}
	return strconv.FormatInt(result.UK, 10), nil
}

type baiduRevision struct {
	parent string
	id     int64
}

func baiduRevisionID(parent string, data []byte) string {
	hash := sha256.New()
	io.WriteString(hash, parent)
	hash.Write(data)
	return hex.EncodeToString(hash.Sum(nil)[:16])
}

func (a baiduAPI) tip(ctx context.Context, dir, prefix string) (string, baiduRevision, bool, error) {
	const size = 200
	heads := map[string]baiduRevision{}
	parents := map[string]bool{}
	for page := 0; page < 100; page++ {
		var result struct {
			baiduStatus
			List []struct {
				Path string `json:"path"`
				ID   int64  `json:"fs_id"`
				Dir  int    `json:"isdir"`
			} `json:"list"`
		}
		q := url.Values{"method": {"list"}, "dir": {dir}, "order": {"name"}, "desc": {"0"}, "limit": {strconv.Itoa(size)}, "start": {strconv.Itoa(page * size)}}
		if err := a.json(ctx, "list", http.MethodGet, baiduPan+"/rest/2.0/xpan/file", q, nil, "", &result); err != nil {
			return "", baiduRevision{}, false, err
		}
		if result.code() == -9 && page == 0 {
			return "", baiduRevision{}, false, nil
		}
		if result.code() != 0 {
			return "", baiduRevision{}, false, baiduError("list", result.code())
		}
		for _, f := range result.List {
			name := path.Base(f.Path)
			if f.Dir != 0 || path.Dir(f.Path) != dir || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".bak") {
				continue
			}
			parent, id, ok := strings.Cut(name[len(prefix):len(name)-4], "-")
			if !ok || f.ID <= 0 || len(id) != 32 || parent != "root" && len(parent) != 32 || parent == id {
				return "", baiduRevision{}, true, errors.New("无效的同步版本")
			}
			heads[id] = baiduRevision{parent, f.ID}
			parents[parent] = true
		}
		if len(result.List) < size {
			break
		}
		if page == 99 {
			return "", baiduRevision{}, true, errors.New("百度网盘备份目录中的文件过多")
		}
	}
	for id := range parents {
		delete(heads, id)
	}
	if len(heads) > 1 {
		return "", baiduRevision{}, true, errors.New("百度网盘存在并发备份，请保留需要的分支后重试")
	}
	for id, f := range heads {
		return id, f, true, nil
	}
	if len(parents) != 0 {
		return "", baiduRevision{}, true, errors.New("无效的同步版本")
	}
	return "", baiduRevision{}, true, nil
}

func (a baiduAPI) makeDir(ctx context.Context, dir string) error {
	var result baiduStatus
	endpoint := baiduPan + "/rest/2.0/xpan/file"
	q := url.Values{"method": {"create"}}
	form := url.Values{"path": {dir}, "isdir": {"1"}, "size": {"0"}, "rtype": {"0"}}
	if err := a.json(ctx, "mkdir", http.MethodPost, endpoint, q, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", &result); err != nil {
		return err
	}
	if result.code() != 0 && result.code() != -8 && result.code() != 31061 {
		return baiduError("mkdir", result.code())
	}
	return nil
}

func (a baiduAPI) download(ctx context.Context, rev baiduRevision) ([]byte, error) {
	var result struct {
		baiduStatus
		List []struct {
			Link string `json:"dlink"`
		} `json:"list"`
	}
	args := url.Values{"method": {"filemetas"}, "dlink": {"1"}, "fsids": {"[" + strconv.FormatInt(rev.id, 10) + "]"}}
	if err := a.json(ctx, "filemetas", http.MethodGet, baiduPan+"/rest/2.0/xpan/multimedia", args, nil, "", &result); err != nil {
		return nil, err
	}
	if result.code() != 0 {
		return nil, baiduError("filemetas", result.code())
	}
	if len(result.List) != 1 {
		return nil, errors.New("无效的百度网盘响应")
	}
	u, err := url.Parse(result.List[0].Link)
	if err != nil || !baiduFileHost(u) {
		return nil, errors.New("无效的百度网盘服务地址")
	}
	target := u.String()
	for n := 0; n < 5; n++ {
		r, err := a.request(ctx, "download", http.MethodGet, target, nil, nil, "")
		if err != nil {
			return nil, err
		}
		if r.StatusCode/100 == 2 {
			defer r.Body.Close()
			if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
				var status baiduStatus
				if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&status) == nil && status.code() != 0 {
					return nil, baiduError("download", status.code())
				}
				return nil, errors.New("无效的百度网盘响应")
			}
			return backup.Read(r.Body)
		}
		u, err := r.Location()
		r.Body.Close()
		if err != nil || !baiduFileHost(u) {
			return nil, errors.New("无效的百度网盘服务地址")
		}
		target = u.String()
		// The CDN redirect already carries its own download authorization.
		a.token = ""
	}
	return nil, errors.New("无效的百度网盘服务地址")
}

func (a baiduAPI) uploadPart(ctx context.Context, target, name string, query url.Values, data []byte) (string, error) {
	var framing bytes.Buffer
	w := multipart.NewWriter(&framing)
	if _, err := w.CreateFormFile("file", name); err != nil {
		return "", err
	}
	head := framing.Len()
	if err := w.Close(); err != nil {
		return "", err
	}
	var result struct {
		baiduStatus
		MD5 string `json:"md5"`
	}
	// The archive remains in a single slice. The multipart framing is only a few hundred bytes.
	body := &baiduUploadBody{head: framing.Bytes()[:head], data: data, tail: framing.Bytes()[head:]}
	body.Reader = body.reader()
	if err := a.json(ctx, "upload", http.MethodPost, target, query, body, w.FormDataContentType(), &result); err != nil {
		return "", err
	}
	if result.code() != 0 {
		return "", baiduError("upload", result.code())
	}
	return result.MD5, nil
}

func (a baiduAPI) upload(ctx context.Context, name string, data []byte) error {
	if len(data) == 0 || len(data) > backup.MaxSize {
		return errors.New("无效的备份大小")
	}
	const blockSize = 4 << 20
	digests := make([]string, 0, (len(data)+blockSize-1)/blockSize)
	for offset := 0; offset < len(data); offset += blockSize {
		digest := md5.Sum(data[offset:min(offset+blockSize, len(data))])
		digests = append(digests, hex.EncodeToString(digest[:]))
	}
	blocks, _ := json.Marshal(digests)
	form := url.Values{"path": {name}, "size": {strconv.Itoa(len(data))}, "isdir": {"0"}, "autoinit": {"1"}, "block_list": {string(blocks)}}
	var pre struct {
		baiduStatus
		ID     string `json:"uploadid"`
		Blocks []int  `json:"block_list"`
	}
	endpoint := baiduPan + "/rest/2.0/xpan/file"
	if err := a.json(ctx, "precreate", http.MethodPost, endpoint, url.Values{"method": {"precreate"}}, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", &pre); err != nil {
		return err
	}
	if pre.code() != 0 {
		return baiduError("precreate", pre.code())
	}
	if pre.ID == "" {
		return errors.New("无效的百度网盘响应")
	}
	if len(pre.Blocks) != 0 {
		var location struct {
			baiduStatus
			Servers []struct{ Server string } `json:"servers"`
		}
		params := url.Values{"method": {"locateupload"}, "appid": {"250528"}, "upload_version": {"2.0"}, "path": {name}, "uploadid": {pre.ID}}
		if err := a.json(ctx, "locateupload", http.MethodGet, baiduPCS, params, nil, "", &location); err != nil {
			return err
		}
		if location.code() != 0 {
			return baiduError("locateupload", location.code())
		}
		var host string
		for _, server := range location.Servers {
			if u, err := url.Parse(server.Server); err == nil && baiduFileHost(u) {
				host = "https://" + u.Host
				break
			}
		}
		if host == "" {
			return errors.New("无效的百度网盘服务地址")
		}
		for _, i := range pre.Blocks {
			if i < 0 || i >= len(digests) {
				return errors.New("无效的百度网盘响应")
			}
			q := url.Values{"method": {"upload"}, "type": {"tmpfile"}, "path": {name}, "uploadid": {pre.ID}, "partseq": {strconv.Itoa(i)}}
			digest, err := a.uploadPart(ctx, host+"/rest/2.0/pcs/superfile2", path.Base(name), q, data[i*blockSize:min((i+1)*blockSize, len(data))])
			if err != nil {
				return err
			}
			if digest != digests[i] {
				return errors.New("百度网盘分片校验失败")
			}
		}
	}
	form.Del("autoinit")
	form.Set("uploadid", pre.ID)
	form.Set("rtype", "0")
	var result struct {
		baiduStatus
		Path string `json:"path"`
	}
	if err := a.json(ctx, "create", http.MethodPost, endpoint, url.Values{"method": {"create"}}, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", &result); err != nil {
		return err
	}
	if result.code() != 0 {
		return baiduError("create", result.code())
	}
	if result.Path != name {
		return errors.New("远程文件已更改，请重试")
	}
	return nil
}

func baiduObject(ctx context.Context, p syncPrefs, credential, method string, data []byte, previous string) (remoteBackup, error) {
	client, err := p.httpClient(90 * time.Second)
	if err != nil {
		return remoteBackup{}, err
	}
	if client.Transport != nil {
		defer client.CloseIdleConnections()
	}
	token, err := driveAccess(ctx, p, credential, client)
	if err != nil {
		return remoteBackup{}, err
	}
	return (baiduAPI{client: client, token: token}).object(ctx, p, method, data, previous)
}

func (a baiduAPI) object(ctx context.Context, p syncPrefs, method string, data []byte, previous string) (remoteBackup, error) {
	var empty remoteBackup
	root := path.Join("/apps", p.URL)
	dir := path.Join(root, path.Dir(p.File))
	prefix := "sshsail.rev." + shaText([]byte(path.Base(p.File)))[:16] + "."
	if method == "probe" {
		account, err := a.account(ctx)
		if err != nil {
			return empty, err
		}
		if p.Account != "" && p.Account != account {
			return empty, errors.New("云盘账号已更改，请重新授权")
		}
		_, _, _, err = a.tip(ctx, dir, prefix)
		return empty, err
	}
	version, rev, exists, err := a.tip(ctx, dir, prefix)
	if err != nil {
		return empty, err
	}
	switch method {
	case "version":
		return remoteBackup{version: version}, nil
	case http.MethodGet:
		if version == "" {
			return empty, nil
		}
		content, err := a.download(ctx, rev)
		if err != nil {
			return empty, err
		}
		if baiduRevisionID(rev.parent, content) != version {
			return empty, errors.New("百度网盘备份校验失败")
		}
		return remoteBackup{content, version}, nil
	case http.MethodPut:
		if version != previous {
			return empty, errors.New("远程文件已更改，请重试")
		}
		if !exists && dir != root {
			current := root
			for _, part := range strings.Split(strings.TrimPrefix(dir, root+"/"), "/") {
				current = path.Join(current, part)
				if err := a.makeDir(ctx, current); err != nil {
					return empty, err
				}
			}
		}
		parent := version
		if parent == "" {
			parent = "root"
		}
		id := baiduRevisionID(parent, data)
		if err := a.upload(ctx, path.Join(dir, prefix+parent+"-"+id+".bak"), data); err != nil {
			return empty, err
		}
		after, _, _, err := a.tip(ctx, dir, prefix)
		if err != nil {
			return empty, err
		}
		if after != id {
			return empty, errors.New("远程文件已更改，请重试")
		}
		return remoteBackup{version: id}, nil
	default:
		return empty, errors.New("无效的同步操作")
	}
}
