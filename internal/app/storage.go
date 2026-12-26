package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/filelock"
)

func defaultDataDirectory() (string, error) {
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".sshsail"), err
}

// Set once at startup, before any workers start. Hot paths need no registry or file reads.
var runningDataDir string

// Windows portable builds are linked with this setting. An adjacent folder
// alone does not change the storage location of an installed copy.
var portableBuild string

func portableDataDirectory(executable string) string {
	return filepath.Join(filepath.Dir(executable), "user-data")
}

func dataDirectory() (string, error) {
	if runningDataDir != "" {
		return runningDataDir, nil
	}
	return defaultDataDirectory()
}

func configuredDataDirectory() (string, error) {
	if portableBuild == "1" {
		executable, err := os.Executable()
		if err != nil {
			return "", err
		}
		return portableDataDirectory(executable), nil
	}
	base, err := defaultDataDirectory()
	if err != nil {
		return "", err
	}
	dir, err := selectedDataDirectory(base)
	if err != nil || dir == "" {
		return base, err
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("用户数据目录需要绝对路径：%s", dir)
	}
	return filepath.Clean(dir), nil
}

// Running instances share the location lock. An installer changes the selection
// only after the last instance exits and the destination is ready to use.
func prepareStorage(selection string) (*filelock.Lease, error) {
	if portableBuild == "1" {
		if selection != "" {
			return nil, errors.New("免安装版使用程序旁的user-data目录")
		}
		dir, err := configuredDataDirectory()
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		return filelock.Acquire(filepath.Join(dir, ".location.lock"), filelock.Read)
	}
	base, err := defaultDataDirectory()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, err
	}
	mode := filelock.Read
	if selection != "" {
		if !filepath.IsAbs(selection) {
			return nil, errors.New("请选择绝对路径")
		}
		mode = filelock.TryWrite
	}
	lock, err := filelock.Acquire(filepath.Join(base, ".location.lock"), mode)
	if errors.Is(err, filelock.ErrBusy) {
		return nil, errors.New("请先关闭正在运行的SshSail，再更改目录")
	}
	if err != nil {
		return nil, err
	}
	current, err := configuredDataDirectory()
	if err == nil {
		target := current
		if selection != "" {
			target = filepath.Clean(selection)
		}
		err = initializeDirectory(target, current)
		if err == nil && selection != "" {
			probe, probeErr := os.CreateTemp(target, ".write-test-*")
			if probeErr != nil {
				err = probeErr
			} else if err = errors.Join(probe.Close(), os.Remove(probe.Name())); err == nil {
				err = saveDataDirectory(base, target)
			}
		}
	}
	if err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

// Copy once, including across filesystems. Existing destinations take priority.
// Leave the source intact so both interrupted migrations and downgrades are safe.
func initializeDirectory(dir, previous string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	marker := filepath.Join(dir, ".migrated-v1")
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lock, err := filelock.Acquire(filepath.Join(dir, ".migration.lock"), filelock.Write)
	if err != nil {
		return err
	}
	defer lock.Close()
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if dir != previous {
		if err := importData(previous, dir); err != nil {
			return err
		}
	}
	// A previously initialized store is authoritative, including deliberate deletions.
	if _, err := os.Stat(filepath.Join(previous, ".migrated-v1")); errors.Is(err, os.ErrNotExist) {
		cfg, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		old := filepath.Join(cfg, "sshsail")
		if _, err := os.Stat(old); runtime.GOOS == "linux" && errors.Is(err, os.ErrNotExist) {
			old = filepath.Join(cfg, "termsail")
		}
		if err := importData(old, dir); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	return os.WriteFile(marker, nil, 0600)
}

func importData(src, dst string) error {
	for _, name := range []string{"settings.json", notebookIndex, "app-lock.json", "session-history.json", "assistant-chats.json"} {
		if err := importFile(filepath.Join(src, name), filepath.Join(dst, name)); err != nil {
			return err
		}
	}
	trust := sshTrustPath(src)
	if _, err := os.Stat(trust); err == nil {
		target := sshTrustPath(dst)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		if err := importFile(trust, target); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, name := range []string{"keys", "identities", notebookPages, notebookImages, notebookFiles, scriptsDirectory, logsFolder} {
		source := filepath.Join(src, name)
		entries, err := os.ReadDir(source)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		dest := filepath.Join(dst, name)
		if err := os.MkdirAll(dest, 0700); err != nil {
			return err
		}
		for _, entry := range entries {
			if name == logsFolder {
				base := strings.TrimSuffix(entry.Name(), ".gz")
				if _, err := time.Parse(logLayout, base); err != nil || !entry.Type().IsRegular() {
					continue
				}
			}
			if !entry.IsDir() {
				if err := importFile(filepath.Join(source, entry.Name()), filepath.Join(dest, entry.Name())); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func importFile(src, dst string) error {
	stat, err := os.Stat(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !stat.Mode().IsRegular() {
		return fmt.Errorf("无法导入非常规文件：%s", src)
	}
	if existing, err := os.Stat(dst); err == nil {
		if !existing.Mode().IsRegular() {
			return fmt.Errorf("目标路径已有其他类型的文件：%s", dst)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	return writeAtomic(dst, f)
}

// Size is a hint. Keep the extra byte for the caller's limit check even if
// the file grows between Stat and Read.
func readSized(r io.Reader, size, limit int64) ([]byte, error) {
	src := io.LimitReader(r, limit+1)
	if size <= 0 || size > limit {
		return io.ReadAll(src)
	}
	var buf bytes.Buffer
	buf.Grow(int(size) + bytes.MinRead)
	_, err := buf.ReadFrom(src)
	return buf.Bytes(), err
}

func readLocalFile(path string, limit int64, tooLarge error) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var size int64
	if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
		size = info.Size()
		if size > limit {
			return nil, tooLarge
		}
	}
	data, err := readSized(f, size, limit)
	if int64(len(data)) > limit {
		return nil, tooLarge
	}
	return data, err
}

func writeAtomic(path string, src io.Reader) error {
	return writeAtomicMode(path, src, 0600)
}

func writeAtomicMode(path string, src io.Reader, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".import-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if mode != 0600 {
		err = f.Chmod(mode)
	}
	if err == nil {
		_, err = io.Copy(f, src)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
