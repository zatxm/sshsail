package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// One private stdin/stdout conversation per step. Discovery never sends a
// prompt and runs outside the selected project.
type zCodeWire struct {
	ctx                context.Context
	agent              zCodeAgent
	dir                string
	approvals          *zCodeApprovals
	session            int
	probe              *zCodeCatalog
	live               *zCodeLive
	resume             string
	delta              string
	native             zNativeThread
	promptBytes        int
	meter, lastMessage zCodeUsage
	messages           map[string]zCodeUsage
	piWindow           int64
	cacheUntil         int64
	replaying          bool
	submitted          bool
	replayUser         strings.Builder
	in                 *json.Encoder
	out                *bufio.Scanner
	seq                int
	pendingEdit        zObj
	answer             strings.Builder
}
type zObj = map[string]any

func zMap(v any) zObj              { m, _ := v.(zObj); return m }
func zList(v any) []any            { l, _ := v.([]any); return l }
func zStr(m zObj, k string) string { s, _ := m[k].(string); return s }
func zChild(m zObj, k string) zObj { return zMap(m[k]) }

var errZCLI = errors.New("CLI执行失败，请检查登录状态、权限和默认模型")
var errZLong = errors.New("回复过长")
var errZLogin = errors.New("请先在终端登录此CLI，再重试")
var errZModels = errors.New("CLI未返回可用模型，请检查登录状态和模型配置")
var errZEmpty = errors.New("服务未返回文本")

func (a zCodeAgent) catalog(ctx context.Context) (zCodeCatalog, error) {
	var c zCodeCatalog
	dir, err := os.MkdirTemp("", "sshsail-models-*")
	if err != nil {
		return c, errZCLI
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	a.options.Permission = zAsk
	a.options.Effort = ""
	s := zCodeWire{ctx: ctx, agent: a, dir: dir, probe: &c}
	err = s.run("")
	if err == nil && len(c.models) == 0 {
		err = errZModels
	}
	return c, err
}

type zNativeThread struct {
	id, dir    string
	codexTotal zCodeUsage
	compact    bool
	bytes      int
}

func (a zCodeAgent) executeTurn(ctx context.Context, dir string, turn zCodePrompt, approvals *zCodeApprovals, session int, live *zCodeLive) (string, error) {
	s := zCodeWire{ctx: ctx, agent: a, dir: dir, approvals: approvals, session: session, live: live, delta: turn.delta}
	if live != nil {
		live.mu.Lock()
		if session == 0 {
			live.preview.Reset()
			if live.persist {
				s.resume, live.resume = live.resume, ""
				s.native.codexTotal = live.record.CodexTotal
				s.native.compact = live.record.Compact
				s.native.bytes = live.record.Bytes
			}
		}
		if prev, ok := live.threads[session]; live.persist && ok && prev.dir == dir {
			s.resume, s.native = prev.id, prev
		}
		live.mu.Unlock()
	}
	if s.resume != "" && (s.native.compact || s.native.bytes >= 160<<10) {
		s.activity("正在压缩上下文", "")
		if session == 0 {
			live.mu.Lock()
			live.record.Cache.Reset = "已自动压缩上下文"
			live.mu.Unlock()
		}
		s.resume = ""
		s.native = zNativeThread{}
	}
	prompt := turn.full
	s.activity("正在启动CLI", "")
	err := s.run(prompt)
	// Claude and Pi accept the session ID at process startup. A stop just
	// after the first token can precede the CLI's first durable write.
	// A new process is safe only before attempting to deliver the prompt.
	if err != nil && s.resume != "" && !s.submitted && ctx.Err() == nil && (a.program == "claude" || a.program == "pi") && err != errZLogin {
		s.activity("原会话不可用，按执行记录继续", "")
		s.resume = ""
		s.answer.Reset()
		err = s.run(prompt)
	}
	if live != nil && s.submitted && s.native.id != "" {
		s.native.bytes += s.answer.Len()
		s.account(zCodeUsage{})
	}
	if err != nil {
		if live != nil && session != 0 && !s.submitted {
			// The next assignment needs the user updates this worker missed.
			live.mu.Lock()
			delete(live.threads, session)
			live.mu.Unlock()
		}
		return "", err
	}
	text := strings.TrimSpace(s.answer.String())
	if text == "" {
		return "", errZEmpty
	}
	return text, nil
}
func (s *zCodeWire) persistent() bool {
	return s.live != nil && s.live.persist && s.probe == nil
}

func (s *zCodeWire) delivery(full string) string {
	s.submitted = true
	if s.resume != "" && s.delta != "" {
		full = s.delta
	}
	s.promptBytes = len(full)
	s.native.bytes += len(full)
	if s.live != nil {
		s.account(zCodeUsage{Calls: 1})
	}
	return full
}

func (s *zCodeWire) run(prompt string) error {
	if err := s.agent.validate(); err != nil {
		return err
	}
	switch s.agent.program {
	case "codex":
		return s.connect([]string{"app-server"}, prompt, s.codex)
	case "claude":
		return s.connect(s.claudeArgs(), prompt, s.claude)
	case "dsh":
		return s.connect([]string{"--profile", "acp"}, prompt, s.acp)
	case "opencode", "agy":
		return s.connect([]string{"acp"}, prompt, s.acp)
	case "qodercli":
		return s.connect([]string{"--acp"}, prompt, s.acp)
	case "pi":
		return s.runPi(prompt)
	default:
		return errZCLI
	}
}
func (s *zCodeWire) connect(args []string, prompt string, dialogue func(string) error) error {
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	cmd, err := zCodeCommand(ctx, s.agent.path, args)
	if err != nil {
		return errZCLI
	}
	cmd.Dir = s.dir
	cmd.WaitDelay = 2 * time.Second
	cmd.Env, err = cliProxyEnv(zCodeEnv(cmd, s.agent.path), s.agent.options.UseProxy, s.agent.proxyURL)
	if err != nil {
		return err
	}
	// io.Pipe lets the process supervisor keep ownership of Start and Wait,
	// including Windows job object assignment. Close both ends on cancellation.
	input, err := cmd.StdinPipe()
	if err != nil {
		return errZCLI
	}
	output, stdout := io.Pipe()
	cmd.Stdout = stdout
	s.in = json.NewEncoder(input)
	s.out = bufio.NewScanner(output)
	s.out.Buffer(make([]byte, 8192), zCodeOutputLimit)
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := runZCodeCommand(cmd)
		input.Close()
		stdout.CloseWithError(err)
	}()
	closePipes := func() { input.Close(); output.Close() }
	stop := context.AfterFunc(ctx, closePipes)
	err = dialogue(prompt)
	if err == nil && s.persistent() && s.submitted {
		// Give the CLI a bounded chance to persist this turn on stdin EOF.
		// Drain trailing notifications so a full stdout pipe cannot block exit.
		input.Close()
		deadline := time.AfterFunc(time.Second, cancel)
		_, _ = io.Copy(io.Discard, output)
		deadline.Stop()
	}
	cancel()
	stop()
	closePipes()
	<-done
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	return err
}

func (s *zCodeWire) send(msg zObj) error {
	if s.in.Encode(msg) != nil {
		return errZCLI
	}
	return nil
}
func (s *zCodeWire) next() (zObj, error) {
	for s.out.Scan() {
		line := bytes.TrimSpace(s.out.Bytes())
		if len(line) == 0 {
			continue
		}
		var m zObj
		d := json.NewDecoder(bytes.NewReader(line))
		d.UseNumber()
		if d.Decode(&m) != nil || m == nil || len(bytes.TrimSpace(line[d.InputOffset():])) > 0 {
			return nil, errZCLI
		}
		return m, nil
	}
	if errors.Is(s.out.Err(), bufio.ErrTooLong) {
		return nil, errZLong
	}
	if s.out.Err() != nil {
		return nil, errZCLI
	}
	return nil, errZEmpty
}
func (s *zCodeWire) appendText(text string) error {
	if len(text)+s.answer.Len() > zCodeOutputLimit {
		return errZLong
	}
	s.answer.WriteString(text)
	return nil
}
