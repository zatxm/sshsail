package app

import (
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/filelock"
	"go.uber.org/zap"
)

type logFile struct {
	name     string
	date     time.Time
	info     os.FileInfo
	archived bool
}

// Accept only the files created by the application. The date survives
// compression, copying and changes to the filesystem modification time.
func listLogs(dir string, archives bool) ([]logFile, error) {
	st, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, errors.New("无法打开日志目录")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var logs []logFile
	for _, entry := range entries {
		name := entry.Name()
		base, gz := strings.CutSuffix(name, ".gz")
		if gz && !archives || !entry.Type().IsRegular() {
			continue
		}
		date, err := time.Parse(logLayout, base)
		if err != nil || base != date.Format(logLayout) {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() {
			logs = append(logs, logFile{name, date, info, gz})
		}
	}
	slices.Reverse(logs)
	return logs, nil
}

// Check before and after confirmation. Windows resolves the file identity
// lazily on the first call to SameFile.
func (item logFile) matches(dir string) bool {
	if item.archived || item.name != item.date.Format(logLayout) || item.info == nil {
		return false
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return false
	}
	st, err := os.Lstat(filepath.Join(dir, item.name))
	return err == nil && st.Mode().IsRegular() && os.SameFile(st, item.info)
}

// Serialize with both background archiving and the active writer. Closing the
// handle before removal ensures the next entry opens a new file on every OS.
func (w *dailyLog) remove(item logFile) error {
	if st, err := os.Lstat(w.dir); err != nil || !st.IsDir() {
		return os.ErrInvalid
	}
	lock, err := filelock.Acquire(filepath.Join(w.dir, ".cleanup.lock"), filelock.TryWrite)
	if err != nil {
		return err
	}
	defer lock.Close()
	w.mu.Lock()
	defer w.mu.Unlock()
	if !item.matches(w.dir) {
		return os.ErrInvalid
	}
	if w.file != nil && w.day == item.name {
		err = w.file.Close()
		w.file = nil
		if err != nil {
			return err
		}
	}
	return os.Remove(filepath.Join(w.dir, item.name))
}

func (l *appLogs) maintain() {
	defer close(l.done)
	var midnight <-chan time.Time
	for {
		select {
		case <-l.stop:
			return
		case <-midnight:
		case <-l.wake:
		}
		midnight = nil
		l.mu.Lock()
		p := l.prefs
		l.mu.Unlock()
		if !p.Compress && p.Days == 0 {
			continue
		}
		now := time.Now()
		y, m, d := now.Date()
		midnight = time.After(time.Until(time.Date(y, m, d+1, 0, 0, 0, 0, now.Location())))
		if err := l.clean(now, p); err != nil {
			zap.L().Warn("日志维护失败", logError(err))
		}
		if l.notify != nil {
			l.notify()
		}
	}
}

func (l *appLogs) clean(now time.Time, p logPrefs) error {
	l.writer.releaseOldFile(now)
	dir := l.writer.dir
	logs, err := listLogs(dir, true)
	if err != nil || len(logs) == 0 {
		return err
	}
	lock, err := filelock.Acquire(filepath.Join(dir, ".cleanup.lock"), filelock.TryWrite)
	if errors.Is(err, filelock.ErrBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	// Use calendar dates, so a daylight-saving transition never costs a day.
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	var first error
	for _, item := range logs {
		select {
		case <-l.stop:
			return first
		default:
		}
		l.mu.Lock()
		current := l.prefs.Days == p.Days && l.prefs.Compress == p.Compress
		l.mu.Unlock()
		if !current {
			return first
		}
		age := int(today.Sub(item.date) / (24 * time.Hour))
		path := filepath.Join(dir, item.name)
		switch {
		case p.Days > 0 && age >= p.Days:
			err = os.Remove(path)
		case p.Compress && !item.archived && age >= 7:
			err = archiveLog(path)
		default:
			continue
		}
		if first == nil && err != nil && !errors.Is(err, os.ErrNotExist) {
			first = err
		}
	}
	return first
}

func archiveLog(path string) error {
	dst := path + ".gz"
	if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
		return os.ErrExist
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".archive-*")
	if err != nil {
		src.Close()
		return err
	}
	defer os.Remove(tmp.Name())
	w, err := gzip.NewWriterLevel(tmp, gzip.BestSpeed)
	if err != nil {
		tmp.Close()
		src.Close()
		return err
	}
	_, err = io.Copy(w, src)
	if err = errors.Join(err, w.Close(), tmp.Sync(), tmp.Close(), src.Close()); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), dst); err != nil {
		return err
	}
	return os.Remove(path)
}
