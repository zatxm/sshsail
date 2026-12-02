package sftpclient

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

const localNameLimit = 255

func SafeLocalName(remote string) string { return portableComponent(path.Base(remote)) }

func reservedLocalName(name string) bool {
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "NUL", "CON", "PRN", "AUX", "CONIN$", "CONOUT$":
		return true
	}
	suffix, device := strings.CutPrefix(base, "COM")
	if !device {
		suffix, device = strings.CutPrefix(base, "LPT")
	}
	return device && utf8.RuneCountInString(suffix) == 1 && strings.Contains("0123456789¹²³", suffix)
}

func portableComponent(original string) string {
	name := strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, original)
	name = strings.TrimRight(name, ". ")
	switch {
	case name == "":
		name = "file"
	case reservedLocalName(name):
		name = "_" + name
	}
	ext := path.Ext(name)
	if ext == name {
		ext = ""
	}
	stem := strings.TrimRight(strings.TrimSuffix(name, ext), ". ")
	if len(name) <= localNameLimit && name == original && len(stem)+len(ext) == len(name) {
		return name
	}
	digest := sha256.Sum256([]byte(original))
	suffix := "~" + hex.EncodeToString(digest[:3])
	if len(ext)+len(suffix) >= localNameLimit {
		stem, ext = name, ""
	}
	room := localNameLimit - len(suffix) - len(ext)
	if len(stem) > room {
		for room > 0 && !utf8.RuneStart(stem[room]) {
			room--
		}
		stem = strings.TrimRight(stem[:room], ". ")
	}
	return stem + suffix + ext
}

func safeRemoteName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

func checkRelative(relative string) error {
	if relative == "." {
		return nil
	}
	for part := range strings.SplitSeq(relative, "/") {
		if !safeRemoteName(part) {
			return fmt.Errorf("%w: %q", ErrPathTraversal, relative)
		}
	}
	return nil
}

func joinRemoteWithin(root, relative string) (string, error) {
	if err := checkRelative(relative); err != nil {
		return "", err
	}
	return path.Join(root, relative), nil
}

func joinLocalWithin(root, relative string) (string, error) {
	return joinLocalWithinFor(root, relative, runtime.GOOS == "windows")
}

func localRelativePath(relative string, windows bool) string {
	if !windows || relative == "." {
		return filepath.FromSlash(relative)
	}
	// A backslash inside an SFTP component is data, even on a Windows client.
	parts := strings.Split(relative, "/")
	for i, part := range parts {
		parts[i] = portableComponent(part)
	}
	return filepath.Join(parts...)
}

func joinLocalWithinFor(root, relative string, windows bool) (string, error) {
	if err := checkRelative(relative); err != nil {
		return "", err
	}
	return filepath.Join(root, localRelativePath(relative, windows)), nil
}

func pathDepth(relative string) int {
	if relative == "." || relative == "" {
		return 0
	}
	return 1 + strings.Count(relative, "/")
}
