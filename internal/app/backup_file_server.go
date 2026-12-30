package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/backup"
	"github.com/zatxm/sshsail/internal/sftpclient"
)

func (p syncPrefs) isFileServer() bool {
	return p.Kind == "SSH" || p.Kind == "SFTP" || p.Kind == "FTP"
}

func acceptsSyncHost(kind, protocol string) bool {
	return kind == protocol || kind == "SFTP" && protocol == "SSH"
}

func (p syncPrefs) validateSyncFile() error {
	if !backup.ValidRemoteFile(p.File) {
		return errors.New("请输入有效的远程文件路径")
	}
	if !acceptsSyncHost(p.Kind, p.Server.Protocol) {
		return errors.New("请选择对应协议的主机")
	}
	host := p.Server
	host.Name = host.Address
	return host.validate()
}

func (p syncPrefs) resolveFileServer(s Settings) (Profile, error) {
	host := p.Server
	if host.Name == "" {
		host.manualSync = p.Kind == "SSH" || p.Kind == "SFTP"
		host.Name = host.Address
		login, err := s.credentialProfile(host)
		if err == nil && login.User != host.User {
			return Profile{}, errors.New("共享凭据用户名已变更，请重新选择")
		}
		return login, err
	}
	i := s.hostIndex(host.Name)
	if i < 0 {
		return Profile{}, errors.New("找不到已选主机，请重新选择")
	}
	saved, err := s.credentialProfile(s.Hosts[i])
	if err != nil {
		return Profile{}, err
	}
	if !sameAccount(saved, host) {
		return Profile{}, errors.New("已选主机的连接地址或用户已变更，请重新选择")
	}
	if p.Kind == "SFTP" {
		saved.Auth, saved.Protocol, saved.Transfer = saved.authMethod(), "SFTP", ""
	}
	return saved, nil
}

type syncFileRemote interface {
	sftpclient.Remote
	Lstat(string) (fs.FileInfo, error)
	Mkdir(string) error
	RemoveDirectory(string) error
	Remove(string) error
	Rename(string, string) error
	PosixRename(string, string) error
}

type sshSyncMethod struct{}

// Ordinary connection tests and headless backups must never open a trust dialog.
func canPromptSyncTrust(ctx context.Context) bool {
	a, _ := ctx.Value(promptWorkspace{}).(*workspace)
	return a != nil && ctx.Value(sshSyncMethod{}) != nil
}

func syncFileObject(ctx context.Context, p syncPrefs, secret, method string, data []byte, previous string) (remoteBackup, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var settings Settings
	if p.Server.Name != "" || p.Server.Credential != "" {
		var err error
		settings, err = loadSettings()
		if err != nil {
			return remoteBackup{}, err
		}
	}
	host, err := p.resolveFileServer(settings)
	if err != nil {
		return remoteBackup{}, err
	}
	// The selected login has already been resolved. Do not load a different
	// login into this operation if the host is edited while it connects.
	// The service's connection mode also controls transfers through a saved host.
	if err := p.checkConnection(); err != nil {
		return remoteBackup{}, err
	}
	host.UseProxy = p.Connection != syncDirect && p.proxyURL != ""
	host.syncProxyURL, host.preferDirect = p.proxyURL, p.Connection == syncDirectFirst
	host.Credential = ""
	if host.manualSync && host.Key != "" && host.authMethod() == "key" {
		host.trialKeyPass = secret
	} else if p.Server.Name == "" && p.Server.Credential == "" && sharedAllowed(host.Protocol, host.authMethod()) {
		host.trialPassword = secret
	}
	ctx = context.WithValue(ctx, sshSyncMethod{}, method)
	client, err := connectFileTransfer(ctx, host, nil, true)
	if err != nil {
		return remoteBackup{}, err
	}
	defer client.Close()
	remote, ok := client.(syncFileRemote)
	if !ok {
		return remoteBackup{}, errors.New("此连接不支持云备份文件操作")
	}
	return syncRemoteFile(remote, p.File, method, data, previous)
}
func syncRemoteFile(remote syncFileRemote, remotePath, method string, data []byte, previous string) (remoteBackup, error) {
	home, err := remote.Getwd()
	if err != nil {
		return remoteBackup{}, err
	}
	folder := path.Dir(remotePath)
	write := method == "probe" || method == "PUT"
	if err := prepareSyncFileDirectory(remote, home, folder, write); err != nil {
		if !write && errors.Is(err, fs.ErrNotExist) {
			return remoteBackup{}, nil
		}
		return remoteBackup{}, err
	}
	file := path.Join(home, remotePath)
	switch method {
	case "probe":
		return remoteBackup{}, nil
	case "GET", "version":
		obj, err := readSyncFile(remote, file, method == "GET")
		if err == nil && obj.version == "" {
			// A server without replace support can briefly have no destination
			// while the old backup is staged for recovery.
			if _, lockErr := remote.Lstat(syncFileLock(file)); lockErr == nil {
				return remoteBackup{}, errors.New("远程备份正在写入，请稍后重试")
			} else if !errors.Is(lockErr, fs.ErrNotExist) {
				return remoteBackup{}, lockErr
			}
		}
		return obj, err
	case "PUT":
		return remoteBackup{}, writeSyncFile(remote, file, data, previous)
	}
	return remoteBackup{}, errors.New("无效的同步操作")
}

func prepareSyncFileDirectory(remote syncFileRemote, home, folder string, create bool) error {
	if folder == "." {
		return nil
	}
	dir := home
	for segment := range strings.SplitSeq(folder, "/") {
		dir = path.Join(dir, segment)
		info, err := remote.Lstat(dir)
		if create && errors.Is(err, fs.ErrNotExist) {
			mkdirErr := remote.Mkdir(dir)
			if mkdirErr == nil {
				continue
			}
			info, err = remote.Lstat(dir)
			if err != nil {
				return mkdirErr
			}
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("远程备份目录不可用")
		}
	}
	return nil
}

func readSyncFile(remote syncFileRemote, file string, download bool) (remoteBackup, error) {
	var obj remoteBackup
	info, err := remote.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return obj, nil
	}
	if err != nil {
		return obj, err
	}
	if !info.Mode().IsRegular() {
		return obj, errors.New("远程备份必须是普通文件")
	}
	if info.Size() > backup.MaxSize {
		return obj, errors.New("备份超过64MiB")
	}
	f, err := remote.Open(file)
	if err != nil {
		return obj, err
	}
	defer f.Close()
	if download {
		obj.data, err = backup.Read(f)
		if err == nil {
			obj.version = shaText(obj.data)
		}
		return obj, err
	}
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(f, backup.MaxSize+1))
	if n > backup.MaxSize {
		return obj, errors.New("备份超过64MiB")
	}
	if err == nil {
		obj.version = hex.EncodeToString(digest.Sum(nil))
	}
	return obj, err
}

func syncFileLock(file string) string {
	return path.Join(path.Dir(file), ".sshsail-sync-"+shaText([]byte(strings.ToLower(path.Base(file))))[:24]+".lock")
}

func writeSyncFile(remote syncFileRemote, file string, data []byte, previous string) (err error) {
	stage := path.Join(path.Dir(file), ".sshsail-sync-"+rand.Text()+".part")
	defer func() {
		if err != nil {
			_ = remote.Remove(stage)
		}
	}()
	if writer, ok := remote.(interface {
		WriteFile(string, io.Reader, int64) error
	}); ok {
		err = writer.WriteFile(stage, bytes.NewReader(data), int64(len(data)))
	} else if writer, ok := remote.(interface {
		OpenTransferFile(string, int) (sftpclient.TransferFile, error)
	}); ok {
		f, openErr := writer.OpenTransferFile(stage, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
		if openErr != nil {
			return openErr
		}
		_, writeErr := io.Copy(f, bytes.NewReader(data))
		err = errors.Join(writeErr, f.Close())
	} else {
		return errors.New("此连接不支持云备份文件操作")
	}
	if err != nil {
		return err
	}

	lock := syncFileLock(file)
	mkdir := remote.Mkdir
	if exclusive, ok := remote.(interface{ MkdirExclusive(string) error }); ok {
		mkdir = exclusive.MkdirExclusive
	}
	if err := mkdir(lock); err != nil {
		if _, statErr := remote.Lstat(lock); statErr == nil {
			return errors.New("远程备份正在写入，请稍后重试")
		}
		return err
	}
	defer func() {
		if unlockErr := remote.RemoveDirectory(lock); unlockErr != nil {
			err = errors.Join(err, unlockErr)
		}
	}()
	current, err := readSyncFile(remote, file, false)
	if err != nil {
		return err
	}
	if current.version != previous {
		return errors.New("远程文件已更改，请重试")
	}
	return sftpclient.CommitRemote(remote, stage, file, previous != "")
}
