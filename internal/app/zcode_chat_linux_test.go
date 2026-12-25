package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
)

// Exercise the actual chat and dialog handlers, not just task.run. With the
// desktop event loop enabled, also deliver CLI replies and run a second turn.
func TestZCodeRunInChat(t *testing.T) {
	desktop := os.Getenv("SSHSAIL_TEST_DESKTOP") == "1"
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	old := runningDataDir
	runningDataDir = t.TempDir()
	defer func() { runningDataDir = old }()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	loop := fego.NewAppWithOptions(fego.AppOptions{KeepAlive: true})
	a := &workspace{ctx: ctx, app: loop, w: &fego.Window{}}
	a.cfg.AI.KeepHistory = new(desktop)
	a.cfg.ZCode = zCodePrefs{Enabled: true, Paths: map[string]string{
		"claude": zWireFixture(t, t.TempDir(), "claude", "grep -q RESUMED && echo SECOND-CLI"),
		"codex": zWireFixture(t, t.TempDir(), "codex", `cat >latest
if grep -q "resume interrupted work" latest; then
 echo RESUMED
elif grep -q "^pause here$" latest; then
 sleep 12
elif ! grep -q "follow-up" latest && [ ! -f release ]; then
 while [ ! -e release ];do sleep .05; done
 echo "first answer"
else
 echo COMPLETED
fi`),
	}}
	a.zCode.Programs = []string{"codex"}
	a.build()
	a.showChat()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 990, Height: 740, Scale: 1}}
	view := a.doc.Mount(h)
	defer view.Close()
	frame := func() {
		for range 3 {
			view.Event(fego.Event{Kind: fego.Paint})
			a.layoutAssistant()
		}
	}
	act := func(label, action, text string) {
		t.Helper()
		node := h.node(label)
		if node.ID == 0 || node.Disabled {
			t.Fatalf("missing or disabled %s", label)
		}
		if action == "press" {
			b := node.Bounds
			h.Click(float32(b.Min.X+b.Dx()/2), float32(b.Min.Y+b.Dy()/2))
		} else {
			view.Event(fego.Event{Kind: fego.AccessAction, AccessID: node.ID, Action: action, Text: text})
		}
		frame()
	}
	run := func(ask bool) {
		t.Helper()
		a.cfg.ZCode.SkipConfirmation = !ask
		frame()
		if ask {
			act("问题", "setValue", "run this $zcode-c")
			act("$zcode-cache", "press", "")
			if a.aiPopup != nil || len(a.zCode.skills) != 1 || a.zCode.draft != "run this " {
				t.Fatalf("skill selection failed, draft %q", a.zCode.draft)
			}
			act("移除 $zcode-cache", "press", "")
			act("技能与插件", "press", "")
			act("$zcode-token-saver", "press", "")
			if len(a.zCode.skills) != 1 || a.zCode.skills[0].name != "zcode-token-saver" {
				t.Fatal("wrong skill attached")
			}
		}
		act("问题", "setValue", "run this")
		act("发送", "press", "")
		if ask {
			if a.aiCancel != nil {
				t.Fatal("started before confirmation")
			}
			act("运行", "press", "")
		}
		if a.aiCancel == nil || a.currentDialog() != nil || h.node("停止").ID == 0 || a.zCode.draft != "" || len(a.zCode.skills) > 0 {
			t.Fatal("did not enter running state")
		}
		if ask && a.zCode.turns[0].Content != "$zcode-token-saver run this" {
			t.Fatal("skill body leaked into transcript", a.zCode.turns[0].Content)
		}
	}
	if !desktop {
		// No native callback pump. Cancel before dispatch so no child is started.
		cancel()
		run(true)
		return
	}
	turns := 0
	added := false
	stopped := false
	var tick func()
	tick = func() {
		if ctx.Err() != nil {
			t.Errorf("timed out on turn %d", turns)
			loop.Quit()
			return
		}
		frame()
		if a.aiCancel != nil && turns == 1 && !added && h.node("live update").ID != 0 {
			act("追加任务", "press", "")
			if h.node("请先在输入框填写要追加的任务").ID == 0 {
				t.Error("no empty follow-up feedback")
			}
			act("问题", "setValue", "follow-up")
			act("追加任务", "press", "")
			if a.zCode.draft != "" || !strings.Contains(a.zCode.turns[0].Content, "follow-up") || h.node("已排队").ID == 0 {
				t.Error("follow-up missing from queue")
			}
			added = true
			if err := os.WriteFile(filepath.Join(runningDataDir, "zcode", "release"), nil, 0600); err != nil {
				t.Error(err)
				loop.Quit()
				return
			}
		}
		if a.aiCancel != nil && turns == 3 && !stopped && h.node("live update").ID != 0 {
			<-a.chatWriteDone
			records, err := readChats(chatFile())
			if err != nil || len(records) != 1 || len(records[0].Turns) != 6 || records[0].Turns[5].ZCodeRun == nil || records[0].Turns[5].ZCodeRun.Session != "thread" {
				t.Error("missing live checkpoint", err)
			}
			act("停止", "press", "")
			stopped = true
		}
		if a.aiCancel == nil {
			if turns > 0 {
				<-a.chatWriteDone
			}
			if turns == 6 {
				records, err := readChats(chatFile())
				if err != nil || len(records) != 1 || len(records[0].Turns) != 12 || records[0].Turns[11].ZCodeRun.Session != "thread" {
					t.Error("CLI switch split the chat or lost the original native session", err)
				}
				b, err := os.ReadFile(filepath.Join(runningDataDir, "zcode", "latest"))
				if err != nil || !strings.Contains(string(b), "SECOND-CLI") || strings.Contains(string(b), "pause here") {
					t.Error("returning CLI should receive only missed turns", err)
				}
				loop.Quit()
				return
			}
			if turns == 5 {
				records, err := readChats(chatFile())
				if err != nil || len(records) != 1 || len(records[0].Turns) != 10 || records[0].Turns[9].Content != "SECOND-CLI" {
					t.Error("missing shared context after CLI switch", err)
					loop.Quit()
					return
				}
				a.resumeChat(records[0])
				a.zCode.Programs = []string{"codex"}
				a.aiPaneContext()
				frame()
				act("问题", "setValue", "back to first")
				act("发送", "press", "")
				turns++
			} else if turns == 4 {
				if len(a.aiQuestions) != 4 || a.aiQuestions[2].turn.Content != "pause here" || a.aiQuestions[3].turn.Content != "继续" || h.node("继续").ID == 0 {
					t.Error("previous messages disappeared after resuming")
				}
				if len(a.zCode.turns) != 8 || a.zCode.turns[7].Content != "RESUMED" {
					t.Error("continue did not resume the interrupted task")
				}
				a.zCode.Programs = []string{"claude"}
				a.aiPaneContext()
				frame()
				act("问题", "setValue", "another CLI")
				act("发送", "press", "")
				turns++
			} else if turns == 3 {
				records, err := readChats(chatFile())
				if err != nil || len(records) != 1 || !records[0].Turns[5].Interrupted || records[0].Turns[5].Content != "live update" {
					t.Error("missing interrupted task", err)
					loop.Quit()
					return
				}
				a.zCode = zCodeSession{}
				a.resumeChat(records[0])
				frame()
				act("问题", "setValue", "继续")
				original := a.aiQuestions[2].body
				act("发送", "press", "")
				if len(a.aiQuestions) != 4 || a.aiQuestions[2].body != original || h.node("继续").ID == 0 || h.node("pause here").ID == 0 {
					t.Error("lost history while continuing")
				}
				turns++
			} else if turns > 0 {
				if len(a.zCode.turns) != 2*turns || a.zCode.turns[2*turns-1].Content != "COMPLETED" || h.node("发送").ID == 0 {
					t.Error("did not return to idle with a completed turn")
					loop.Quit()
					return
				}
			}
			if turns == 2 {
				b, err := os.ReadFile(filepath.Join(runningDataDir, "zcode", "latest"))
				if err != nil || !strings.Contains(string(b), "run this") || strings.Contains(string(b), "follow-up") {
					t.Error("single CLI did not use app workspace and native delta", err)
				}
				if !added || h.node("执行记录").ID == 0 {
					t.Error("missing activity")
				}
				act("执行记录", "press", "")
				act("问题", "setValue", "pause here")
				act("发送", "press", "")
				turns++
			} else if turns < 2 {
				run(turns == 0)
				turns++
			}
		}
		time.AfterFunc(10*time.Millisecond, func() { loop.Post(tick) })
	}
	loop.WhenReady(tick)
	if err := loop.Run(); err != nil {
		t.Fatal(err)
	}
}

func TestZCodeCompactProgress(t *testing.T) {
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	log, update := a.zCodeTimeline(true)
	jobs := ui.Column().Gap(4).FillWidth()
	progress := a.zCodeProgress(jobs)
	j := zCodeJob{zCodeAssignment: zCodeAssignment{Agent: "codex", Session: 1, Task: strings.Repeat("long instructions ", 200), Title: "优化内存占用"}, Round: 1, State: "running"}
	progress(zCodeEvent{job: j, cancel: func() {}})
	r := zCodeRecord{Commands: 1, Events: []zCodeActivity{{serial: 1, Agent: "Codex #1", Stage: "正在执行命令", command: "pwd"}}}
	update(&r)
	a.doc = ui.View(ui.Column(log, jobs).Padding(10).Fill())
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 286, Height: 650, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() {
		for range 3 {
			v.Event(fego.Event{Kind: fego.Paint})
		}
	}
	frame()
	click := func(label string) {
		t.Helper()
		node := h.node(label)
		if node.ID == 0 {
			t.Fatal("missing action", label)
		}
		b := node.Bounds
		h.Click(float32(b.Min.X+b.Dx()/2), float32(b.Min.Y+b.Dy()/2))
		frame()
	}
	click("正在执行命令 pwd")
	if h.node("$ pwd").ID == 0 {
		t.Fatal("command did not expand")
	}
	done := r.Events[0]
	done.Status = "工具执行完成"
	done.output = "/test"
	update(&zCodeRecord{Commands: 2, Events: []zCodeActivity{done, {serial: 2, Stage: "正在执行命令", command: "test"}}})
	frame()
	if h.node("/test").ID == 0 || h.node("成功").ID == 0 {
		t.Fatal("expanded output lost on the next update")
	}
	click("已运行 pwd")
	if h.node("/test").ID != 0 {
		t.Fatal("command did not collapse")
	}
	click("Codex #1")
	if h.node("查看分工").ID == 0 || h.node(j.Task).ID != 0 || jobs.Bounds().H > 130 {
		t.Fatal("long assignment spilled into the timeline", jobs.Bounds())
	}
	j.State, j.Report, j.Recovery, j.Conflicts = "deferred", "later", t.TempDir(), "src/test.go"
	progress(zCodeEvent{job: j})
	frame()
	if h.node("待手动合并").ID == 0 || h.node("恢复补丁").Bounds.Max.X > h.Width {
		t.Fatal("missing deferred merge state or clipped recovery link")
	}
	click("恢复补丁")
	if h.node(a.tr("子任务改动保存在本机，请检查后手动合并。")+"\n\n"+j.Recovery+"\n\n"+j.Conflicts).ID == 0 {
		t.Fatal("missing local recovery path and conflict list")
	}
}

func TestZCodeMergeCard(t *testing.T) {
	a := &workspace{ctx: t.Context(), w: &fego.Window{}}
	slot := ui.Column().FillWidth()
	a.doc = ui.View(ui.Column(slot).Padding(10).Fill())
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 286, Height: 540, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	for _, stage := range []string{"choose", "manual"} {
		var picked zDecision
		a.zCodeMergeCard(slot, zCodeRequest{Agent: "Codex", Session: 2, Merge: stage, Detail: "src/a.go\nsrc/日志.go"}, func(d zDecision) func() {
			return func() { picked = d }
		})
		for range 3 {
			v.Event(fego.Event{Kind: fego.Paint})
		}
		left, right := "手动合并", "自动合并"
		if stage == "manual" {
			left, right = "稍后处理", "完成合并"
			if h.node("打开临时工作树").ID == 0 {
				t.Fatal("missing worktree link")
			}
		}
		if h.node("始终允许").ID != 0 || h.node("src/a.go\nsrc/日志.go").ID == 0 {
			t.Fatal("invalid conflict details")
		}
		l, r := h.node(left).Bounds, h.node(right).Bounds
		if l.Empty() || r.Empty() || l.Min.Y != r.Min.Y || l.Max.X > r.Min.X || r.Max.X > h.Width {
			t.Fatalf("%s: misaligned actions %v %v", stage, l, r)
		}
		for _, b := range []string{left, right} {
			n := h.node(b).Bounds
			h.Click(float32(n.Min.X+n.Dx()/2), float32(n.Min.Y+n.Dy()/2))
			if b == left && picked != zManual || b == right && picked != zOnce {
				t.Fatal(b, picked)
			}
		}
	}
}

func TestZCodeChangeCard(t *testing.T) {
	dir := teamRepo(t)
	c := changeFixture(t, dir, `echo updated > tracked; mkdir -p internal/app; echo 'package app' > internal/app/example.go; echo test > "新 文件"`, true)
	if c == nil || c.Count != 3 {
		t.Fatal("no change summary")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	loop := fego.NewAppWithOptions(fego.AppOptions{KeepAlive: true})
	a := &workspace{ctx: t.Context(), app: loop, w: &fego.Window{}}
	a.cfg.ZCode.Enabled = true
	a.preferredAIWidth = minAssistantWidth
	a.zCode.turns = []chatTurn{{Role: "user", Content: "修改示例文件"}, {Role: "assistant", Content: "已更新示例并完成检查。", Changes: c}}
	a.build()
	a.showChat()
	h := &historyTestHost{Tester: &ui.Tester{Document: a.doc, Width: 900, Height: 620, Scale: 1}}
	v := a.doc.Mount(h)
	defer v.Close()
	frame := func() {
		for range 3 {
			v.Event(fego.Event{Kind: fego.Paint})
		}
	}
	frame()
	if h.node("已编辑 3 个文件").ID == 0 || h.node("查看变更").ID == 0 || h.node("撤销本轮修改").ID == 0 || h.node("tracked").ID != 0 {
		t.Fatal("expected collapsed change card")
	}
	if os.Getenv("SSHSAIL_TEST_DESKTOP") != "1" {
		return
	}
	phase := 0
	start := time.Now()
	var tick func()
	tick = func() {
		frame()
		if time.Since(start) > 7*time.Second {
			t.Errorf("change UI stalled at %d", phase)
			loop.Quit()
			return
		}
		click := func(label string) {
			n := h.node(label)
			if n.ID == 0 || n.Disabled {
				return
			}
			b := n.Bounds
			h.Click(float32(b.Min.X+b.Dx()/2), float32(b.Min.Y+b.Dy()/2))
			phase++
		}
		switch phase {
		case 0:
			click("已编辑 3 个文件")
		case 1:
			click("tracked")
		case 2:
			if a.zReview != nil && a.zReview.data != nil {
				if a.selectedTab() != &a.zReview.tab || h.node("+updated").ID == 0 || h.node("-dirty").ID == 0 || h.node("+package app").ID != 0 {
					t.Error("wrong file view")
					loop.Quit()
					return
				}
				click("查看变更")
			}
		case 3:
			if h.node("+package app").ID != 0 {
				sel, button := h.node("选择变更文件").Bounds, h.node("撤销本轮修改").Bounds
				if sel.Dy() < 28 || sel.Dy() > 40 || sel.Min.Y+sel.Max.Y != button.Min.Y+button.Max.Y {
					t.Errorf("file selector and undo should share one compact row: %v %v", sel, button)
				}
				click("撤销本轮修改")
			}
		case 4:
			if h.node("撤销预览").ID != 0 && h.node("+dirty").ID != 0 {
				click("确认撤销")
			}
		case 5:
			if h.node("已撤销").ID != 0 && !a.zUndoBusy {
				got, _ := os.ReadFile(filepath.Join(dir, "tracked"))
				if string(got) != "dirty\n" {
					t.Errorf("undo did not restore content: %q", got)
				}
				a.uiTyping = true // The test host has no native input method.
				a.removeTab(&a.zReview.tab)
				if a.zReview != nil || a.visiblePageTab() != nil {
					t.Error("review page not closed")
				}
				loop.Quit()
				return
			}
		}
		time.AfterFunc(20*time.Millisecond, func() { loop.Post(tick) })
	}
	loop.WhenReady(tick)
	if err := loop.Run(); err != nil {
		t.Fatal(err)
	}
}
