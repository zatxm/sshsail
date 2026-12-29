package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zatxm/sshsail/internal/sshconn"
)

const jobOutputLimit = 256 << 10
const jobRetention = 10 * time.Minute

// Only the command approved in the desktop window reaches run.
type jobTarget struct {
	session, host, hostID, dir string
	run                        func(context.Context, string, io.Writer) (int, error)
}

func (a *workspace) actionTab(id string) *tab {
	for _, t := range a.tabs {
		if id != "" && t.mcpID == id && t.term != nil && t.term.link != nil && !t.term.ended &&
			(t.profile == nil || t.profile.Protocol == "SSH" && slices.Contains(a.cfg.MCP.Hosts, mcpHostID(*t.profile))) {
			return t
		}
	}
	return nil
}
func jobHostLabel(p Profile) string {
	addr := p.Address
	if p.User != "" {
		addr = p.User + "@" + addr
	}
	return fmt.Sprintf("%s · %s:%d", p.Name, addr, p.Port)
}
func (a *workspace) jobTarget(t *tab) (jobTarget, bool) {
	if t == nil || t.term == nil {
		return jobTarget{}, false
	}
	j := jobTarget{session: t.mcpID}
	if t.profile == nil {
		if !a.cfg.MCP.LocalJobs {
			return j, false
		}
		j.host = a.tr("本地终端")
		dir := t.term.localDir
		if dir == "~" || strings.HasPrefix(dir, "~/") {
			home, e := os.UserHomeDir()
			if e != nil {
				return j, false
			}
			dir = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(dir, "~"), "/"))
		}
		if !filepath.IsAbs(dir) {
			dir, _ = os.Getwd()
		}
		if !filepath.IsAbs(dir) {
			return j, false
		}
		j.dir = dir
		j.run = func(ctx context.Context, command string, w io.Writer) (int, error) {
			program, err := shell()
			if err != nil {
				return -1, err
			}
			args := []string{"-c", command}
			if runtime.GOOS == "windows" {
				// Existing MCP jobs may use PowerShell syntax independently of the terminal.
				args = []string{"/d", "/s", "/c", command}
				for _, name := range []string{"pwsh.exe", "powershell.exe"} {
					if path, err := exec.LookPath(name); err == nil {
						program, args = path, []string{"-NoProfile", "-NonInteractive", "-Command", command}
						break
					}
				}
			}
			cmd := exec.Command(program, args...)
			cmd.Dir = dir
			return runJobProcess(ctx, cmd, w)
		}
		return j, true
	}
	if !a.cfg.MCP.RemoteJobs || t.profile.Protocol != "SSH" || !slices.Contains(a.cfg.MCP.Hosts, mcpHostID(*t.profile)) {
		return j, false
	}
	p := *t.profile
	j.hostID = mcpHostID(p)
	j.host = jobHostLabel(p)
	if cwd, ok := t.term.screen.WorkingDirectory(); ok && path.IsAbs(cwd.Path) {
		j.dir = cwd.Path
	}
	wrap := func(command string) string {
		if j.dir != "" {
			return "cd " + shellQuote(j.dir) + " && ( " + command + "\n)"
		}
		return command
	}
	if client, ok := t.term.link.(nativeShell); ok {
		j.run = func(ctx context.Context, command string, w io.Writer) (int, error) {
			r, e := client.conn.ExecStream(ctx, wrap(command), w)
			return r.ExitCode, e
		}
	} else {
		j.run = func(ctx context.Context, command string, w io.Writer) (int, error) {
			args, dir, err := connectionArgs(p, true)
			if err != nil {
				return -1, err
			}
			cmd := exec.Command("ssh", append(args, "-T", "--", p.Address, wrap(command))...)
			cmd.Dir = dir
			return runJobProcess(ctx, cmd, w)
		}
	}
	return j, true
}

func runJobProcess(ctx context.Context, cmd *exec.Cmd, w io.Writer) (int, error) {
	cmd.Stdout, cmd.Stderr = w, w
	err := sshconn.RunProcessTree(ctx, cmd)
	var ex *exec.ExitError
	if errors.As(err, &ex) && ex.ExitCode() >= 0 {
		return ex.ExitCode(), nil
	}
	if err != nil {
		return -1, err
	}
	return 0, nil
}

type terminalJob struct {
	id, session, hostID, command string
	cancel                       context.CancelFunc
	mu                           sync.Mutex
	data                         []byte
	head                         int
	offset                       int64
	state                        string
	exit                         *int
	ended                        time.Time
	diagnostic                   string
}

func (j *terminalJob) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	n := len(p)
	if n >= jobOutputLimit {
		j.offset += int64(len(j.data) + n - jobOutputLimit)
		j.head = 0
		j.data = append(j.data[:0], p[n-jobOutputLimit:]...)
	} else {
		grow := min(n, jobOutputLimit-len(j.data))
		j.data = append(j.data, p[:grow]...)
		remain := p[grow:]
		if len(remain) > 0 {
			first := copy(j.data[j.head:], remain)
			copy(j.data, remain[first:])
			j.head = (j.head + len(remain)) % jobOutputLimit
			j.offset += int64(len(remain))
		}
	}
	return n, nil
}

// chunk copies a logical range from the ring while the caller holds mu.
func (j *terminalJob) chunk(start, n int) []byte {
	if n == 0 {
		return nil
	}
	i := (j.head + start) % len(j.data)
	first := min(n, len(j.data)-i)
	out := make([]byte, n)
	copy(out, j.data[i:i+first])
	copy(out[first:], j.data[:n-first])
	return out
}
func (j *terminalJob) stop() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.state == "running" {
		j.state = "stopping"
		j.cancel()
	}
}
func (j *terminalJob) poll(offset int64, limit int) (map[string]any, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	end := j.offset + int64(len(j.data))
	if offset < 0 || offset > end || limit < 4 || limit > 65536 {
		return nil, errors.New("Invalid output range")
	}
	start := int(max(offset, j.offset) - j.offset)
	page := j.chunk(start, min(len(j.data)-start, limit+utf8.UTFMax))
	skip := 0
	for skip < len(page) && skip < utf8.UTFMax-1 && page[skip]&0xc0 == 0x80 {
		skip++
	}
	stop := skip
	for stop < len(page) && stop-skip < limit {
		if !j.ended.IsZero() || utf8.FullRune(page[stop:]) {
			_, n := utf8.DecodeRune(page[stop:])
			if stop+n-skip > limit {
				break
			}
			stop += n
		} else {
			break
		}
	}
	return map[string]any{"job_id": j.id, "state": j.state, "exit_code": j.exit, "output": string(bytes.ToValidUTF8(page[skip:stop], []byte("�"))), "next_offset": j.offset + int64(start+stop), "skipped_bytes": j.offset + int64(start+skip) - offset, "error": j.diagnostic}, nil
}

func (m *mcpService) pruneJobs() {
	for id, j := range m.jobs {
		j.mu.Lock()
		expired := !j.ended.IsZero() && time.Since(j.ended) >= jobRetention
		j.mu.Unlock()
		if expired {
			delete(m.jobs, id)
		}
	}
}
func (m *mcpService) startJob(parent context.Context, target jobTarget, command string) (*terminalJob, error) {
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	m.pruneJobs()
	if len(m.jobs) >= 64 {
		return nil, errors.New("后台任务记录已满")
	}
	for _, j := range m.jobs {
		j.mu.Lock()
		busy := j.session == target.session && j.ended.IsZero()
		j.mu.Unlock()
		if busy {
			return nil, errors.New("此会话已有后台任务")
		}
	}
	ctx, cancel := context.WithCancel(parent)
	j := &terminalJob{id: rand.Text(), session: target.session, hostID: target.hostID, command: command, cancel: cancel, state: "running"}
	if m.jobs == nil {
		m.jobs = make(map[string]*terminalJob)
	}
	m.jobs[j.id] = j
	go func() {
		code, err := target.run(ctx, command, j)
		j.mu.Lock()
		switch {
		case j.state == "stopping":
			j.state = "cancelled"
		case ctx.Err() != nil:
			j.state = "disconnected"
		case err != nil:
			j.state = "failed"
			j.diagnostic = err.Error()
		default:
			j.state = "completed"
			j.exit = &code
		}
		j.ended = time.Now()
		j.mu.Unlock()
		cancel()
	}()
	return j, nil
}

func (j *terminalJob) shared(p mcpPrefs) bool {
	if j.hostID == "" {
		return p.LocalJobs
	}
	return p.RemoteJobs && slices.Contains(p.Hosts, j.hostID)
}
