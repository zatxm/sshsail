package app

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

type zCodeAgentUsage struct {
	Name  string
	Usage zCodeUsage
}

// Input includes cache reads and writes. Only inputs with an explicit cache
// read metric participate in the hit rate. Missing telemetry is never a zero.
type zCodeUsage struct {
	Input, Output, Cached, CacheInput int64
	Calls, Reported                   int
}

func (u zCodeUsage) tokens() int64 { return u.Input + u.Output }

func (u *zCodeUsage) add(v zCodeUsage) {
	u.Input += v.Input
	u.Output += v.Output
	u.Cached += v.Cached
	u.CacheInput += v.CacheInput
	u.Calls += v.Calls
	u.Reported += v.Reported
}

func (u zCodeUsage) diff(base zCodeUsage) zCodeUsage {
	return zCodeUsage{
		Input: u.Input - base.Input, Output: u.Output - base.Output,
		Cached: u.Cached - base.Cached, CacheInput: u.CacheInput - base.CacheInput,
		Calls: u.Calls - base.Calls, Reported: u.Reported - base.Reported,
	}
}

const zTokenMax = 1_000_000_000

var errZTokenLimit = errors.New("已达到本次任务的Token上限，未继续调用CLI")

func (l *zCodeLive) limited() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.limit > 0 && l.record.Usage.tokens() >= int64(l.limit)
}

func zCount(m zObj, key string) (int64, bool) {
	v, ok := m[key].(json.Number)
	if !ok {
		return 0, false
	}
	n, err := v.Int64()
	if err != nil || n < 0 || n >= 1<<50 {
		return 0, false
	}
	return n, true
}

func zReadTokens(m zObj, in, out, read, write string) (zCodeUsage, bool) {
	input, ok := zCount(m, in)
	output, valid := zCount(m, out)
	if !ok || !valid {
		return zCodeUsage{}, false
	}
	cached, known := zCount(m, read)
	if write != "" {
		added, _ := zCount(m, write)
		input += cached + added
	}
	u := zCodeUsage{Input: input, Output: output}
	if known && cached <= input {
		u.Cached, u.CacheInput = cached, input
	}
	return u, true
}

// Apply the change since the last receipt for this invocation. Claude's
// terminal result can correct message-level counters. Codex reports a total
// for the entire native thread, including earlier ZCode runs.
func (s *zCodeWire) usage(u zCodeUsage) {
	if s.live == nil || !s.submitted || s.replaying {
		return
	}
	u.Reported = 1
	change := u.diff(s.meter)
	s.meter = u
	s.account(change)
}

func (s *zCodeWire) account(change zCodeUsage) {
	l := s.live
	l.mu.Lock()
	defer l.mu.Unlock()
	l.record.Usage.add(change)
	if s.session == 0 && change != (zCodeUsage{}) {
		c := &l.record.Cache
		if change.Calls > 0 && s.resume == "" && c.Reset == "" && l.previous.Input > 0 {
			c.Reset = "未复用原会话"
		}
		c.Input += change.CacheInput
		c.Read += change.Cached
		if change.Input != 0 || change.Reported != 0 {
			c.Until = s.cacheUntil
			if c.Until == 0 && l.cacheMinutes > 0 && l.cacheMinutes <= zCacheMaxMinutes {
				c.Until = time.Now().Add(time.Duration(l.cacheMinutes) * time.Minute).Unix()
			}
		}
		c.compare(l.previous, l.start)
	}
	if change != (zCodeUsage{}) && s.agent.name != "" {
		i := slices.IndexFunc(l.record.ByCLI, func(v zCodeAgentUsage) bool { return v.Name == s.agent.name })
		if i < 0 {
			i = len(l.record.ByCLI)
			l.record.ByCLI = append(l.record.ByCLI, zCodeAgentUsage{Name: s.agent.name})
		}
		l.record.ByCLI[i].Usage.add(change)
	}
	if s.native.id != "" && l.threads != nil {
		l.threads[s.session] = s.native
		if s.session == 0 {
			l.record.CodexTotal = s.native.codexTotal
			l.record.Compact = s.native.compact
			l.record.Bytes = s.native.bytes
		}
	}
	l.revision++
}

func (s *zCodeWire) codexTokens(p zObj) {
	if !s.submitted || s.replaying || s.live == nil {
		return
	}
	if id := zStr(p, "threadId"); id != "" && s.native.id != "" && s.native.id != id {
		return
	}
	m := zChild(p, "tokenUsage")
	last, hasLast := zReadTokens(zChild(m, "last"), "inputTokens", "outputTokens", "cachedInputTokens", "")
	total, ok := zReadTokens(zChild(m, "total"), "inputTokens", "outputTokens", "cachedInputTokens", "")
	if window, valid := zCount(m, "modelContextWindow"); valid && hasLast {
		s.window(last.tokens(), window)
	}
	if !ok {
		if hasLast {
			s.usage(last)
		}
		return
	}
	base := s.native.codexTotal
	s.native.codexTotal = total
	d := total.diff(base)
	if (s.resume != "" && base.tokens() == 0) || d.Input < 0 || d.Output < 0 || d.Cached < 0 || d.CacheInput < 0 {
		// Legacy thread with no baseline, or the server reset its counters.
		d = last
	}
	if d.tokens() == 0 {
		return
	}
	u := s.meter
	u.add(d)
	s.usage(u)
}

func (s *zCodeWire) claudeTokens(msg zObj, final bool) {
	usage := zChild(msg, "usage")
	u, ok := zReadTokens(usage, "input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens")
	if !ok {
		return
	}
	// A final receipt may combine several writes. Prefer the last message's
	// time, and the shorter lifetime for a mixed cache.
	if !final || s.cacheUntil == 0 {
		w := zChild(usage, "cache_creation")
		if n, _ := zCount(w, "ephemeral_5m_input_tokens"); n > 0 {
			s.cacheUntil = time.Now().Add(5 * time.Minute).Unix()
		} else if n, _ := zCount(w, "ephemeral_1h_input_tokens"); n > 0 {
			s.cacheUntil = time.Now().Add(time.Hour).Unix()
		}
	}
	if final {
		s.usage(u)
		// The first-party result includes the window per model. Use it
		// only for a single model, and compare against the last call.
		if models := zChild(msg, "modelUsage"); len(models) == 1 {
			for _, v := range models {
				window, _ := zCount(zMap(v), "contextWindow")
				s.window(s.lastMessage.tokens(), window)
			}
		}
		return
	}
	id := zStr(msg, "id")
	if id == "" {
		return
	}
	// Multiple assistant blocks can belong to one provider message.
	if s.messages == nil {
		s.messages = map[string]zCodeUsage{}
	}
	sum := s.meter
	sum.add(u.diff(s.messages[id]))
	s.messages[id], s.lastMessage = u, u
	s.usage(sum)
}

func (s *zCodeWire) acpTokens(m zObj) {
	u, ok := zReadTokens(m, "inputTokens", "outputTokens", "cachedReadTokens", "")
	if !ok {
		return
	}
	if total, has := zCount(m, "totalTokens"); has {
		// Some servers expose separate cache and thought counts. Do
		// not add either twice when the endpoint reports inclusive totals.
		read, _ := zCount(m, "cachedReadTokens")
		write, _ := zCount(m, "cachedWriteTokens")
		if total >= u.tokens()+read+write {
			u.Input += read + write
			if _, known := zCount(m, "cachedReadTokens"); known {
				u.Cached, u.CacheInput = read, u.Input
			}
		}
		if total >= u.tokens() {
			u.Output = total - u.Input
		}
	}
	s.usage(u)
}

// Context occupancy is distinct from billing. When approaching the window,
// start the next step from a compact local snapshot instead of paying for
// another model turn to summarize. The original transcript remains intact.
func (s *zCodeWire) window(used, size int64) {
	if size > 0 && used > 0 {
		s.native.compact = used*5 >= size*4
		s.native.bytes = 0
	}
}

func (a *workspace) zUsageText(u zCodeUsage, limit int) string {
	if u.Reported == 0 {
		if limit > 0 && u.Calls > 0 {
			return a.tr("CLI尚未返回Token用量")
		}
		return ""
	}
	parts := []string{a.trf("Token用量 · 输入%d · 输出%d", u.Input, u.Output)}
	if u.CacheInput > 0 {
		parts = append(parts, a.trf("缓存命中 %.1f%%", 100*float64(u.Cached)/float64(u.CacheInput)))
		if u.CacheInput < u.Input {
			parts = append(parts, a.tr("部分输入"))
		}
	}
	if u.Reported < u.Calls {
		parts = append(parts, a.trf("已统计%d/%d次调用", u.Reported, u.Calls))
	}
	if limit > 0 {
		parts = append(parts, a.trf("已用%d / %d", u.tokens(), limit))
		if u.tokens() >= int64(limit) {
			parts = append(parts, a.tr("已达上限"))
		} else if u.tokens()*5 >= int64(limit)*4 {
			parts = append(parts, a.tr("即将达到上限"))
		}
	}
	return strings.Join(parts, " · ")
}
