package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.uber.org/zap"
)

const scriptsDirectory = "scripts"

func scriptFilename(command string) string {
	return shaText([]byte(command)) + ".sh"
}

func managedScriptFilename(name string) bool {
	id, ok := strings.CutSuffix(name, ".sh")
	if !ok || len(id) != sha256.Size*2 {
		return false
	}
	var digest [sha256.Size]byte
	_, err := hex.Decode(digest[:], []byte(id))
	return err == nil && strings.ToLower(id) == id
}

func loadSnippetScripts(dir string, snippets []snippet) error {
	var loaded map[string]string
	for i := range snippets {
		entry := &snippets[i]
		name := entry.ScriptFile
		if name == "" {
			continue
		}
		if !entry.ShellScript || entry.Command != "" || !managedScriptFilename(name) {
			return fmt.Errorf("指令集脚本引用无效：%s", entry.Name)
		}
		command, ok := loaded[name]
		if !ok {
			path := filepath.Join(dir, scriptsDirectory, name)
			info, err := os.Lstat(path)
			if err != nil {
				return fmt.Errorf("读取指令集脚本 %s：%w", entry.Name, err)
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("指令集脚本文件无效：%s", entry.Name)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("读取指令集脚本 %s：%w", entry.Name, err)
			}
			if shaText(raw)+".sh" != name {
				return fmt.Errorf("指令集脚本文件已更改：%s", entry.Name)
			}
			command = string(raw)
			if loaded == nil {
				loaded = make(map[string]string)
			}
			loaded[name] = command
		}
		entry.Command, entry.ScriptFile = command, ""
	}
	return nil
}

// Install script files before publishing settings. Readers and pruning share
// the library lock, so both generations of settings can resolve their files.
func commitSettings(dir string, s Settings) error {
	s.Snippets = slices.Clone(s.Snippets)
	scripts := filepath.Join(dir, scriptsDirectory)
	var needed map[string]bool
	var created []string
	committed := false
	defer func() {
		if !committed {
			for _, path := range created {
				_ = os.Remove(path)
			}
		}
	}()
	for i := range s.Snippets {
		entry := &s.Snippets[i]
		if !entry.ShellScript {
			continue
		}
		if needed == nil {
			if err := os.MkdirAll(scripts, 0700); err != nil {
				return err
			}
			needed = make(map[string]bool)
		}
		name := scriptFilename(entry.Command)
		if !needed[name] {
			file := filepath.Join(scripts, name)
			info, err := os.Lstat(file)
			switch {
			case errors.Is(err, os.ErrNotExist):
				if err = writeAtomic(file, strings.NewReader(entry.Command)); err != nil {
					return fmt.Errorf("保存指令集脚本 %s：%w", entry.Name, err)
				}
				created = append(created, file)
			case err != nil:
				return fmt.Errorf("检查指令集脚本 %s：%w", entry.Name, err)
			case !info.Mode().IsRegular():
				return fmt.Errorf("指令集脚本文件无效：%s", entry.Name)
			}
			needed[name] = true
		}
		entry.Command, entry.ScriptFile = "", name
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err = writeAtomic(filepath.Join(dir, "settings.json"), bytes.NewReader(data)); err != nil {
		return err
	}
	committed = true
	pruneSnippetScripts(scripts, needed)
	return nil
}

func pruneSnippetScripts(dir string, needed map[string]bool) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		zap.L().Warn("读取指令集脚本目录失败", zap.Error(err))
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !needed[name] && entry.Type().IsRegular() && managedScriptFilename(name) {
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				zap.L().Warn("清理指令集脚本失败", zap.Error(err))
			}
		}
	}
}
