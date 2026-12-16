//go:build linux || darwin

package app

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func initCredentialStore(string) {}

func selectedDataDirectory(base string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", nil
	}
	b, err := os.ReadFile(filepath.Join(base, ".data-dir"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

func saveDataDirectory(base, dir string) error {
	return writeAtomic(filepath.Join(base, ".data-dir"), strings.NewReader(dir))
}
