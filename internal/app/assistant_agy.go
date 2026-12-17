package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const antigravityCLI = "Antigravity CLI"

// The model proposes actions as text. Only SshSail's tool dispatcher may run them.
const agySettings = `{"permissions":{"deny":["read_file(*)","write_file(*)","command(*)","mcp(*)","read_url(*)","execute_url(*)"]}}`

func agyModels(ctx context.Context, p aiProvider) ([]string, error) {
	c, err := p.cliBase()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Args[0], "models")
	cmd.Dir, cmd.Env, cmd.WaitDelay = c.Dir, c.Env, time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, errors.New("无法获取Antigravity模型，请检查CLI登录状态")
	}
	var names []string
	seen := map[string]bool{}
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := fields[0]
		if len(name) > 128 || strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._/") != "" || strings.HasPrefix(name, "-") || seen[name] || strings.EqualFold(name, "slug") {
			continue
		}
		names = append(names, name)
		seen[name] = true
	}
	if len(names) == 0 {
		return nil, errors.New("无法获取Antigravity模型，请检查CLI登录状态")
	}
	return names, nil
}

// Only the final result is an assistant reply. Progress, tool and thinking events
// must not become chat content or be interpreted as SshSail actions.
func agyReply(out []byte, wait error, usage *tokenUsage) (string, error) {
	var reply string
	var count apiUsage
	found := false
	for line := range bytes.Lines(out) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var event struct {
			Event  string
			Result struct {
				Status, Response, Error string
				Usage                   apiUsage
			}
		}
		if json.Unmarshal(line, &event) != nil {
			return "", errors.New("Antigravity CLI返回格式无效")
		}
		if event.Event != "result" {
			continue
		}
		if found {
			return "", errors.New("Antigravity CLI返回格式无效")
		}
		found = true
		switch event.Result.Status {
		case "SUCCESS":
			reply = strings.TrimSpace(event.Result.Response)
			count = event.Result.Usage
		case "CANCELED", "INTERRUPTED":
			return "", context.Canceled
		default:
			msg, _, _ := strings.Cut(strings.TrimSpace(event.Result.Error), "\n")
			if msg != "" && reviewable(msg, 512, false) {
				return "", fmt.Errorf("%s: %s", antigravityCLI, redactSensitive(msg))
			}
			return "", errors.New("Antigravity CLI调用失败，请检查登录状态和模型")
		}
	}
	if wait != nil {
		return "", errors.New("Antigravity CLI调用失败，请检查登录状态和模型")
	}
	if reply == "" {
		return "", errors.New("服务未返回文本")
	}
	usage.add(count)
	return reply, nil
}
