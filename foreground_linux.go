package main

import (
	"os"
	"strconv"
	"strings"
)

func procFile(pid int, file string) string {
	return "/proc/" + strconv.Itoa(pid) + "/" + file
}

func processArgs(pid int) ([]string, bool) {
	raw, err := os.ReadFile(procFile(pid, "cmdline"))
	if err == nil && len(raw) > 0 {
		args := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
		if args[0] != "" {
			return args, true
		}
	}
	raw, err = os.ReadFile(procFile(pid, "comm"))
	name := strings.TrimSuffix(string(raw), "\n")
	if err != nil || name == "" {
		return nil, false
	}
	return []string{name}, true
}

func processDirectory(pid int) string {
	cwd, _ := os.Readlink(procFile(pid, "cwd"))
	return cwd
}

func isPrivilegedSudo(pid int) bool {
	status, err := os.ReadFile(procFile(pid, "status"))
	if err != nil {
		return false
	}
	name, root := false, false
	for line := range strings.SplitSeq(string(status), "\n") {
		switch {
		case strings.HasPrefix(line, "Name:"):
			value := strings.TrimSpace(strings.TrimPrefix(line, "Name:"))
			name = value == "sudo" || value == "sudo-rs"
		case strings.HasPrefix(line, "Uid:"):
			uids := strings.Fields(strings.TrimPrefix(line, "Uid:"))
			root = len(uids) >= 2 && uids[1] == "0"
		}
	}
	return name && root
}
