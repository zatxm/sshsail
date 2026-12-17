package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

func TestAntigravityProviderForm(t *testing.T) {
	original := runningDataDir
	runningDataDir = t.TempDir()
	t.Cleanup(func() { runningDataDir = original })
	a := &workspace{w: &fego.Window{}, ctx: t.Context()}
	a.build()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 1080, Height: 780, Scale: 1}}
	view := a.doc.Mount(h)
	defer view.Close()
	a.modelForm(-1)
	paint := func() { view.Event(fego.Event{Kind: fego.Paint}) }
	paint()
	i := slices.IndexFunc(providerPresets, func(p providerPreset) bool { return p.kind == antigravityCLI })
	view.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("服务商").ID, Action: "select", Text: strconv.Itoa(i)})
	paint()
	if i < 0 || h.node("CLI可执行文件").ID == 0 || h.node("API密钥").ID != 0 || h.node("服务地址").ID != 0 {
		t.Fatal("wrong fields for agy")
	}
	view.Event(fego.Event{Kind: fego.AccessAction, AccessID: h.node("保存").ID, Action: "press"})
	paint()
	s, err := loadSettings()
	if err != nil || len(s.Providers) != 1 {
		t.Fatal("save failed", err)
	}
	p := s.Providers[0]
	if p.Kind != antigravityCLI || p.Name != antigravityCLI || p.presetIndex() != i || !p.cli() || p.Model != "default" || p.KeyRef != "" || !p.supportsEffort() {
		t.Fatal("bad defaults")
	}
	a.modelCatalog(p.ID)
	defer a.modelCancel()
	paint()
	for _, label := range []string{"登录", "检查状态", "获取模型", "添加模型"} {
		if b := h.node(label).Bounds; b.Empty() || b.Max.X > h.Width {
			t.Fatal(label)
		}
	}
	_, levels, index := a.effortOptions(p, "high", true)
	if levels[index] != "high" || slices.Contains(levels, "minimal") {
		t.Fatal(levels, index)
	}
}

func TestAntigravityCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	a := assistantLibraryWorkspace(t)
	path := filepath.Join(t.TempDir(), "mock agy")
	script := `#!/bin/sh
set -eu
if [ "$1" = "models" ]; then
    printf 'Slug  Name\nexample-medium\tExample (Medium)\nexample-high   Example (High)\nexample-high   Example (High)\n'
    exit 0
fi
[ "$1 $2 $3 $4 $5 $6" = "--input-format stream-json --output-format stream-json --disable-slash-commands --settings" ]
[ "$7" = '` + agySettings + `' ]
shift 7
if [ "$#" -ne 0 ]; then [ "$*" = "--effort high --model example-high" ]; fi
IFS= read -r prompt
printf '%s\n' "$prompt" >"$HOME/prompt"
printf '%s\n' '{"event":"init"}' '{"event":"message","text":"intermediate text"}' '{"event":"result","result":{"status":"SUCCESS","response":" OK ","usage":{"input_tokens":24,"output_tokens":1}}}'
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := aiProvider{ID: rand.Text(), Kind: antigravityCLI, Model: "default", CLIPath: path}
	login, err := p.cliLogin(false)
	if err != nil || !slices.Equal(login.Args, []string{path, "login"}) {
		t.Fatal(login.Args, err)
	}
	models, err := fetchModelList(t.Context(), p, "")
	if err != nil || !slices.Equal(models, []string{"example-medium", "example-high"}) {
		t.Fatal(models, err)
	}
	for _, appMode := range []bool{false, true} {
		if appMode {
			p.Model = "example-high"
			p.Efforts = map[string]string{p.Model: "high"}
		}
		history := []chatTurn{
			{Role: "user", Content: "previous"},
			{Role: "assistant", Content: "done", Steps: chatSteps{{Number: 1, Tool: "local-trace-only"}}},
			{Role: "user", Content: "请测试\n多行文本"},
		}
		if appMode {
			history = append([]chatTurn{{Role: "system", Content: appInstructions}}, history...)
		}
		var usage tokenUsage
		var tools *[]assistantCall
		if appMode {
			tools = new([]assistantCall)
		}
		got, err := providerAnswer(t.Context(), p, "", history, nil, &usage, tools)
		if err != nil || got != "OK" || usage.Input != 24 || usage.Output != 1 {
			t.Fatal(got, err, usage)
		}
		raw, err := os.ReadFile(filepath.Join(login.Dir, "prompt"))
		var event struct {
			Event   string
			Message struct{ Content string }
		}
		if err != nil || json.Unmarshal(raw, &event) != nil || event.Event != "user" || strings.Contains(event.Message.Content, "sshsail_tool") != appMode || !strings.Contains(event.Message.Content, "多行文本") || strings.Contains(event.Message.Content, "local-trace-only") {
			t.Fatal("stdin envelope", err)
		}
	}
	_, err = cliReply(a.ctx, p, []chatTurn{{Images: []chatImage{{MIME: "image/png"}}}}, nil)
	if err == nil || !strings.Contains(err.Error(), "仅支持文本") {
		t.Fatal(err)
	}
}

func TestAntigravityResultErrors(t *testing.T) {
	for _, line := range []string{
		`{"event":"message","text":"partial"}`,
		`{"event":"result","result":{"status":"ERROR","response":"partial","error":"TOKEN=private"}}`,
		`{"event":"result","result":{"status":"SUCCESS","response":""}}`,
		`{`,
	} {
		if v, err := agyReply([]byte(line), nil, nil); v != "" || err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal(v, err)
		}
	}
	if _, err := agyReply([]byte(`{"event":"result","result":{"status":"INTERRUPTED"}}`), nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
