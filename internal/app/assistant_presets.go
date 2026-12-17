package app

import "strings"

type providerPreset struct {
	name, kind, endpoint, chinaEndpoint string
}

// The protocol is stored independently of the display name, including for older CLI profiles.
var providerPresets = []providerPreset{
	{"Claude", "Anthropic", "https://api.anthropic.com/v1", ""},
	{"OpenAI", "OpenAI", "https://api.openai.com/v1", ""},
	{"Gemini", "OpenAI", "https://generativelanguage.googleapis.com/v1beta/openai", ""},
	{"DeepSeek", "OpenAI", "https://api.deepseek.com/v1", ""},
	{"Kimi", "OpenAI", "https://api.moonshot.cn/v1", ""},
	{"Qwen", "OpenAI", "https://dashscope.aliyuncs.com/compatible-mode/v1", ""},
	{"Zhipu", "OpenAI", "https://api.z.ai/api/paas/v4", "https://open.bigmodel.cn/api/paas/v4"},
	{"MiniMax", "OpenAI", "https://api.minimax.io/v1", "https://api.minimaxi.com/v1"},
	{"Ollama", "OpenAI", "http://localhost:11434/v1", ""},
	{"Claude Code CLI", "Claude Code", "", ""},
	{"Codex CLI", "Codex CLI", "", ""},
	{antigravityCLI, antigravityCLI, "", ""},
	{"OpenCode CLI", "OpenCode CLI", "", ""},
	{"Pi CLI", "Pi CLI", "", ""},
	{"Qoder CLI", "Qoder CLI", "", ""},
	{"自定义", "OpenAI", "", ""},
}

func (v providerPreset) address(lang string) string {
	if v.chinaEndpoint != "" && lang == "zh-CN" {
		return v.chinaEndpoint
	}
	return v.endpoint
}

func (p aiProvider) presetIndex() int {
	for i, preset := range providerPresets {
		if p.Preset == preset.name {
			return i
		}
	}
	for i, preset := range providerPresets {
		if p.Kind != preset.kind {
			continue
		}
		endpoint := strings.TrimRight(p.Endpoint, "/")
		if p.cli() || endpoint != "" && (endpoint == preset.endpoint || endpoint == preset.chinaEndpoint) || strings.EqualFold(p.Name, preset.name) {
			return i
		}
	}
	return len(providerPresets) - 1
}
