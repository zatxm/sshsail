package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/zatxm/sshsail/internal/httpclient"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type logPrefs struct {
	Level    string `json:",omitempty"`
	Compress bool   `json:",omitempty"`
	Days     int    `json:",omitempty"`
}

var logLevels = []string{"debug", "info", "warn", "error"}
var retentionDays = []int{0, 1, 3, 7, 15, 30}

func (p logPrefs) normalized() logPrefs {
	if !slices.Contains(logLevels, p.Level) {
		p.Level = "info"
	}
	if !slices.Contains(retentionDays, p.Days) {
		p.Days = 0
	}
	return p
}

// Do not include request URLs or credentials embedded in error messages.
func logError(err error) zap.Field {
	return zap.String("error", redactSensitive(httpclient.RedactError(err).Error()))
}

const (
	logsFolder = "logs"
	logLayout  = "sshsail-2006-01-02.log"
)

type dailyLog struct {
	mu     sync.Mutex
	closed bool
	dir    string
	file   *os.File
	day    string
}

func (w *dailyLog) Write(b []byte) (int, error) { return w.writeAt(time.Now(), b) }
func (w *dailyLog) writeAt(now time.Time, b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	name := now.Format(logLayout)
	if w.file == nil || w.day != name {
		path := filepath.Join(w.dir, name)
		if st, err := os.Lstat(w.dir); err != nil || !st.IsDir() {
			return 0, errors.New("无法打开日志目录")
		}
		if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
			return 0, os.ErrInvalid
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return 0, err
		}
		if w.file != nil {
			_ = w.file.Close()
		}
		w.file, w.day = f, name
	}
	return w.file.Write(b)
}

// An idle process must not keep yesterday's log locked on Windows.
func (w *dailyLog) releaseOldFile(now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil && w.day != now.Format(logLayout) {
		_ = w.file.Close()
		w.file = nil
	}
}

func (w *dailyLog) Sync() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	return w.file.Sync()
}

type appLogs struct {
	writer  dailyLog
	level   zap.AtomicLevel
	mu      sync.Mutex
	prefs   logPrefs
	wake    chan struct{}
	stop    chan struct{}
	done    chan struct{}
	restore func()
	notify  func()
}

func initLogging(base string) *appLogs {
	dir := filepath.Join(base, logsFolder)
	err := os.MkdirAll(dir, 0700)
	l := &appLogs{
		writer: dailyLog{dir: dir}, level: zap.NewAtomicLevel(),
		wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}),
	}
	outputs := []zapcore.WriteSyncer{&l.writer}
	if _, statErr := os.Stderr.Stat(); statErr == nil {
		outputs = append(outputs, os.Stderr)
	}
	cfg := zap.NewProductionEncoderConfig()
	cfg.EncodeTime = zapcore.ISO8601TimeEncoder
	out := zapcore.NewMultiWriteSyncer(outputs...)
	// Sample bursts, but keep reporting sustained failures and never drop errors.
	normal := zapcore.NewCore(zapcore.NewJSONEncoder(cfg), out, zap.LevelEnablerFunc(func(v zapcore.Level) bool { return v < zap.ErrorLevel && l.level.Enabled(v) }))
	failures := zapcore.NewCore(zapcore.NewJSONEncoder(cfg), out, zap.LevelEnablerFunc(func(v zapcore.Level) bool { return v >= zap.ErrorLevel }))
	logger := zap.New(zapcore.NewTee(zapcore.NewSamplerWithOptions(normal, time.Second, 3, 100), failures))
	l.restore = zap.ReplaceGlobals(logger)
	if err != nil {
		logger.Warn("准备日志目录失败", logError(err))
	}
	go l.maintain()
	return l
}

func (l *appLogs) configure(p logPrefs) {
	p = p.normalized()
	level, _ := zapcore.ParseLevel(p.Level)
	l.level.SetLevel(level)
	l.mu.Lock()
	changed := l.prefs.Days != p.Days || l.prefs.Compress != p.Compress
	l.prefs = p
	l.mu.Unlock()
	if changed {
		select {
		case l.wake <- struct{}{}:
		default:
		}
	}
}

func (l *appLogs) close() {
	close(l.stop)
	<-l.done
	logger := zap.L()
	l.restore()
	_ = logger.Sync()
	l.writer.mu.Lock()
	defer l.writer.mu.Unlock()
	l.writer.closed = true
	if l.writer.file != nil {
		_ = l.writer.file.Close()
	}
}
