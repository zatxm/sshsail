package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

type zCodePrefs struct {
	Defaults                   map[string]zCodeOptions `json:",omitempty"`
	Enabled, SkipConfirmation  bool                    `json:",omitempty"`
	AutoMerge                  bool                    `json:",omitempty"`
	Directory                  string                  `json:",omitempty"`
	Parallel                   *int                    `json:",omitempty"` // nil uses the default, explicit zero means unlimited
	TokenLimit                 int                     `json:",omitempty"`
	CacheMinutes               int                     `json:",omitempty"`
	Minutes, Reports, Sessions int                     `json:",omitempty"`
	Paths                      map[string]string       `json:",omitempty"`
}

const zCodeMaxCount = 100
const zCodeMaxMinutes = int((1<<63 - 1) / time.Minute)

func (p zCodePrefs) parallel() int {
	if p.Parallel == nil || *p.Parallel < 0 || *p.Parallel > zCodeMaxCount {
		return 4
	}
	return *p.Parallel
}

func (p zCodePrefs) minutes() int {
	return min(max(p.Minutes, 0), zCodeMaxMinutes)
}

type zCodeAgent struct {
	name, program, path string
	proxyURL            string
	options             zCodeOptions
}

// Stable IDs are the command names. Never accept arguments from a saved chat.
var zCodeCLIs = []zCodeAgent{
	{name: "Codex", program: "codex"},
	{name: "Claude Code", program: "claude"},
	{name: "DeepSeek Harness", program: "dsh"},
	{name: "OpenCode", program: "opencode"},
	{name: antigravityCLI, program: "agy"},
	{name: "Pi", program: "pi"},
	{name: "Qoder CLI", program: "qodercli"},
}

func zCodeSearchDirs() []string {
	var dirs []string
	if home, err := os.UserHomeDir(); err == nil {
		for _, bin := range []string{".local/bin", ".npm-global/bin", ".bun/bin", ".opencode/bin", ".volta/bin"} {
			dirs = append(dirs, filepath.Join(home, bin))
		}
		// GUI launches often miss PATH additions made by a login shell.
		node := filepath.Join(home, ".nvm", "versions", "node")
		entries, _ := os.ReadDir(node)
		// Desktop launchers do not source nvm.sh. Prefer the user's numeric
		// default alias when resolving an otherwise missing Node runtime.
		alias, _ := os.ReadFile(filepath.Join(home, ".nvm", "alias", "default"))
		version := strings.TrimPrefix(strings.TrimSpace(string(alias)), "v")
		if version != "" {
			for _, entry := range slices.Backward(entries) {
				if entry.IsDir() && strings.HasPrefix(entry.Name()+".", "v"+version+".") {
					dirs = append(dirs, filepath.Join(node, entry.Name(), "bin"))
					break
				}
			}
		}
		for _, entry := range slices.Backward(entries) {
			if entry.IsDir() {
				dirs = append(dirs, filepath.Join(node, entry.Name(), "bin"))
			}
		}
	}
	if runtime.GOOS == "windows" {
		if v := os.Getenv("APPDATA"); v != "" {
			dirs = append(dirs, filepath.Join(v, "npm"))
		}
	} else {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin")
	}
	return dirs
}

func zCodeEnv(cmd *exec.Cmd, path string) []string {
	dirs := []string{filepath.Dir(path)}
	if inherited := os.Getenv("PATH"); inherited != "" {
		dirs = append(dirs, inherited)
	}
	if zCodeExecutable("node") == "" {
		if node := findZCodeProgram("node", zCodeSearchDirs()); node != "" && filepath.Dir(node) != dirs[0] {
			dirs = append(dirs, filepath.Dir(node))
		}
	}
	return append(cmd.Environ(), "PATH="+strings.Join(dirs, string(os.PathListSeparator)))
}

func zCodeExecutable(name string) string {
	bin, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(bin) || strings.ContainsAny(bin, "\x00\r\n") {
		return ""
	}
	if runtime.GOOS == "windows" {
		switch strings.ToLower(filepath.Ext(bin)) {
		case ".exe":
		case ".cmd", ".bat":
			if strings.ContainsAny(bin, "\"%!") {
				return ""
			}
		default:
			return ""
		}
	}
	return filepath.Clean(bin)
}

func findZCodeProgram(program string, dirs []string) string {
	if path := zCodeExecutable(program); path != "" {
		return path
	}
	for _, dir := range dirs {
		if filepath.IsAbs(dir) {
			if path := zCodeExecutable(filepath.Join(dir, program)); path != "" {
				return path
			}
		}
	}
	return ""
}

// Only a saved absolute path may make a CLI available in chat.
func (p zCodePrefs) agents() []zCodeAgent {
	agents := slices.Clone(zCodeCLIs)
	for i, agent := range agents {
		if path := p.Paths[agent.program]; filepath.IsAbs(path) {
			agents[i].path = zCodeExecutable(path)
		}
	}
	return agents
}

// Only run from the explicit Auto-detect action for the selected CLI.
func findZCodeCLI(ctx context.Context, program string) string {
	dirs := zCodeSearchDirs()
	path := findZCodeProgram(program, dirs)
	switch program {
	case "codex":
		extension := zCodeExtensionCodex()
		if path == "" {
			return extension
		}
		if extension != "" && extension != path {
			return newerCodex(ctx, path, extension)
		}
	case "qodercli":
		if path == "" {
			candidate := findZCodeProgram("qoder", dirs)
			// The desktop IDE also installs a launcher called qoder.
			if target, err := filepath.EvalSymlinks(candidate); err == nil && !strings.Contains(strings.ToLower(filepath.ToSlash(target)), "qoder-ide/") {
				return candidate
			}
		}
	}
	return path
}

type zCodeSelection struct {
	Directory string
	Programs  []string // First is the chosen lead. Remaining programs form an unordered allowlist.
}

func (s *zCodeSelection) setLead(id string) {
	s.Programs = append([]string{id}, slices.DeleteFunc(s.Programs, func(p string) bool { return p == id })...)
}

func (s zCodeSelection) workingDir() (string, error) {
	if s.Directory == "" && len(s.Programs) == 1 {
		base, err := dataDirectory()
		if err != nil || !filepath.IsAbs(base) {
			return "", errors.New("无法打开ZCode工作目录")
		}
		return filepath.Join(base, "zcode"), nil
	}
	if !filepath.IsAbs(s.Directory) {
		return "", errors.New("请选择项目目录")
	}
	return s.Directory, nil
}

type zCodeSession struct {
	overrides map[string]zCodeOptions
	skills    []zSkill
	zCodeSelection
	chatID, source, draft string
	legacySource          string
	updated               time.Time
	turns                 []chatTurn
}

type zCodeTask struct {
	approvals                     *zCodeApprovals
	directory, question, language string
	recovery                      string
	skillText                     string
	reuseSkills                   bool
	agents                        []zCodeAgent
	history, missed               []chatTurn
	timeout                       time.Duration
	showSecrets                   bool
	autoMerge                     bool
	defaultDir                    bool
	parallel, reports, sessions   int
	tokenLimit                    int
	inbox                         *zCodeInbox
	live                          *zCodeLive
}

func (p zCodePrefs) task(selection zCodeSelection, agents []zCodeAgent, overrides map[string]zCodeOptions) (zCodeTask, error) {
	task := zCodeTask{directory: selection.Directory, timeout: time.Duration(p.minutes()) * time.Minute}
	if !p.Enabled {
		return task, errors.New("请先启用ZCode")
	}
	if len(selection.Programs) == 0 {
		return task, errors.New("请至少选择一个CLI")
	}
	dir, err := selection.workingDir()
	if err != nil {
		return task, err
	}
	task.directory, task.defaultDir = dir, selection.Directory == ""
	seen := make(map[string]bool)
	for _, program := range selection.Programs {
		i := slices.IndexFunc(agents, func(v zCodeAgent) bool { return v.program == program })
		if seen[program] || i < 0 || agents[i].path == "" {
			return task, errors.New("所选CLI不可用，请重新选择")
		}
		seen[program] = true
		agent := agents[i]
		agent.options = p.options(program, overrides)
		if _, err := selectedProxy(agent.options.UseProxy, agent.proxyURL); err != nil {
			return task, err
		}
		if err := agent.validate(); err != nil {
			return task, err
		}
		if len(task.agents) > 0 {
			agent.options = agent.options.worker()
			agent.options.Permission = agent.options.Permission.capped(task.agents[0].options.Permission, agent.program)
		}
		task.agents = append(task.agents, agent)
	}
	slices.SortFunc(task.agents[1:], func(a, b zCodeAgent) int { return strings.Compare(a.program, b.program) })
	task.parallel = p.parallel()
	task.autoMerge = p.AutoMerge
	task.tokenLimit = min(max(0, p.TokenLimit), zTokenMax)
	task.reports = min(max(p.Reports, 0), zCodeMaxCount)
	task.sessions = min(max(p.Sessions, 0), zCodeMaxCount)
	task.inbox = &zCodeInbox{}
	return task, nil
}

func (t zCodeTask) source() string {
	return shaText([]byte("ZCode\x00" + filepath.Clean(t.directory)))
}

// Older chats used this team-specific key as their conversation identity.
func (t zCodeTask) nativeSource() string {
	parts := []string{"ZCode", t.directory}
	for _, agent := range t.agents {
		parts = append(parts, agent.program, agent.path)
	}
	return shaText([]byte(strings.Join(parts, "\x00")))
}

// Verify an old project's identity without launching or requiring its previous CLI.
func (z *zCodeSession) restoreProject(paths map[string]string) {
	dir, err := z.workingDir()
	t := zCodeTask{directory: dir}
	if err != nil || z.source == t.source() || len(z.Programs) == 0 {
		return
	}
	for _, id := range z.Programs {
		t.agents = append(t.agents, zCodeAgent{program: id, path: filepath.Clean(paths[id])})
	}
	slices.SortFunc(t.agents[1:], func(a, b zCodeAgent) int { return strings.Compare(a.program, b.program) })
	if z.source == t.nativeSource() {
		z.legacySource, z.source = z.source, t.source()
		for i, turn := range z.turns {
			if r := turn.ZCodeRun; r != nil && r.Lead == "" {
				record := *r
				record.Lead = z.Programs[0]
				z.turns[i].ZCodeRun = &record
			}
		}
	}
}

const zCodeOutputLimit = 2 << 20

type zCodeOutput struct {
	data     bytes.Buffer
	cancel   context.CancelFunc
	overflow bool
	limit    int
}

func (o *zCodeOutput) Write(p []byte) (int, error) {
	if o.data.Len()+len(p) > o.limit {
		o.overflow = true
		o.cancel()
		return 0, errors.New("回复过长")
	}
	return o.data.Write(p)
}

func isZCodeDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
