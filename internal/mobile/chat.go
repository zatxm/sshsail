package mobile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
)

type aiConfig struct{ URL, Model, Key string }
type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func (a *phone) aiSettings() {
	cfg := a.AI
	endpoint, model, key := field("服务地址", cfg.URL), field("模型 ID", cfg.Model), field("API Key", cfg.Key).Password(true)
	a.show("AI 设置", a.settings, scroll(tile(title("OpenAI 兼容服务"), endpoint, hint("例如 https://api.openai.com/v1"), model, key).Gap(16),
		primary("保存", func() {
			s := a.state
			s.AI = aiConfig{strings.TrimSpace(endpoint.Text()), strings.TrimSpace(model.Text()), strings.TrimSpace(key.Text())}
			u, e := url.Parse(s.AI.URL)
			if s.AI != (aiConfig{}) && (e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !validName(s.AI.Model)) {
				a.fail(errors.New("请填写有效的 HTTPS 服务地址和模型 ID"))
				return
			}
			if a.save(s) {
				a.chat = nil
				a.settings()
			}
		}), hint("仅发送此对话的内容。设置保存在本机，清空全部字段并保存即可移除。")))
}
func (c aiConfig) reply(ctx context.Context, messages []message) (string, error) {
	body, err := json.Marshal(map[string]any{"model": c.Model, "messages": messages[max(0, len(messages)-15):]})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(c.URL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", errors.New("服务地址无效")
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	client := &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", errors.New("无法连接 AI 服务，请检查网络和服务地址")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("AI 服务请求失败（HTTP %d）", resp.StatusCode)
	}
	var data struct{ Choices []struct{ Message message } }
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&data) != nil || len(data.Choices) == 0 || strings.TrimSpace(data.Choices[0].Message.Content) == "" {
		return "", errors.New("未收到有效回复，请检查模型配置")
	}
	return data.Choices[0].Message.Content, nil
}
func (a *phone) assistant() {
	if a.AI.URL == "" {
		a.show("AI 助手", a.tools, scroll(tile(title("通用对话"), hint("先配置模型和服务地址"), primary("设置", a.aiSettings))))
		return
	}
	history := ui.Column().Fill()
	render := func() {
		chat := a.chat
		if len(chat) == 0 {
			history.Children(hint("当前模型 · " + a.AI.Model).Padding(16))
			return
		}
		list := ui.VirtualList(ui.VirtualListOptions{Count: len(chat), EstimatedHeight: 72}, func(i int) *ui.Element {
			m := chat[i]
			text := ui.WrappedText(m.Content).SelectableText()
			if m.Role == "user" {
				return row(ui.Box().Width(28), text.Padding(12).Radius(14).Background(pale).Grow(1)).Padding(6, 14)
			}
			return text.Padding(12, 16).FillWidth()
		})
		history.Children(list.Element.Fill())
		list.ScrollToEnd()
	}
	input := ui.TextInput("").Placeholder("输入问题").Grow(1).Height(44)
	send := primary("发送", nil)
	submit := func() {
		q := strings.TrimSpace(input.Text())
		if q == "" || a.busy {
			return
		}
		input.SetText("")
		a.chat = append(a.chat, message{"user", q})
		render()
		chat, cfg := a.chat, a.AI
		task(a, "正在等待回复…", send, func(ctx context.Context) (string, error) { return cfg.reply(ctx, chat) }, func(ans string) {
			a.chat = append(a.chat, message{"assistant", ans})
			render()
		})
	}
	input.OnSubmit(submit)
	send.OnClick(submit)
	a.show("AI 助手", a.tools, col(history, row(input, send).Padding(10).Background(white)).Gap(0).Fill(), action("新对话", func() { a.chat = nil; a.assistant() }))
	render()
}
