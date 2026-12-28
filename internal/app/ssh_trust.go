package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	sshDataDirectory  = "ssh"
	sshTrustFilename  = "known_hosts"
	sshTrustBackupKey = "trust/known-hosts"
)

func sshTrustPath(dataDir string) string {
	return filepath.Join(dataDir, sshDataDirectory, sshTrustFilename)
}

// SyncTrustPath is local to this device and excluded from the host trust backup.
func SyncTrustPath(dataDir string) string {
	return filepath.Join(dataDir, sshDataDirectory, "sync", sshTrustFilename)
}

func (p Profile) sshTrustFile() (string, error) {
	dir, err := dataDirectory()
	if err != nil {
		return "", err
	}
	if p.manualSync {
		return SyncTrustPath(dir), nil
	}
	return sshTrustPath(dir), nil
}

func (p Profile) openSSHTrustConfig(batch bool) (dir, filename string, err error) {
	trust, err := p.sshTrustFile()
	if err != nil {
		return "", "", err
	}
	dir = filepath.Dir(trust)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", "", err
	}
	filename = "client.conf"
	config := "Host *\n" +
		"  IgnoreUnknown KnownHostsCommand\n" +
		"  UserKnownHostsFile ./" + sshTrustFilename + "\n" +
		"  GlobalKnownHostsFile none\n" +
		"  KnownHostsCommand none\n" +
		"  VerifyHostKeyDNS no\n" +
		"  NoHostAuthenticationForLocalhost no\n" +
		"  CheckHostIP no\n" +
		"  HashKnownHosts no\n" +
		"  UpdateHostKeys no\n" +
		"  ControlPath none\n"
	if batch {
		filename = "batch.conf"
		config += "  StrictHostKeyChecking yes\n  BatchMode yes\n"
	} else {
		config += "  StrictHostKeyChecking ask\n"
	}
	config += "  Include ~/.ssh/config\nHost *\n"
	if runtime.GOOS != "windows" {
		config += "  Include /etc/ssh/ssh_config\n"
	} else if os.Getenv("ProgramData") != "" {
		config += "  Include \"${ProgramData}/ssh/ssh_config\"\n"
	}
	path := filepath.Join(dir, filename)
	current, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}
	if !bytes.Equal(current, []byte(config)) {
		if err := writeAtomic(path, strings.NewReader(config)); err != nil {
			return "", "", err
		}
	}
	// OpenSSH passes -F to ProxyJump processes without shell quoting. Their
	// inherited working directory keeps the relative name safe on all platforms.
	return dir, "./" + filename, nil
}
