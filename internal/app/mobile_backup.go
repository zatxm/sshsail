package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/zatxm/sshsail/internal/backup"
	"golang.org/x/crypto/ssh"
)

type SyncTarget = syncPrefs
type BackupScope = backupScope
type mobileTokenSink struct{}

func SyncKinds() []string                             { return slices.Clone(syncKinds) }
func (p syncPrefs) Label() string                     { return p.targetLabel() }
func (p syncPrefs) RouteKey() string                  { return "sync-route/" + p.routeKey() }
func (p syncPrefs) TargetID() string                  { return p.syncTargetID() }
func (p syncPrefs) Directories() bool                 { return p.isDrive() || p.isFileServer() || p.Kind == baiduDrive }
func (p syncPrefs) WithRoute(proxy string) SyncTarget { return p.withProxy(proxy) }
func (p *syncPrefs) Prepare() error {
	if p.describesObjectURL() && p.Endpoint != "" {
		if err := p.buildObjectURL(); err != nil {
			return err
		}
	}
	if p.Kind == googleDrive {
		p.GoogleVisible = true
	}
	if p.Kind == "FTP" {
		p.Server.Name = ""
	}
	if p.KeyRef != "" || p.Server.Key != "" || p.Server.KeyPassRef != "" || p.Server.Credential != "" || p.Server.Secret != "" || p.Server.Identity != "" {
		return errors.New("请重新配置同步服务")
	}
	return p.validate()
}
func (p syncPrefs) CreateSnippet(ctx context.Context, secret string) (string, error) {
	if !p.isSnippet() || p.URL != "" {
		return "", errors.New("请选择代码片段服务")
	}
	return createSnippet(ctx, p, secret)
}
func (p syncPrefs) Object(ctx context.Context, secret, method string, data []byte, previous string, save func(string) error) ([]byte, string, error) {
	if err := p.Prepare(); err != nil {
		return nil, "", err
	}
	if save != nil {
		ctx = context.WithValue(ctx, mobileTokenSink{}, save)
	}
	obj, err := remoteObject(ctx, p, secret, method, data, previous)
	return obj.data, obj.version, err
}
func (p syncPrefs) SSHObject(ctx context.Context, conn *ssh.Client, method string, data []byte, previous string) ([]byte, string, error) {
	if err := p.Prepare(); err != nil {
		return nil, "", err
	}
	if conn == nil || (p.Kind != "SSH" && p.Kind != "SFTP") {
		return nil, "", errors.New("未连接到同步主机")
	}
	server := p.Server
	server.Protocol = p.Kind
	server.Name = server.Address
	server.Auth = "auto"
	client, err := connectFileTransfer(ctx, server, conn, true)
	if err != nil {
		return nil, "", err
	}
	defer client.Close()
	r, ok := client.(syncFileRemote)
	if !ok {
		return nil, "", errors.New("服务器不支持同步")
	}
	obj, err := syncRemoteFile(r, p.File, method, data, previous)
	return obj.data, obj.version, err
}

func BackupOptions() [][2]string {
	var out [][2]string
	for _, s := range backupSections {
		if s.id != "mcp" && s.id != "zcode" {
			out = append(out, [2]string{s.id, s.title})
		}
	}
	return out
}
func (s backupScope) Enabled(k string) bool  { return s.enabled(k) }
func (s *backupScope) Set(k string, on bool) { s.set(k, on) }
func (s backupScope) Describe(r backup.Records) backup.Records {
	// Preserve explicitly empty desktop categories when updating a shared archive.
	var ids []string
	if old := r[backupScopeRecord]; old != nil {
		_ = json.Unmarshal(old, &ids)
	}
	for k := range r {
		if c := backupCategory(k); c != "" && !slices.Contains(ids, c) {
			ids = append(ids, c)
		}
	}
	slices.Sort(ids)
	r[backupScopeRecord], _ = json.Marshal(ids)
	return r
}

func ValidateBackup(items backup.Records) error {
	for k, v := range items {
		kind, id, _ := strings.Cut(k, "/")
		if kind == "host" {
			var p Profile
			if json.Unmarshal(v, &p) != nil || !validNoteFolder(p.Group) || p.Credential != "" || p.Identity != "" || p.Key != "" || p.KeyPassRef != "" || p.Tunnel.KeyPassRef != "" || p.OTPRef != "" || p.Secret != "" || p.Tunnel.Credential != "" || p.Tunnel.Identity != "" || p.Tunnel.Key != "" || p.Tunnel.Secret != "" {
				return errors.New("主机记录无效")
			}
		}
		if (kind == "host-group" || kind == "command-group") && !validNoteFolder(id) {
			return errors.New("目录名称无效")
		}
	}
	_, _, err := restorePortable(items, Settings{}, noteLibrary{})
	return err
}
func (s backupScope) SelectRecords(r backup.Records) backup.Records {
	out := s.part(r, true)
	for k, v := range out {
		kind, id, _ := strings.Cut(k, "/")
		switch kind {
		case "zcode", "mcp":
			delete(out, k)
		case "provider":
			var p aiProvider
			if json.Unmarshal(v, &p) != nil || !p.WebProvider() || p.ID != id {
				delete(out, k)
			}
		case "api-key":
			var p aiProvider
			var key backupProviderKey
			if !s.enabled("ai") || json.Unmarshal(r["provider/"+id], &p) != nil || !p.WebProvider() || p.ID != id || json.Unmarshal(v, &key) != nil || key.Kind != p.Kind || key.Endpoint != p.Endpoint {
				delete(out, k)
			}
		}
	}
	return out
}

func OpenArchiveInPlace(data []byte, pass string) (backup.Records, error) {
	return normalizeBackup(backup.OpenInPlace(data, pass))
}
