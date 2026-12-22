package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
)

var cliPrograms = map[string]string{
	antigravityCLI: "agy",
	"Claude Code":  "claude",
	"Codex CLI":    "codex",
	"Pi CLI":       "pi",
	"Qoder CLI":    "qodercli",
	"OpenCode CLI": "opencode",
}

type cliLaunch struct {
	Args, Env []string
	Dir       string
}
type cliLaunchKey struct{}

func (p aiProvider) cli() bool { return cliPrograms[p.Kind] != "" }
func (p aiProvider) cliBase() (cliLaunch, error) {
	var c cliLaunch
	if !safeID(p.ID) || !p.cli() {
		return c, errors.New("无效的服务商配置")
	}
	exe := p.CLIPath
	if exe == "" {
		exe = cliPrograms[p.Kind]
	} else if !filepath.IsAbs(exe) {
		return c, errors.New("请选择可执行文件")
	}
	bin, e := exec.LookPath(exe)
	if e != nil && p.Kind == antigravityCLI && p.CLIPath == "" {
		// Desktop launchers may not inherit the login shell's PATH.
		if home, err := os.UserHomeDir(); err == nil {
			bin, e = exec.LookPath(filepath.Join(home, ".local", "bin", "agy"))
		}
		if e != nil {
			return c, errors.New("未找到agy，请安装Antigravity CLI或指定可执行文件")
		}
	}
	if e != nil {
		return c, e
	}
	dir, e := dataDirectory()
	if e != nil {
		return c, e
	}
	dir = filepath.Join(dir, "ai-cli", p.ID)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return c, e
	}
	c.Args = []string{bin}
	c.Dir = dir
	c.Env, e = cliProxyEnv(os.Environ(), p.UseProxy, p.proxyURL)
	if e != nil {
		return c, e
	}
	// Each login belongs to one provider on this device.
	set := func(k, v string) {
		c.Env = append(slices.DeleteFunc(c.Env, func(s string) bool { return strings.HasPrefix(strings.ToUpper(s), k+"=") }), k+"="+v)
	}
	switch p.Kind {
	case antigravityCLI:
		// Keep CLI files separate. OS-managed sign-in can still be shared.
		set("HOME", dir)
		set("USERPROFILE", dir)
	case "Codex CLI":
		set("CODEX_HOME", dir)
	case "Claude Code":
		set("CLAUDE_CONFIG_DIR", dir)
	case "Qoder CLI":
		set("QODER_CONFIG_DIR", dir)
	case "Pi CLI":
		set("PI_CODING_AGENT_DIR", dir)
	case "OpenCode CLI":
		set("XDG_CONFIG_HOME", dir)
		set("XDG_DATA_HOME", dir)
		set("XDG_STATE_HOME", dir)
		set("OPENCODE_DISABLE_PROJECT_CONFIG", "1")
	}
	return c, nil
}
func (p aiProvider) cliLogin(device bool) (cliLaunch, error) {
	c, e := p.cliBase()
	if e != nil {
		return c, e
	}
	switch p.Kind {
	case "Codex CLI", "Qoder CLI", antigravityCLI:
		c.Args = append(c.Args, "login")
		if device && p.Kind == "Codex CLI" {
			c.Args = append(c.Args, "--device-auth")
		}
	case "Pi CLI": // The provider picker is available from /login in Pi.
	default:
		c.Args = append(c.Args, "auth", "login")
	}
	return c, nil
}
func (a *workspace) cliAccess(p aiProvider) *ui.Element {
	status := ui.Text("").Muted().Clip()
	check := iconButton("connection-test", a.tr("检查状态"), nil)
	check.OnClick(func() {
		check.Busy(true).Disabled(true)
		status.SetText("")
		go func() {
			c, e := p.cliBase()
			loggedIn := true
			if e == nil {
				var args []string
				switch p.Kind {
				case antigravityCLI:
					args = []string{"login", "--status"}
				case "Codex CLI":
					args = []string{"login", "status"}
				case "Claude Code":
					args = []string{"auth", "status", "--json"}
				case "Qoder CLI":
					args = []string{"status", "-o", "json"}
				default:
					args = []string{"--version"}
				}
				ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, c.Args[0], args...)
				cmd.Env = c.Env
				cmd.Dir = c.Dir
				raw, err := cmd.Output()
				e = err
				if p.Kind == antigravityCLI && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 1 {
					loggedIn = false
				}
				if p.Kind == "Claude Code" || p.Kind == "Qoder CLI" {
					var v struct {
						LoggedIn *bool `json:"loggedIn"`
						Logged   *bool `json:"logged_in"`
					}
					if json.Unmarshal(raw, &v) == nil {
						if v.LoggedIn != nil {
							loggedIn = *v.LoggedIn
						}
						if v.Logged != nil {
							loggedIn = *v.Logged
						}
					}
				}
			}
			a.post(func() {
				check.Busy(false).Disabled(false)
				status.TextColor(a.cfg.statusColor(e != nil || !loggedIn))
				if !loggedIn {
					status.SetText(a.tr("尚未登录"))
					return
				}
				if e != nil {
					status.SetText(a.tr("检查失败"))
					return
				}
				if p.Kind == "Pi CLI" || p.Kind == "OpenCode CLI" {
					status.SetText(a.tr("已安装"))
				} else {
					status.SetText(a.tr("检查通过"))
				}
			})
		}()
	})
	login := func(device bool) {
		c, e := p.cliLogin(device)
		if e != nil {
			a.noticeError(e.Error())
			return
		}
		a.openTermCommand(nil, &c)
	}
	return settingsRow("terminal", a.tr("CLI认证"), status, check, iconButton("login", a.tr("登录"), func() { login(false) }), iconButton("device-code", a.tr("设备码登录"), func() { login(true) }).Hidden(p.Kind != "Codex CLI"))
}
func cliReply(ctx context.Context, p aiProvider, turns []chatTurn, usage *tokenUsage) (string, error) {
	c, e := p.cliBase()
	if e != nil {
		return "", e
	}
	dir, e := os.MkdirTemp("", "sshsail-chat-*")
	if e != nil {
		return "", e
	}
	defer os.RemoveAll(dir)
	args := []string{}
	var answerFile string
	switch p.Kind {
	case antigravityCLI:
		args = []string{"--input-format", "stream-json", "--output-format", "stream-json", "--disable-slash-commands", "--settings", agySettings}
		if effort := p.Efforts[p.Model]; effort != "" {
			args = append(args, "--effort", effort)
		}
	case "Claude Code", "Qoder CLI":
		mode := "dontAsk"
		if p.Kind == "Qoder CLI" {
			mode = "dont_ask"
		}
		args = []string{"--print", "--output-format", "text", "--tools", "", "--permission-mode", mode, "--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`, "--setting-sources", "", "--settings", `{"disableAllHooks":true}`, "--no-session-persistence"}
		if p.Kind == "Claude Code" {
			args = append(args, "--disable-slash-commands")
		}
	case "Pi CLI":
		args = []string{"--print", "--mode", "text", "--no-builtin-tools", "--no-extensions", "--no-skills", "--no-context-files", "--no-prompt-templates", "--no-session"}
	case "Codex CLI":
		answerFile = filepath.Join(dir, "reply.txt")
		args = []string{"exec", "--ephemeral", "--ignore-user-config", "--ignore-rules", "--skip-git-repo-check", "--sandbox", "read-only", "--output-last-message", answerFile, "-c", `web_search="disabled"`, "-c", `approval_policy="never"`}
		for _, f := range []string{"shell_tool", "apply_patch_freeform", "js_repl", "multi_agent", "apps", "plugins", "hooks", "browser_use", "computer_use", "code_mode", "view_image", "request_permissions"} {
			args = append(args, "-c", "features."+f+"=false")
		}
	case "OpenCode CLI":
		// The standalone process uses an isolated config and a deny-all permission policy.
		vctx, stop := context.WithTimeout(ctx, 5*time.Second)
		ver := exec.CommandContext(vctx, c.Args[0], "--version")
		ver.Dir = dir
		ver.Env = c.Env
		v, err := ver.Output()
		stop()
		if err != nil {
			return "", err
		}
		major := strings.TrimPrefix(strings.TrimSpace(string(v)), "v")
		switch {
		case strings.HasPrefix(major, "1."):
			c.Env = append(c.Env, "OPENCODE_CONFIG_CONTENT="+`{"permission":"deny","agent":{"sshsail":{"mode":"primary","description":"SshSail chat","permission":{"*":"deny"}}},"mcp":{}}`, "OPENCODE_DB=:memory:")
			args = []string{"run", "--pure", "--agent", "sshsail"}
		case strings.HasPrefix(major, "2."):
			c.Env = append(c.Env, "OPENCODE_CONFIG_CONTENT="+`{"permissions":[{"action":"*","resource":"*","effect":"deny"}],"agents":{"sshsail":{"mode":"primary","description":"SshSail chat","permissions":[{"action":"*","resource":"*","effect":"deny"}]}},"mcp":{}}`, "OPENCODE_DB=:memory:")
			args = []string{"--standalone", "run", "--agent", "sshsail", "--title", "SshSail"}
		default:
			return "", errors.New("不支持的OpenCode版本")
		}
	}
	if p.Model != "" && p.Model != "default" {
		args = append(args, "--model", p.Model)
	}
	messages := slices.Clone(turns)
	hasImages := false
	for i, t := range messages {
		for j, im := range t.Images {
			if p.Kind == antigravityCLI {
				return "", errors.New("Antigravity CLI仅支持文本，请移除图片或切换服务商")
			}
			hasImages = true
			if p.Kind == "Claude Code" {
				continue
			}
			extensions := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}
			ext := extensions[im.MIME]
			if ext == "" || len(im.Base64) > 7<<20 {
				return "", errors.New("附件过大或格式不支持")
			}
			file := filepath.Join(dir, "attachment-"+strconv.Itoa(i)+"-"+strconv.Itoa(j)+ext)
			data, e := base64.StdEncoding.DecodeString(im.Base64)
			if e != nil {
				return "", e
			}
			if e = os.WriteFile(file, data, 0600); e != nil {
				return "", e
			}
			switch p.Kind {
			case "Codex CLI":
				args = append(args, "--image="+file)
			case "Pi CLI":
				args = append(args, "@"+file)
			case "OpenCode CLI":
				args = append(args, "--file="+file)
			case "Qoder CLI":
				args = append(args, "--attachment="+file)
			}
		}
		// Local receipts and usage metadata are not part of the model prompt.
		messages[i] = chatTurn{Role: t.Role, Content: t.Content}
	}
	if p.Kind == "Codex CLI" {
		args = append(args, "-")
	}
	history, e := json.Marshal(messages)
	if e != nil {
		return "", e
	}
	if p.Kind == antigravityCLI {
		history, e = json.Marshal(map[string]any{"event": "user", "message": map[string]string{"content": string(history)}})
		if e != nil {
			return "", e
		}
		history = append(history, '\n')
	}
	if hasImages && p.Kind == "Claude Code" {
		args = append(args, "--input-format", "stream-json")
		packed := []any{map[string]string{"type": "text", "text": string(history)}}
		for _, t := range turns {
			for _, im := range t.Images {
				packed = append(packed, map[string]any{"type": "image", "source": map[string]string{"type": "base64", "media_type": im.MIME, "data": im.Base64}})
			}
		}
		history, e = json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": packed}})
		if e != nil {
			return "", e
		}
		history = append(history, '\n')
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Args[0], args...)
	cmd.Dir = dir
	cmd.Env = c.Env
	cmd.Stdin = bytes.NewReader(history)
	cmd.WaitDelay = time.Second
	pipe, e := cmd.StdoutPipe()
	if e != nil {
		return "", e
	}
	if e = cmd.Start(); e != nil {
		return "", e
	}
	out, e := io.ReadAll(io.LimitReader(pipe, (2<<20)+1))
	if len(out) > 2<<20 {
		cancel()
	}
	wait := cmd.Wait()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if e != nil {
		return "", e
	}
	if p.Kind == antigravityCLI {
		return agyReply(out, wait, usage)
	}
	if wait != nil {
		return "", fmt.Errorf("%s: %w", p.Kind, wait)
	}
	if answerFile != "" {
		f, e := os.Open(answerFile)
		if e != nil {
			return "", e
		}
		defer f.Close()
		out, e = io.ReadAll(io.LimitReader(f, (2<<20)+1))
		if e != nil {
			return "", e
		}
	}
	if len(out) > 2<<20 {
		return "", errors.New("回复过长")
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return "", errors.New("服务未返回文本")
	}
	return text, nil
}
