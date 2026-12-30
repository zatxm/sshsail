package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/httpclient"
)

type syncPrefs struct {
	Server                                   Profile `json:",omitzero"`
	ID                                       string  `json:",omitempty"`
	Kind, URL, User, Region, KeyRef, AutoRef string
	Account                                  string `json:",omitempty"`
	GoogleVisible                            bool   `json:",omitempty"`
	Connection                               string `json:",omitempty"`
	proxyURL                                 string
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
	if err := p.checkConnection(); err != nil {
		return err
	}
	if p.isFileServer() {
		return p.validateSyncFile()
	}
	switch p.Kind {
	case "Gitea", "GitLab":
		_, err := p.repositoryURL()
		return err
	case baiduDrive:
		if !backup.ValidRemoteFile(p.File) || strings.ContainsAny(p.File, ":*?\"<>|") || len(p.File) > 200 {
			return errors.New("请输入有效的远程文件路径")
		}
		if !backup.ValidRemoteFile(p.URL) || strings.ContainsAny(p.URL, "/:*?\"<>|") {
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
		if p.File != "" && (!backup.ValidRemoteFile(p.File) || strings.Contains(p.File, "/") || strings.HasPrefix(p.File, "sshsail.rev.") || (strings.HasPrefix(p.File, "sshsail-") && strings.HasSuffix(p.File, ".bak"))) {
			return errors.New("请输入有效的文件名")
		}
	case "WebDAV", "S3":
		u, e := httpclient.ParseURL(p.URL, p.AllowHTTP)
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
	store := backup.HTTPStore{
		Kind: p.Kind, URL: p.URL, Endpoint: p.Endpoint, File: p.File,
		User: p.User, Region: p.Region, AllowHTTP: p.AllowHTTP,
	}
	object, err := store.Request(ctx, client, secret, method, data, previous)
	return remoteBackup{object.Data, object.Version}, err
}
func readBackupFile(file string) ([]byte, error) {
	return readLocalFile(file, backup.MaxSize, errors.New("备份超过64MiB"))
}

// Match the same destination across devices without exporting logins or device-specific service IDs.
func (p syncPrefs) routeKey() string {
	p.ID = ""
	return p.syncTargetID()
}

func syncBasePath(dir string, p syncPrefs) string {
	return filepath.Join(dir, ".sync-"+p.syncTargetID())
}

func (p syncPrefs) syncTargetID() string {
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
	return shaText([]byte(strings.Join(parts, "\x00")))[:32]
}

func readCloudBackup(ctx context.Context, p syncPrefs, secret, method string, local portableRecords) (remoteBackup, error) {
	obj, err := remoteObject(ctx, p, secret, method, nil, "")
	// First trust on a saved host updates known_hosts after the local snapshot.
	// Include that decision in the merge and in the check for concurrent edits.
	if err == nil && p.Server.Name != "" && (p.Kind == "SSH" || p.Kind == "SFTP") && local[sshTrustBackupKey] != nil {
		err = collectSSHTrust(local)
	}
	return obj, err
}

// Rebuild both the archive and its sync baseline solely from the local selection.
// The version guard still rejects a concurrent write from another device.
func overwriteCloudBackup(ctx context.Context, p syncPrefs, secret, pass string, local portableRecords, scope backupScope) ([]byte, error) {
	current, err := readCloudBackup(ctx, p, secret, "version", local)
	if err != nil {
		return nil, backupFailureAt("read-remote-version", err)
	}
	upload := scope.part(local, true)
	if err := copyBackupDeviceSettings(upload, nil); err != nil {
		return nil, backupFailureAt("select-remote-records", err)
	}
	sealed, err := backup.Seal(scope.describe(upload), pass)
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
	obj, e := readCloudBackup(ctx, p, secret, "GET", local)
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
		for _, records := range []portableRecords{ancestor, shared} {
			if e = copyBackupDeviceSettings(records, nil); e != nil {
				return nil, nil, backupFailureAt("select-remote-records", e)
			}
		}
		merged, e = MergeRecords(ancestor, merged, shared)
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
		sealed, e = backup.Seal(upload, pass)
		if e != nil {
			return nil, nil, backupFailureAt("encrypt-remote", e)
		}
		if _, e = remoteObject(ctx, p, secret, "PUT", sealed, obj.version); e != nil {
			return nil, nil, backupFailureAt("write-remote", e)
		}
	}
	if !reflect.DeepEqual(baseline, upload) {
		sealed, e = backup.Seal(baseline, pass)
	}
	return result, sealed, backupFailureAt("encrypt-baseline", e)
}

// MergeRecords combines already selected portable records. Local and base are
// working copies. Keep remote service routes even on devices without the service.
func MergeRecords(base, local, remote portableRecords) (portableRecords, error) {
	if base == nil {
		base = portableRecords{}
	}
	if local == nil {
		local = portableRecords{}
	}
	defaults := portable(Settings{}, noteLibrary{}, true)
	defaults[sshTrustBackupKey] = json.RawMessage(`""`)
	if err := copyBackupDeviceSettings(defaults, nil); err != nil {
		return nil, err
	}
	for k, v := range remote {
		if strings.HasPrefix(k, "sync-route/") {
			if local[k] == nil {
				local[k] = v
			}
			defaults[k] = json.RawMessage(`""`)
		}
	}
	const device = "device/preferences"
	// On first sync a phone may supply only a palette. Compare that field
	// independently of desktop fonts, theme, language and shortcuts.
	if base[device] == nil && remote[device] != nil && local[device] != nil {
		var here, there backupDevice
		if json.Unmarshal(remote[device], &there) == nil && there.MobilePaletteOnly && json.Unmarshal(local[device], &here) == nil {
			switch {
			case there.Terminal.Palette == "" || there.Terminal.Palette == here.Terminal.Palette:
				base[device] = remote[device]
			case here.Terminal.Palette == "":
				base[device] = local[device]
			}
		}
	}
	for k, v := range defaults {
		if base[k] == nil && local[k] != nil && remote[k] != nil && (sameBackupRecord(k, local[k], v) || sameBackupRecord(k, remote[k], v)) {
			base[k] = v
		}
	}
	return mergePortable(base, local, remote)
}
