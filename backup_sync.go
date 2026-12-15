package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

type syncPrefs struct {
	Server                                   Profile `json:",omitzero"`
	ID                                       string  `json:",omitempty"`
	Kind, URL, User, Region, KeyRef, AutoRef string
	Account                                  string `json:",omitempty"`
	GoogleVisible                            bool   `json:",omitempty"`
	Proxy                                    string `json:",omitempty"`
	PreferDirect                             bool   `json:",omitempty"`
	Endpoint                                 string `json:",omitempty"`
	Bucket                                   string `json:",omitempty"`
	File                                     string `json:",omitempty"`
	VirtualHost                              bool   `json:",omitempty"`
	PassRef                                  string `json:",omitempty"`
	API                                      string `json:",omitempty"`
	AllowHTTP                                bool   `json:",omitempty"`
}

var syncKinds = []string{"WebDAV", "S3", "GitHub Gist", "Gitee", "Gitea", "GitLab", googleDrive, oneDrive, baiduDrive, "SSH", "SFTP", "FTP"}

func (p syncPrefs) validate() error {
	if p.isFileServer() {
		return p.validateSyncFile()
	}
	if _, err := httpProxyURL(p.Proxy); err != nil {
		return err
	}
	switch p.Kind {
	case "Gitea", "GitLab":
		_, err := p.repositoryURL()
		return err
	case baiduDrive:
		if !validRemoteFile(p.File) || strings.ContainsAny(p.File, ":*?\"<>|") || len(p.File) > 200 {
			return errors.New("请输入有效的远程文件路径")
		}
		if !validRemoteFile(p.URL) || strings.ContainsAny(p.URL, "/:*?\"<>|") {
			return errors.New("请输入百度网盘应用名称")
		}
		if strings.TrimSpace(p.User) == "" || strings.ContainsAny(p.User, " /\r\n\t") {
			return errors.New("请输入AppKey")
		}
		return nil
	case googleDrive, oneDrive:
		return p.validateDrive()
	case "GitHub Gist", "Gitee":
		if _, err := p.snippetEndpoint(); err != nil {
			return err
		}
		if len(p.URL) > 128 {
			return errors.New("请输入代码片段ID")
		}
		for _, r := range p.URL {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
				return errors.New("请输入代码片段ID")
			}
		}
		if p.File != "" && (!validRemoteFile(p.File) || strings.Contains(p.File, "/") || strings.HasPrefix(p.File, "sshsail.rev.") || (strings.HasPrefix(p.File, "sshsail-") && strings.HasSuffix(p.File, ".bak"))) {
			return errors.New("请输入有效的文件名")
		}
	case "WebDAV", "S3":
		u, e := serviceURL(p.URL, p.AllowHTTP)
		if e != nil {
			return e
		}
		if u.RawQuery != "" || u.Path == "" || strings.HasSuffix(u.Path, "/") {
			return errors.New("请输入完整的远程文件地址")
		}
		if p.Kind == "S3" && (p.User == "" || p.Region == "" || strings.ContainsAny(p.Region, "/\r\n ")) {
			return errors.New("请输入S3区域和访问密钥ID")
		}
	default:
		return errors.New("请选择同步服务")
	}
	return nil
}
func shaText(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func signS3(r *http.Request, p syncPrefs, secret string, data []byte, now time.Time) {
	mac := func(key []byte, msg string) []byte {
		m := hmac.New(sha256.New, key)
		io.WriteString(m, msg)
		return m.Sum(nil)
	}
	stamp := now.UTC().Format("20060102T150405Z")
	day := stamp[:8]
	digest := shaText(data)
	r.Header.Set("X-Amz-Date", stamp)
	r.Header.Set("X-Amz-Content-Sha256", digest)
	names := "host;x-amz-content-sha256;x-amz-date"
	var uri strings.Builder
	for _, b := range []byte(r.URL.Path) {
		if b == '/' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("-._~", rune(b)) {
			uri.WriteByte(b)
		} else {
			fmt.Fprintf(&uri, "%%%02X", b)
		}
	}
	r.URL.RawPath = uri.String()
	cr := strings.Join([]string{r.Method, uri.String(), "", "host:" + r.URL.Host + "\nx-amz-content-sha256:" + digest + "\nx-amz-date:" + stamp + "\n", names, digest}, "\n")
	scope := day + "/" + p.Region + "/s3/aws4_request"
	key := mac(mac(mac(mac([]byte("AWS4"+secret), day), p.Region), "s3"), "aws4_request")
	sig := mac(key, "AWS4-HMAC-SHA256\n"+stamp+"\n"+scope+"\n"+shaText([]byte(cr)))
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+p.User+"/"+scope+", SignedHeaders="+names+", Signature="+hex.EncodeToString(sig))
}

type remoteBackup struct {
	data    []byte
	version string
}

type backupStageError struct {
	stage string
	error
}

func (e backupStageError) Unwrap() error { return e.error }

func backupFailureAt(stage string, err error) error {
	var failure backupStageError
	if err == nil || errors.As(err, &failure) {
		return err
	}
	return backupStageError{stage: stage, error: err}
}

func remoteObject(ctx context.Context, p syncPrefs, secret, method string, data []byte, previous string) (remoteBackup, error) {
	if e := p.validate(); e != nil {
		return remoteBackup{}, e
	}
	if p.isFileServer() {
		return syncFileObject(ctx, p, secret, method, data, previous)
	}
	if p.isRepository() {
		return repositoryObject(ctx, p, secret, method, data, previous)
	}
	if p.Kind == baiduDrive {
		return baiduObject(ctx, p, secret, method, data, previous)
	}
	if p.isDrive() {
		return cloudDriveObject(ctx, p, secret, method, data, previous)
	}
	if p.isSnippet() {
		if p.URL == "" && method != "probe" {
			return remoteBackup{}, errors.New("远程服务尚无备份")
		}
		return snippetObject(ctx, p, secret, method, data, previous)
	}
	client, err := p.httpClient(90 * time.Second)
	if err != nil {
		return remoteBackup{}, err
	}
	if client.Transport != nil {
		defer client.CloseIdleConnections()
	}
	if p.Kind == "WebDAV" && p.Endpoint != "" && (method == "probe" || method == "PUT") {
		if err := prepareDAVFolders(ctx, client, p, secret); err != nil || method == "probe" {
			return remoteBackup{}, err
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
		return remoteBackup{}, e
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
		return remoteBackup{}, e
	}
	defer res.Body.Close()
	if p.Kind == "WebDAV" && method == "version" && (davRedirect(res.StatusCode) || res.StatusCode == 405 || res.StatusCode == 501 || res.StatusCode/100 == 2 && !strongTag(res.Header.Get("ETag"))) {
		tag, err := davTag(ctx, client, req)
		return remoteBackup{version: tag}, err
	}
	if p.Kind == "WebDAV" && method == "GET" && davRedirect(res.StatusCode) {
		return readDAVRedirect(ctx, client, req, res, p.AllowHTTP)
	}
	if (verb == "GET" || method == "version") && res.StatusCode == 404 {
		return remoteBackup{}, nil
	}
	if res.StatusCode == 409 || res.StatusCode == 412 {
		return remoteBackup{}, errors.New("远程文件已更改，请重试")
	}
	if res.StatusCode/100 != 2 {
		return remoteBackup{}, fmt.Errorf("%s HTTP %d", p.Kind, res.StatusCode)
	}
	if method == "version" {
		tag := res.Header.Get("ETag")
		if !strongTag(tag) {
			return remoteBackup{}, errors.New("同步服务需要提供强ETag")
		}
		return remoteBackup{version: tag}, nil
	}
	if method != "GET" {
		return remoteBackup{}, nil
	}
	tag := res.Header.Get("ETag")
	if !strongTag(tag) {
		return remoteBackup{}, errors.New("同步服务需要提供强ETag")
	}
	b, e := backupBytes(res.Body)
	return remoteBackup{b, tag}, e
}
func readBackupFile(file string) ([]byte, error) {
	f, e := os.Open(file)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	return backupBytes(f)
}
func syncBasePath(dir string, p syncPrefs) string {
	parts := []string{p.Kind, p.URL, p.User, p.Region}
	if p.ID != "" && p.ID != legacySyncID {
		parts = append(parts, p.ID)
	}
	if p.isRepository() {
		parts = append(parts, p.repositoryServer(), p.File)
	}
	if p.isDrive() {
		parts = append(parts, p.Account, p.File)
	}
	if p.GoogleVisible && p.Kind == googleDrive {
		parts = append(parts, "drive.file")
	}
	if p.Kind == baiduDrive {
		parts = append(parts, p.Account, p.File)
	}
	if p.isSnippet() && p.File != "" && p.File != defaultSnippetFile {
		parts = append(parts, p.File)
	}
	if p.isFileServer() {
		parts = append(parts, p.Server.Address, strconv.Itoa(p.Server.Port), p.Server.User, p.File)
	}
	if p.API != "" {
		parts = append(parts, p.API)
	}
	return filepath.Join(dir, ".sync-"+shaText([]byte(strings.Join(parts, "\x00")))[:32])
}

// Rebuild both the archive and its sync baseline solely from the local selection.
// The version guard still rejects a concurrent write from another device.
func overwriteCloudBackup(ctx context.Context, p syncPrefs, secret, pass string, local portableRecords, scope backupScope) ([]byte, error) {
	current, err := remoteObject(ctx, p, secret, "version", nil, "")
	if err != nil {
		return nil, backupFailureAt("read-remote-version", err)
	}
	upload := scope.part(local, true)
	if err := copyBackupDeviceSettings(upload, nil); err != nil {
		return nil, backupFailureAt("select-remote-records", err)
	}
	sealed, err := sealBackup(scope.describe(upload), pass)
	if err != nil {
		return nil, backupFailureAt("encrypt-remote", err)
	}
	if _, err = remoteObject(ctx, p, secret, "PUT", sealed, current.version); err != nil {
		return nil, backupFailureAt("write-remote", err)
	}
	return sealed, nil
}

func syncBackup(ctx context.Context, p syncPrefs, secret, pass, dir string, local portableRecords, uploadVersion *string, opts ...backupScope) (portableRecords, []byte, error) {
	uploadOnly := uploadVersion != nil
	file := syncBasePath(dir, p)
	base := portableRecords{}
	if b, e := readBackupFile(file); e == nil {
		base, e = unsealBackup(b, pass)
		if e != nil {
			return nil, nil, backupFailureAt("decrypt-baseline", e)
		}
	} else if !os.IsNotExist(e) {
		return nil, nil, backupFailureAt("read-baseline", e)
	}
	obj, e := remoteObject(ctx, p, secret, "GET", nil, "")
	if e != nil {
		return nil, nil, backupFailureAt("read-remote", e)
	}
	if uploadOnly && obj.version != *uploadVersion {
		return nil, nil, backupFailureAt("check-remote-version", errors.New("远程文件已更改，请重试"))
	}
	remote := portableRecords{}
	if obj.version != "" {
		remote, e = unsealBackup(obj.data, pass)
		if e != nil {
			return nil, nil, backupFailureAt("decrypt-remote", e)
		}
	} else if len(base) > 0 && !uploadOnly {
		return nil, nil, backupFailureAt("check-remote-version", errors.New("远程备份已移除，请重新配置同步目标"))
	}
	scope := backupScope{}
	if len(opts) > 0 {
		scope = opts[0]
	}
	merged := scope.part(local, true)
	if e = copyBackupDeviceSettings(merged, nil); e != nil {
		return nil, nil, backupFailureAt("select-local-records", e)
	}
	if !uploadOnly {
		ancestor := scope.part(base, true)
		shared := scope.part(remote, true)
		defaults := portable(Settings{}, noteLibrary{}, true)
		defaults["trust/ssh"] = json.RawMessage(`""`)
		for _, records := range []portableRecords{ancestor, shared, defaults} {
			if e = copyBackupDeviceSettings(records, nil); e != nil {
				return nil, nil, backupFailureAt("select-remote-records", e)
			}
		}
		for k, v := range defaults {
			if ancestor[k] == nil && merged[k] != nil && shared[k] != nil && (sameBackupRecord(k, merged[k], v) || sameBackupRecord(k, shared[k], v)) {
				ancestor[k] = v
			}
		}
		merged, e = mergePortable(ancestor, merged, shared)
		if e != nil {
			return nil, nil, backupFailureAt("merge", e)
		}
		if _, present := merged["device/preferences"]; present && len(opts) == 0 {
			return nil, nil, backupFailureAt("validate-merged", errors.New("备份包含无效记录"))
		}
		if _, _, e = restorePortable(merged, Settings{}, noteLibrary{}); e != nil {
			return nil, nil, backupFailureAt("validate-merged", e)
		}
	}
	upload := scope.overlay(remote, merged)
	if len(opts) > 0 {
		// Annotate the encrypted archive so restoring a partial cloud backup can preserve other local categories.
		var offered []string
		if b := remote[backupScopeRecord]; b != nil {
			if e = json.Unmarshal(b, &offered); e != nil {
				return nil, nil, backupFailureAt("validate-remote-scope", e)
			}
		} else {
			for k := range remote {
				if c := backupCategory(k); c != "" && !slices.Contains(offered, c) {
					offered = append(offered, c)
				}
			}
		}
		for _, c := range scope.categories() {
			if !slices.Contains(offered, c) {
				offered = append(offered, c)
			}
		}
		slices.Sort(offered)
		upload[backupScopeRecord], _ = json.Marshal(offered)
	}
	baseline := scope.overlay(base, merged)
	if b := upload[backupScopeRecord]; b != nil {
		baseline[backupScopeRecord] = b
	}
	if e = copyBackupDeviceSettings(merged, local); e != nil {
		return nil, nil, backupFailureAt("select-local-records", e)
	}
	result := scope.overlay(local, merged)
	var sealed []byte
	if obj.version != "" && reflect.DeepEqual(upload, remote) {
		sealed = obj.data
	} else {
		sealed, e = sealBackup(upload, pass)
		if e != nil {
			return nil, nil, backupFailureAt("encrypt-remote", e)
		}
		if _, e = remoteObject(ctx, p, secret, "PUT", sealed, obj.version); e != nil {
			return nil, nil, backupFailureAt("write-remote", e)
		}
	}
	if !reflect.DeepEqual(baseline, upload) {
		sealed, e = sealBackup(baseline, pass)
	}
	return result, sealed, backupFailureAt("encrypt-baseline", e)
}
