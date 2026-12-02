package term

import (
	"net/url"
	"strings"
)

const maxCwd = 2048

// Cwd is the host and absolute path supplied by a terminal application.
type Cwd struct{ Host, Path string }

func (t *Terminal) SetCwdChange(fn func(Cwd))        { t.cwdFn = fn }
func (t *Terminal) SetCwdReport(fn func(Cwd))        { t.cwdReportFn = fn }
func (t *Terminal) SetPromptStart(fn func())         { t.promptStartFn = fn }
func (t *Terminal) SetPromptReady(fn func())         { t.promptReadyFn = fn }
func (t *Terminal) SetCommandStart(fn func())        { t.commandStartFn = fn }
func (t *Terminal) SetCommandFinished(fn func(int))  { t.commandFinishedFn = fn }
func (t *Terminal) SetHomeDirectory(fn func(string)) { t.homeDirectoryFn = fn }

func (t *Terminal) SetPromptToken(value string) {
	if t.promptToken != value {
		t.cwd = Cwd{}
		t.promptToken = value
	}
}
func (t *Terminal) WorkingDirectory() (Cwd, bool) { return t.cwd, t.cwd.Path != "" }

func (t *Terminal) reportCwd(cwd Cwd) {
	previous := t.cwd
	t.cwd = cwd
	if t.cwdReportFn != nil {
		t.cwdReportFn(cwd)
	}
	if cwd != previous && t.cwdFn != nil {
		t.cwdFn(cwd)
	}
}
func parseCwd(value string) (Cwd, bool) {
	if len(value) > maxCwd*3 || !strings.HasPrefix(value, "file://") {
		return Cwd{}, false
	}
	u, err := url.Parse(value)
	if err != nil || !strings.HasPrefix(u.Path, "/") || !validReportedPath(u.Path) {
		return Cwd{}, false
	}
	return Cwd{Host: u.Hostname(), Path: u.Path}, true
}
func validReportedPath(path string) bool {
	return len(path) > 0 && len(path) <= maxCwd && strings.IndexFunc(path, func(r rune) bool { return r < 32 || r == 127 }) < 0
}
func (t *Terminal) oscWindowsDirectory(path string) {
	if len(path) >= 2 && path[0] == '"' && path[len(path)-1] == '"' {
		path = path[1 : len(path)-1]
	}
	if !validReportedPath(path) {
		return
	}
	if strings.HasPrefix(path, "\x5c\x5c") && len(path) > 2 {
		t.reportCwd(Cwd{Path: path})
		return
	}
	if len(path) < 3 || path[1] != ':' || (path[2] != '\\' && path[2] != '/') {
		return
	}
	drive := path[0] | 0x20
	if drive >= 'a' && drive <= 'z' {
		t.reportCwd(Cwd{Path: path})
	}
}
func (t *Terminal) shellMetadata(command, value string) {
	token, body, ok := strings.Cut(value, ";")
	if !ok || t.promptToken == "" || token != t.promptToken {
		return
	}
	switch command {
	case "sshsail-home":
		if t.homeDirectoryFn == nil || len(body) > maxCwd*3 {
			return
		}
		path, err := url.PathUnescape(body)
		if err == nil && validReportedPath(path) {
			t.homeDirectoryFn(path)
		}
	case "sshsail-input":
		t.inputEnvironmentReport(body)
	}
}
