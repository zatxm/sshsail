package main

import (
	"errors"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

type consoleProcess struct {
	id   uint32
	name string
}

func consoleChildren() (map[uint32][]consoleProcess, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	children := make(map[uint32][]consoleProcess)
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		name := windows.UTF16ToString(entry.ExeFile[:])
		if entry.ProcessID != entry.ParentProcessID && !strings.EqualFold(name, "conhost.exe") && !strings.EqualFold(name, "openconsole.exe") {
			children[entry.ParentProcessID] = append(children[entry.ParentProcessID], consoleProcess{entry.ProcessID, name})
		}
	}
	if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		err = nil
	}
	return children, err
}

func processStarted(pid uint32) (uint64, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	var born, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &born, &exited, &kernel, &user) != nil {
		return 0, false
	}
	return uint64(born.HighDateTime)<<32 | uint64(born.LowDateTime), exited.HighDateTime != 0 || exited.LowDateTime != 0
}

func windowsForeground(shell uint32, created uint64) ([]string, bool) {
	if born, exited := processStarted(shell); created == 0 || born != created || exited {
		return nil, false
	}
	children, err := consoleChildren()
	if err != nil {
		return nil, false
	}
	active := consoleProcess{id: shell}
	for range 16 {
		var choice consoleProcess
		var newest uint64
		for _, child := range children[active.id] {
			born, exited := processStarted(child.id)
			if exited || born != 0 && born < created {
				continue
			}
			if choice.id == 0 || born > newest {
				choice, newest = child, born
			}
		}
		if choice.id == 0 {
			break
		}
		delete(children, active.id)
		active, created = choice, newest
		switch strings.ToLower(active.name) {
		case "cmd.exe", "powershell.exe", "pwsh.exe", "bash.exe", "sh.exe", "zsh.exe", "fish.exe", "nu.exe":
			continue
		}
		break
	}
	if active.id == shell {
		return nil, false
	}
	if argv := consoleArguments(active.id); len(argv) > 0 {
		return argv, true
	}
	return []string{active.name}, true
}

func consoleArguments(pid uint32) []string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(h)
	// Query into aligned storage. A Windows command line has at most 32767 UTF-16 code units.
	for size := uint32(512); size <= 1<<17; {
		buf := make([]uintptr, (uintptr(size)+unsafe.Sizeof(uintptr(0))-1)/unsafe.Sizeof(uintptr(0)))
		ptr := unsafe.Pointer(&buf[0])
		var needed uint32
		err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, ptr, size, &needed)
		if err != nil {
			if needed <= size {
				return nil
			}
			size = needed
			continue
		}
		data := (*windows.NTUnicodeString)(ptr)
		start, base := uintptr(unsafe.Pointer(data.Buffer)), uintptr(ptr)
		if start < base || start-base > uintptr(size) || uintptr(data.Length) > uintptr(size)-(start-base) || data.Length%2 != 0 {
			return nil
		}
		line := windows.UTF16ToString(unsafe.Slice(data.Buffer, int(data.Length)/2))
		runtime.KeepAlive(buf)
		if line == "" {
			return nil
		}
		args, _ := windows.DecomposeCommandLine(line)
		return args
	}
	return nil
}
