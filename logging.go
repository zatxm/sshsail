package main

import (
	"os"
	"path/filepath"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func openLogFile() (*os.File, error) {
	dir, err := dataDirectory()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, "sshsail.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
}

func initLogging() func() {
	file, err := openLogFile()
	var outputs []zapcore.WriteSyncer
	if file != nil {
		outputs = append(outputs, file)
	}
	if _, statErr := os.Stderr.Stat(); statErr == nil || file == nil {
		outputs = append(outputs, os.Stderr)
	}
	cfg := zap.NewProductionEncoderConfig()
	cfg.EncodeTime = zapcore.ISO8601TimeEncoder
	out := zapcore.Lock(zapcore.NewMultiWriteSyncer(outputs...))
	core := zapcore.NewCore(zapcore.NewJSONEncoder(cfg), out, zap.InfoLevel)
	logger := zap.New(zapcore.NewSamplerWithOptions(core, time.Second, 3, 0))
	restore := zap.ReplaceGlobals(logger)
	if err != nil {
		logger.Warn("无法打开日志文件", zap.Error(err))
	}
	return func() {
		restore()
		_ = logger.Sync()
		if file != nil {
			_ = file.Close()
		}
	}
}
