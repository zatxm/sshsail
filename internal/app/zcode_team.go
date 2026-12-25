package app

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// Only the lead may request work. The model supplies text and an allowlisted
// agent ID, never executables, arguments, working directories or permissions.
type zCodeAssignment struct {
	Agent   string `json:"agent"`
	Task    string `json:"task"`
	Title   string `json:"title,omitempty"`
	Session int    `json:"session,omitempty"`
}

type zCodeJob struct {
	zCodeAssignment
	Round         int
	State, Report string
	Isolated      bool
	Recovery      string `json:",omitempty"`
	Conflicts     string `json:",omitempty"`
}

type zCodeEvent struct {
	index    int // -1 signals a lead turn
	accepted int // number of follow-ups included in this lead prompt
	job      zCodeJob
	cancel   context.CancelFunc
}

type zCodeResult struct {
	changes      *zTurnChanges
	changeFailed bool
	answer       string
	additions    []string
	jobs         []zCodeJob
}

// Linearize sending a follow-up with the lead finishing. A late message stays
// in the composer instead of being acknowledged and silently dropped.
type zCodeInbox struct {
	mu     sync.Mutex
	text   []string
	skills map[int]string
	closed bool
	wake   chan struct{}
}

func (b *zCodeInbox) add(text string) bool {
	return b.addWithSkill(text, "")
}

func (b *zCodeInbox) skillAt(i int) string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.skills[i]
}

func (b *zCodeInbox) addWithSkill(text, skill string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	if skill != "" {
		if b.skills == nil {
			b.skills = make(map[int]string)
		}
		b.skills[len(b.text)] = skill
	}
	b.text = append(b.text, text)
	select {
	case b.wake <- struct{}{}:
	default:
	}
	return true
}

func (b *zCodeInbox) read(seen int, finish bool) ([]string, bool) {
	if b == nil {
		return nil, finish
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if finish && len(b.text) == seen {
		b.closed = true
	}
	return slices.Clone(b.text), b.closed
}

func (t zCodeTask) clean(text string) string {
	if !t.showSecrets {
		return redactSensitive(text)
	}
	return text
}

func zCodeLimit(text string, n int) string {
	if len(text) <= n {
		return text
	}
	for !utf8.RuneStart(text[n]) {
		n--
	}
	return strings.Clone(text[:n]) + "…"
}

func (j zCodeJob) pending() bool {
	switch j.State {
	case "queued", "running", "ready", "merging", "choosing", "manual", "resolving", "verifying", "repairing":
		return true
	}
	return false
}

func zCodeSessions(jobs []zCodeJob) map[int]zCodeJob {
	latest := make(map[int]zCodeJob)
	for _, j := range jobs {
		latest[j.Session] = j
	}
	return latest
}

var errZCodeSessions = errors.New("已达子会话数量上限，请复用已有子会话")
var errZCodeReports = errors.New("已达自动回报次数上限，请追加要求后继续")

var errZCodePlan = errors.New("主Agent返回的分工无效，请重试")

func (t zCodeTask) worker(id string) (zCodeAgent, bool) {
	for _, a := range t.agents[1:] {
		if a.program == id {
			return a, true
		}
	}
	return zCodeAgent{}, false
}

// Some CLIs emit quotes in inline code literally, e.g. `field == ""`.
// Only repair the empty literal in one code span. Reject structural
// punctuation so a broken envelope can't swallow neighboring fields.
var zEmptyLiteral = regexp.MustCompile("\x60[^\x60\n{}\\\\\":,]*(?:==|!=) *\"\"[^\x60\n{}\\\\\":,]*\x60")

type zCodeAction struct {
	Action  string            `json:"zcode"`
	Tasks   []zCodeAssignment `json:"tasks"`
	Reports []int             `json:"reports"`
}

// Only a complete envelope from the lead is a scheduling instruction.
func zDecodeAction(reply string) (zCodeAction, error) {
	var plan zCodeAction
	body := strings.TrimSpace(reply)
	if strings.HasPrefix(body, "```") && strings.HasSuffix(body, "```") && len(body) > 6 {
		body = strings.TrimSpace(strings.TrimPrefix(body[3:len(body)-3], "json"))
	}
	if !strings.HasPrefix(body, "{") || !strings.Contains(body, `"zcode"`) {
		return plan, nil
	}
	if !json.Valid([]byte(body)) && len(body) < 64<<10 {
		body = zEmptyLiteral.ReplaceAllStringFunc(body, func(code string) string {
			return strings.ReplaceAll(code, `""`, `\"\"`)
		})
	}
	d := json.NewDecoder(strings.NewReader(body))
	d.DisallowUnknownFields()
	if !json.Valid([]byte(body)) || d.Decode(&plan) != nil || plan.Action == "" || plan.Action != "read" && plan.Reports != nil {
		return plan, errZCodePlan
	}
	return plan, nil
}

func (t zCodeTask) plan(reply string, jobs []zCodeJob, round int) ([]zCodeJob, error) {
	plan, err := zDecodeAction(reply)
	if err != nil {
		return nil, err
	}
	return t.assign(plan, jobs, round)
}

func (t zCodeTask) assign(plan zCodeAction, jobs []zCodeJob, round int) ([]zCodeJob, error) {
	if plan.Action == "" {
		return nil, nil
	}
	if plan.Action == "wait" && len(plan.Tasks) == 0 && slices.ContainsFunc(jobs, zCodeJob.pending) {
		return []zCodeJob{}, nil
	}
	if plan.Action != "delegate" || len(plan.Tasks) == 0 {
		return nil, errZCodePlan
	}
	latest := zCodeSessions(jobs)
	batch := make([]zCodeJob, 0, len(plan.Tasks))
	for _, a := range plan.Tasks {
		a.Task = strings.TrimSpace(t.clean(a.Task))
		a.Title = zCodeLimit(strings.Join(strings.Fields(redactSensitive(a.Title)), " "), 96)
		if _, ok := t.worker(a.Agent); !ok || a.Task == "" || len(a.Task) > 8192 {
			return nil, errZCodePlan
		}
		if a.Session == 0 {
			if t.sessions > 0 && len(latest) >= t.sessions {
				return nil, errZCodeSessions
			}
			a.Session = len(latest) + 1
		} else {
			last, ok := latest[a.Session]
			if !ok || last.Agent != a.Agent || (last.State != "done" && last.State != "failed") {
				return nil, errZCodePlan
			}
		}
		next := zCodeJob{zCodeAssignment: a, Round: round, State: "queued"}
		latest[a.Session] = next
		batch = append(batch, next)
	}
	return batch, nil
}

func (t zCodeTask) call(ctx context.Context, a zCodeAgent, dir string, prompt zCodePrompt, session int) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if t.live.limited() {
		return "", errZTokenLimit
	}
	if zCodeExecutable(a.path) != a.path {
		return "", errors.New("所选CLI不可用，请重新选择")
	}
	if t.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, t.timeout)
		defer cancel()
	}
	return a.executeTurn(ctx, dir, prompt, t.approvals, session, t.live)
}
