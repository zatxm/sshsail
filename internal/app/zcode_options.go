package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// Zero values inherit the CLI's model and reasoning settings. Permission
// requests are always routed to the user unless explicitly delegated.
type zCodeOptions struct {
	WorkerModel  string      `json:",omitempty"`
	WorkerEffort string      `json:",omitempty"`
	UseProxy     bool        `json:",omitempty"`
	Model        string      `json:",omitempty"`
	Effort       string      `json:",omitempty"`
	Permission   zPermission `json:",omitempty"`
}

func (o zCodeOptions) worker() zCodeOptions {
	if o.WorkerModel != "" || o.WorkerEffort != "" {
		o.Model, o.Effort = o.WorkerModel, o.WorkerEffort
	}
	return o
}

type zPermission int

const (
	zAsk zPermission = iota
	zEdit
	zAuto
	zFull
)

var zPermissionNames = [...]string{"询问", "自动接受编辑", "自动审核", "完全允许"}

func (p zCodePrefs) options(id string, overrides map[string]zCodeOptions) zCodeOptions {
	if v, ok := overrides[id]; ok {
		return v
	}
	return p.Defaults[id]
}

func (p zPermission) capped(lead zPermission, program string) zPermission {
	// Auto review and automatic edits are different policies. Neither
	// guarantees the restrictions of the other.
	if lead == zFull || p == lead {
		return p
	}
	if p == zFull && (lead == zEdit || lead == zAuto && (program == "codex" || program == "claude")) {
		return lead
	}
	return zAsk
}
func (a zCodeAgent) validate() error {
	v := a.options
	for _, model := range []string{v.Model, v.WorkerModel} {
		if model != "" && (!validModelName(model) || strings.HasPrefix(model, "-")) {
			return errors.New("请输入有效的模型ID")
		}
	}
	for _, effort := range []string{v.Effort, v.WorkerEffort} {
		if effort != "" && (!validModelName(effort) || strings.HasPrefix(effort, "-")) {
			return errors.New("请选择可用的推理强度")
		}
	}
	if v.Permission < zAsk || v.Permission > zFull || v.Permission == zAuto && a.program != "codex" && a.program != "claude" && a.program != "agy" {
		return errors.New("请选择可用的权限")
	}
	return nil
}

type zCodeCatalog struct {
	models  []string
	efforts map[string][]string
	current string
	auto    bool
}

func (c *zCodeCatalog) add(model string, levels []string) {
	if !validModelName(model) || strings.HasPrefix(model, "-") {
		return
	}
	if c.efforts == nil {
		c.efforts = map[string][]string{}
	}
	if _, ok := c.efforts[model]; !ok {
		c.models = append(c.models, model)
	}
	c.efforts[model] = levels
}

type zDecision int

const (
	zDeny zDecision = iota
	zOnce
	zAlways
	zManual
)

type zCodeRequest struct {
	Agent, Directory, Tool, Detail string
	Session                        int
	Merge                          string // Only the scheduler can request a merge decision.
}
type zCodeApprovals struct {
	gate    chan struct{}
	allowed map[string]bool
	ask     func(context.Context, zCodeRequest) zDecision
}

func newZCodeApprovals(ask func(context.Context, zCodeRequest) zDecision) *zCodeApprovals {
	return &zCodeApprovals{gate: make(chan struct{}, 1), allowed: map[string]bool{}, ask: ask}
}

// Serialize prompts from concurrent worktrees. "Always" matches only the
// same tool with identical arguments in this worker's session of this task.
func (p *zCodeApprovals) allow(ctx context.Context, req zCodeRequest) bool {
	decision := p.decide(ctx, req)
	return decision == zOnce || decision == zAlways
}

func (p *zCodeApprovals) decide(ctx context.Context, req zCodeRequest) zDecision {
	if p == nil || p.ask == nil || req.Tool == "" || !reviewable(req.Tool, 256, false) || !reviewable(req.Detail, 65536, true) {
		return zDeny
	}
	select {
	case p.gate <- struct{}{}:
	case <-ctx.Done():
		return zDeny
	}
	defer func() { <-p.gate }()
	if ctx.Err() != nil {
		return zDeny
	}
	if req.Merge != "" {
		return p.ask(ctx, req)
	}
	raw, _ := json.Marshal(req)
	key := shaText(raw)
	if p.allowed[key] {
		return zOnce
	}
	decision := p.ask(ctx, req)
	if ctx.Err() != nil {
		return zDeny
	}
	if decision == zAlways && req.Detail != "" {
		p.allowed[key] = true
	}
	return decision
}
func (s *zCodeWire) authorize(tool string, input any, edit bool) bool {
	if s.ctx.Err() != nil || s.probe != nil || s.replaying {
		return false
	}
	s.activity("收到工具请求", "")
	switch s.agent.options.Permission {
	case zFull:
		return true
	case zEdit:
		if edit {
			return true
		}
	}
	var detail string
	if v, ok := input.(string); ok {
		detail = v
	} else if input != nil {
		data, _ := json.MarshalIndent(input, "", "  ")
		detail = string(data)
	}
	s.activity("等待授权", "")
	ok := s.approvals.allow(s.ctx, zCodeRequest{Agent: s.agent.name, Directory: s.dir, Tool: tool, Detail: detail, Session: s.session})
	s.activity("已处理授权请求", "")
	return ok
}

func zLevels(items []any, field string) []string {
	var levels []string
	for _, e := range items {
		level, _ := e.(string)
		if field != "" {
			level = zStr(zMap(e), field)
		}
		if validModelName(level) && !strings.HasPrefix(level, "-") && !slices.Contains(levels, level) {
			levels = append(levels, level)
		}
	}
	return levels
}
