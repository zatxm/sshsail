package main

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestPortableUpdateReplacesOnlyTheVerifiedExecutable(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "sshsail-linux-amd64.tar.gz")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	tarWriter := tar.NewWriter(gz)
	binary := []byte("#!/bin/sh\nprintf '%s\\n' 'SshSail 26.1202.235959'\n")
	for name, content := range map[string][]byte{
		"sshsail-linux-amd64/bin/sshsail": binary,
		"sshsail-linux-amd64/install.sh":  []byte("#!/bin/sh\nexit 1\n"),
	} {
		if err := tarWriter.WriteHeader(&tar.Header{Name: name, Mode: 0755, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarWriter.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	for _, closer := range []interface{ Close() error }{tarWriter, gz, file} {
		if err := closer.Close(); err != nil {
			t.Fatal(err)
		}
	}
	executable := filepath.Join(dir, "sshsail")
	const original = "previous SshSail executable"
	if err := os.WriteFile(executable, []byte(original), 0755); err != nil {
		t.Fatal(err)
	}
	if err := updatePortableExecutable(archive, executable, "26.1202.235958"); err == nil {
		t.Fatal("mismatched version was installed")
	}
	if previous, err := os.ReadFile(executable); err != nil || string(previous) != original {
		t.Fatalf("failed update changed executable: %q, %v", previous, err)
	}
	if err := updatePortableExecutable(archive, executable, "26.1202.235959"); err != nil {
		t.Fatal(err)
	}
	if err := verifyUpdatedExecutable(executable, "26.1202.235959"); err != nil {
		t.Fatal(err)
	}
}

func TestDebUpdateUsesPackageManagerWithNoRemovals(t *testing.T) {
	const path = "/tmp/sshsail-update/sshsail_26.1202.235959_amd64.deb"
	program, args := linuxUpdateInstaller(path)
	if program != "/usr/bin/apt-get" || len(args) != 4 || args[1] != "--no-remove" || args[3] != path {
		t.Fatalf("unexpected installer command %s %v", program, args)
	}
}
