package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"go.uber.org/zap"
)

func (a *workspace) saveZCode(finished func(error)) {
	z := &a.zCode
	if z.chatID == "" {
		z.chatID = rand.Text()
	}
	title, _, _ := strings.Cut(z.turns[0].Content, "\n")
	runes := []rune(title)
	selection := zCodeSelection{z.Directory, slices.Clone(z.Programs)}
	a.writeConversation(savedChat{ID: z.chatID, Source: z.source, Title: "ZCode · " + string(runes[:min(40, len(runes))]),
		ZCode: &selection, Turns: slices.Clone(z.turns), Updated: time.Now().UTC()}, finished)
}

func (a *workspace) zCodePicker(agents []zCodeAgent, changed func()) *ui.Element {
	theme := a.cfg.colorTheme()
	list := ui.Column().Gap(3).Padding(10).FillWidth()
	list.Append(ui.Row(ui.Text(a.tr("选择CLI")).Bold().Grow(1),
		iconButton("settings", a.tr("ZCode设置"), func() { a.closeChatPopup(); a.zCodeSettings() })).FillWidth(),
		ui.WrappedText(a.tr("主Agent负责分工和汇总，其余勾选的CLI按需参与。")).Muted().FontSize(12).FillWidth())
	var refreshRows []func()
	refresh := func() {
		for _, fn := range refreshRows {
			fn()
		}
		changed()
	}
	for _, agent := range agents {
		box := ui.Checkbox(agent.name, false).Grow(1).Clip()
		summary := ui.Text("").FontSize(12).Muted().Clip().FillWidth().Hidden(agent.path == "")
		role := ui.Text("").FontSize(12)
		button := ui.Row(role).Padding(0, 9).Height(26).Radius(10)
		button.OnClick(func() {
			if agent.path != "" {
				a.zCode.setLead(agent.program)
				refresh()
			}
		})
		refreshRows = append(refreshRows, func() {
			pos := slices.Index(a.zCode.Programs, agent.program)
			effective := a.cfg.ZCode.options(agent.program, a.zCode.overrides)
			if pos > 0 {
				lead := a.cfg.ZCode.options(a.zCode.Programs[0], a.zCode.overrides)
				effective = effective.worker()
				effective.Permission = effective.Permission.capped(lead.Permission, agent.program)
			}
			label := a.zSummary(effective)
			summary.SetText(label).TextColor(a.cfg.statusColor(effective.Permission == zFull))
			box.SetChecked(pos >= 0).Disabled(agent.path == "" && pos < 0)
			button.Disabled(agent.path == "" || pos == 0).Background(theme.Raised)
			role.TextColor(theme.Muted)
			switch {
			case agent.path == "":
				button.Background(theme.Surface)
				role.SetText(a.zCodePathStatus(agent))
			case pos == 0:
				button.Background(theme.Accent)
				role.SetText(a.tr("主Agent")).TextColor(theme.AccentText)
			default:
				role.SetText(a.tr("设为主Agent"))
			}
			button.Label(a.trf("设%s为主Agent", agent.name))
		})
		box.OnToggle(func(b bool) {
			z := &a.zCode
			z.Programs = slices.DeleteFunc(z.Programs, func(p string) bool { return p == agent.program })
			if b && agent.path != "" {
				z.Programs = append(z.Programs, agent.program)
			}
			refresh()
		})
		gear := iconButton("settings", a.trf("配置%s", agent.name), func() { a.zCodeConfigure(agent, true, changed) }).Tooltip("").Disabled(agent.path == "")
		line := ui.Row(box, button, gear).Gap(4).Height(32).FillWidth()
		list.Append(ui.Column(line, summary).Gap(1).Padding(2, 4).FillWidth())
	}
	refresh()
	return list
}

func (a *workspace) confirmZCode(t zCodeTask, start func()) {
	steps := ui.Column().Gap(9).FillWidth()
	for i, agent := range t.agents {
		role := "协作Agent"
		if i == 0 {
			role = "主Agent"
		}
		steps.Append(ui.Column(ui.Text(agent.name+" · "+a.tr(role)).Bold(),
			ui.Text(a.zSummary(agent.options)).TextColor(a.cfg.statusColor(agent.options.Permission == zFull)).FontSize(13).FillWidth().Clip().Tooltip(a.zSummary(agent.options)),
			ui.Text(agent.path).FontSize(12).Muted().Clip().Tooltip(agent.path).FillWidth()).Gap(2).FillWidth())
	}
	body := ui.Column(ui.WrappedText(t.directory).Bold().FillWidth().SelectableText(),
		ui.ScrollView(steps).Height(float32(min(4, len(t.agents))*65)).FillWidth(),
		ui.WrappedText(a.tr("主助手会收到相关对话内容，所选CLI将共享任务和执行结果，可能调用在线模型、修改文件或运行命令。仅在信任此项目时继续。")).Muted().FontSize(13).FillWidth()).Gap(14).FillWidth()
	a.showDialog(ui.Dialog(a.tr("运行ZCode任务"), body, ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("运行"), func() {
		a.doc.CloseDialog()
		start()
	})).Width(500), nil)
}

func (a *workspace) showZCode() {
	z := &a.zCode
	if z.Directory == "" && len(z.turns) == 0 && z.chatID == "" {
		z.Directory = a.cfg.ZCode.Directory
	}
	generation := a.aiGeneration
	theme := a.cfg.colorTheme()
	var agents []zCodeAgent
	history := a.chatHistoryButton(chatZCode)
	mode, _ := a.chatModeButton()
	approval := ui.Column().Hidden(true).FillWidth()
	status := ui.WrappedText("").FontSize(13).FillWidth().Hidden(true)
	notify := func(s string, failed bool) { status.TextColor(a.cfg.statusColor(failed)).SetText(s).Hidden(s == "") }
	success := func(s string) {
		status.TextColor(SuccessColor(a.cfg.colorTheme().Background)).SetText(a.tr(s)).Hidden(false)
	}
	save := iconButton("save", a.tr("保存"), nil)
	saving := false
	fresh := iconButton("plus", a.tr("新对话"), func() {
		a.zCode = zCodeSession{zCodeSelection: zCodeSelection{Directory: a.cfg.ZCode.Directory, Programs: slices.Clone(z.Programs)}}
		a.showChat()
	})
	settings := iconButton("settings", a.tr("ZCode设置"), a.zCodeSettings)
	head := a.assistantHeader(a.tr("AI"), fresh, save, history, settings)
	view := ui.Column().Gap(14).Padding(4, 6, 4, 0).FillWidth()
	// Keep a single retained transcript so expansion and text selection survive
	// appends. Follow the tail only while the reader is already there.
	scroll := ui.VirtualList(ui.VirtualListOptions{Count: 1, Selectable: func(int) bool { return false }}, func(int) *ui.Element { return view })
	scroll.ScrollToEnd()
	welcome := ui.Column(ui.Row(sizedGlyph("format-code", 20), ui.Text("ZCode").Bold().FontSize(18)).Gap(8),
		ui.WrappedText(a.tr("选择一个CLI就能提问。多助手协作时，请先选择项目目录。")).FillWidth(),
		ui.WrappedText(a.tr("主Agent可直接完成任务，也可分派子任务并汇总结果。")).Muted().FontSize(13).FillWidth()).Gap(9).Padding(16).Radius(16).Background(theme.Raised).FillWidth()
	appendTurns := func(parent *ui.Element, turns []chatTurn) {
		for _, m := range turns {
			if m.Role == "user" {
				parent.Append(a.chatQuestion(m))
			} else {
				reply := ui.Column(a.chatReply(m)).Gap(4).FillWidth()
				if m.Content != "" {
					reply.Append(ui.Row(iconButton("copy", a.tr("复制回复"), func() { a.w.SetClipboard(m.Content) })))
				}
				parent.Append(reply)
			}
		}
	}
	if len(z.turns) == 0 {
		view.Append(welcome)
	} else {
		appendTurns(view, z.turns)
	}
	folderName := ui.Text("").FontSize(13).Muted().Grow(1).Clip()
	folder := ui.Row(sizedGlyph("folder", 16), folderName).Gap(6).Padding(0, 7).Height(28).Radius(8).Grow(1).Clip().Label(a.tr("选择项目目录"))
	teamName := ui.Text("").FontSize(13).Grow(1).Clip()
	team := ui.Row(sizedGlyph("terminal", 16), teamName, sizedGlyph("down", 12)).Height(32).Gap(6).Padding(0, 8).Radius(12).Grow(1).Clip().Label(a.tr("选择CLI"))
	edit := ui.WrappedTextArea(z.draft).Label(a.tr("问题")).Placeholder(a.tr("描述项目任务")).Height(72)
	sendTheme := theme
	send := sizedIconButton("up", a.tr("发送"), 20, nil, &sendTheme).Size(34, 34).Radius(17)
	stopTheme := theme
	stopTheme.Muted = theme.AccentText
	var active *zCodeInbox
	add := ui.Button(a.tr("追加任务"), nil).Height(32).Radius(14).Hidden(true)
	stop := sizedIconButton("stop", a.tr("停止"), 16, func() {
		if a.aiCancel != nil {
			active = nil
			add.Disabled(true)
			notify(a.tr("正在停止…"), false)
			a.aiCancel()
		}
	}, &stopTheme).Size(34, 34).Radius(17).Background(theme.Accent).Hidden(true)
	info := ui.WrappedText("").Muted().FontSize(12).FillWidth().Hidden(true)
	cache := ui.Text("").Muted().FontSize(12).Hidden(true)
	var cacheTimer func()
	ready := false
	var extras *ui.Element
	var checkpoint func()
	var queued []*ui.Element
	updateSend := func() {
		disabled := !ready || a.aiCancel != nil || strings.TrimSpace(edit.Text()) == "" && len(z.skills) == 0
		bg := theme.Accent
		sendTheme.Muted = theme.AccentText
		if disabled {
			bg.A = 42
			sendTheme.Muted = theme.Text
		}
		send.Disabled(disabled).Background(bg)
		add.Disabled(active == nil)
	}
	skills, chips, onEdit := a.zSkillPicker(edit, notify, updateSend)
	clearSkills := func() {
		z.skills = nil
		chips.Children().Hidden(true)
	}
	update := func() {
		for i := range agents {
			agents[i].proxyURL = a.cfg.ProxyURL
		}
		busy := a.aiCancel != nil
		if cacheTimer != nil {
			cacheTimer()
			cacheTimer = nil
		}
		cache.Hidden(true)
		for _, button := range []*ui.Element{mode, team, folder, fresh, history, settings} {
			button.Disabled(busy)
		}
		stop.Hidden(!busy)
		add.Hidden(!busy)
		if busy {
			edit.Placeholder(a.tr("输入补充要求，点击追加任务"))
		} else {
			edit.Placeholder(a.tr("描述项目任务"))
		}
		send.Hidden(busy)
		save.Hidden(a.cfg.AI.savesChats()).Disabled(saving || busy || len(z.turns) == 0).Busy(saving)
		dir := a.tr("选择项目目录")
		if len(z.Programs) == 1 {
			dir = a.tr("ZCode工作目录")
		}
		if z.Directory != "" {
			dir = filepath.Base(z.Directory)
		}
		folderName.SetText(dir)
		folder.Tooltip(z.Directory)
		names := []string{}
		for _, id := range z.Programs {
			if i := slices.IndexFunc(agents, func(agent zCodeAgent) bool { return id == agent.program }); i >= 0 {
				names = append(names, agents[i].name)
			}
		}
		label := a.tr("选择CLI")
		if len(names) > 0 {
			label = names[0]
			if model := a.cfg.ZCode.options(z.Programs[0], z.overrides).Model; model != "" {
				label += " · " + model
			}
			if len(names) > 1 {
				label = fmt.Sprintf("%s +%d", label, len(names)-1)
			}
		}
		team.Tooltip(strings.Join(names, " · "))
		teamName.SetText(label)
		task, err := a.cfg.ZCode.task(z.zCodeSelection, agents, z.overrides)
		ready = err == nil
		if ready && task.defaultDir {
			folder.Tooltip(task.directory)
		}
		updateSend()
		hint := ""
		switch {
		case !slices.ContainsFunc(agents, func(agent zCodeAgent) bool { return agent.path != "" }):
			hint = a.tr("请在 ZCode 设置中点击助手旁的铅笔，查找或选择程序。")
		case err != nil && len(z.Programs) > 0:
			hint = a.tr(err.Error())
		case ready && len(z.turns) > 0 && z.source != task.source():
			hint = a.tr("项目已更改，下次发送将开始新对话。")
		case ready && !busy && len(z.turns) > 0:
			task.showSecrets = a.cfg.AI.ShowSecrets
			r, _ := z.lastLead(task.agents[0].program)
			if r != nil && r.Cache.Until > 0 && r.ReuseKey == task.reuseKey() {
				cacheTimer = a.zCacheClock(cache, r.Cache.Until, generation)
			}
			if last := z.turns[len(z.turns)-1].ZCodeRun; last != nil && last.Lead != "" && last.Lead != task.agents[0].program {
				hint = a.trf("切换到%s后，将共享本对话的相关内容。", task.agents[0].name)
			}
		}
		info.Hidden(hint == "" || busy).SetText(hint)
	}
	a.aiPaneContext = update
	refreshAgents := func() {
		if generation != a.aiGeneration {
			return
		}
		agents = a.cfg.ZCode.agents()
		height := float32(97 + 39*len(agents))
		for _, agent := range agents {
			if agent.path != "" {
				height += 17
			}
		}
		a.bindChatPicker(team, height, func() *ui.Element {
			return a.zCodePicker(agents, update)
		})
		update()
	}
	refreshAgents()
	folder.OnClick(func() {
		a.pickZCodeFolder(z.Directory, func(dir string) {
			if generation == a.aiGeneration && a.aiCancel == nil {
				if dir != z.Directory {
					clearSkills()
					z.overrides = nil
				}
				z.Directory = dir
				notify("", false)
				update()
			}
		})
	})
	save.OnClick(func() {
		if saving || a.aiCancel != nil || len(z.turns) == 0 {
			return
		}
		saving = true
		update()
		a.saveZCode(func(err error) {
			if generation != a.aiGeneration {
				return
			}
			saving = false
			update()
			if err != nil {
				notify(a.tr(err.Error()), true)
			} else {
				success("已保存")
			}
		})
	})
	edit.OnChange(onEdit)
	add.OnClick(func() {
		text, skill := zSkillPrompt(z.skills, strings.TrimSpace(edit.Text()))
		if active == nil || a.aiCancel == nil || generation != a.aiGeneration {
			return
		}
		if text == "" {
			notify(a.tr("请先在输入框填写要追加的任务"), false)
			return
		}
		if len(text) > 8192 {
			notify(a.tr("问题过长"), true)
			return
		}
		if !a.cfg.AI.ShowSecrets {
			text = redactSensitive(text)
		}
		if !active.addWithSkill(text, skill) {
			notify(a.tr("暂时无法追加，请在本次任务结束后发送"), true)
			return
		}
		state := ui.Text(a.tr("已排队")).Muted().FontSize(12)
		queued = append(queued, state)
		extras.Append(a.chatQuestion(chatTurn{Role: "user", Content: text}), state)
		scroll.ScrollToEnd()
		checkpoint()
		clearSkills()
		edit.SetText("")
		z.draft = ""
		updateSend()
		success("已追加，等待主Agent处理")
	})
	send.OnClick(func() {
		a.closeChatPopup()
		if !ready || a.aiCancel != nil || generation != a.aiGeneration {
			return
		}
		task, err := a.cfg.ZCode.task(z.zCodeSelection, agents, z.overrides)
		if err != nil {
			notify(a.tr(err.Error()), true)
			return
		}
		task.question, task.skillText = zSkillPrompt(z.skills, strings.TrimSpace(edit.Text()))
		if task.question == "" {
			return
		}
		if len(task.question) > 65536 {
			notify(a.tr("问题过长"), true)
			return
		}
		task.showSecrets = a.cfg.AI.ShowSecrets
		if !task.showSecrets {
			task.question = redactSensitive(task.question)
		}
		task.language = a.cfg.language()
		start := func() {
			if a.zUndoBusy {
				notify(a.tr("正在撤销，请稍后再试"), true)
				return
			}
			if generation != a.aiGeneration || a.aiCancel != nil || a.isLocked() || !a.cfg.ZCode.Enabled {
				return
			}
			if !task.defaultDir && !isZCodeDir(task.directory) {
				notify(a.tr("项目目录不可用，请重新选择"), true)
				return
			}
			source := task.source()
			if source != z.source {
				if len(z.turns) > 0 && zResumeRequest(task.question) {
					notify(a.tr("项目已更改，请切回原项目后继续"), true)
					return
				}
				z.turns = nil
				z.chatID = ""
				z.legacySource = ""
				z.source = source
			}
			question := chatTurn{Role: "user", Content: task.question}
			task.approvals = a.zCodeApprovalCard(approval, generation)
			now := time.Now()
			task.live = &zCodeLive{start: now, last: now, persist: a.cfg.AI.savesChats(), cacheMinutes: a.cfg.ZCode.CacheMinutes}
			task.recoverTurn(z)
			clearSkills()
			edit.SetText("")
			z.draft = ""
			notify("", false)
			if len(z.turns) == 0 {
				a.resetChatLayout()
				view.Children()
			}
			before := len(a.aiQuestions)
			stage := ui.Column().Gap(6).FillWidth()
			extras = ui.Column().Gap(6).FillWidth()
			active = task.inbox
			queued = nil
			live := ui.Column().Gap(7).FillWidth()
			current := ui.Column(a.chatQuestion(question), live, stage, extras).Gap(9).FillWidth()
			view.Append(current)
			scroll.ScrollToEnd()
			refresh := a.zCodeProgress(stage)
			checkpoint = a.runZCodeTask(task, question, live, scroll, func(e zCodeEvent) {
				if e.index < 0 {
					for _, state := range queued[:min(e.accepted, len(queued))] {
						state.SetText(a.tr("已交给主Agent"))
					}
					if e.accepted == len(queued) {
						notify("", false)
					}
					return
				}
				follow := scroll.AtEnd()
				refresh(e)
				if follow {
					scroll.ScrollToEnd()
				}
			}, func() {
				active = nil
				if theme != a.cfg.colorTheme() || task.language != a.cfg.language() {
					a.showChat()
					return
				}
				notify("", false)
				follow := scroll.AtEnd()
				a.aiQuestions = a.aiQuestions[:before]
				current.Children().Gap(14)
				appendTurns(current, z.turns[len(z.turns)-2:])
				if follow {
					scroll.ScrollToEnd()
				}
				refreshAgents()
			})
		}
		if a.cfg.ZCode.SkipConfirmation {
			start()
		} else {
			a.confirmZCode(task, start)
		}
	})
	field := ui.InputGroup(edit, nil, nil).FillWidth().Border(theme.Surface).Background(theme.Surface).Radius(18)
	tools := ui.Row(team, skills, add, stop, send).Gap(6).Padding(0, 5).FillWidth()
	composer := ui.Column(chips, field, tools).Padding(6, 5, 10, 5).Gap(2).Radius(24).FillWidth().Border(theme.Border).Background(theme.Surface)
	footer := ui.Column(info, ui.Row(mode, folder, cache).Gap(5).FillWidth(), composer).Gap(5).FillWidth()
	a.setAssistantPanel("chat", ui.Column(head, scroll.Element.Grow(1).FillWidth(), status, approval, footer).Padding(10).Gap(8).Fill())
	update()
}

// UI updates are scoped to the pane that started this task. The worker only
// receives immutable task data, never the active terminal or API credentials.
func (a *workspace) runZCodeTask(task zCodeTask, question chatTurn, live *ui.Element, scroll *ui.VirtualListView, progress func(zCodeEvent), finished func()) func() {
	ctx, cancel := context.WithCancel(a.ctx)
	a.aiCancel = cancel
	a.aiPolicyStopped = false
	a.aiPaneContext()
	generation := a.aiGeneration
	started := task.live.start
	initial := task.live.record
	pending := chatTurn{Role: "assistant", Interrupted: true, ZCodeRun: &initial, Notice: a.tr("任务已中断，发送「继续」可接着执行")}
	a.zCode.turns = append(a.zCode.turns, question, pending)
	save := func() {
		q := question
		extra, _ := task.inbox.read(0, false)
		for _, msg := range extra {
			q.Content += "\n\n" + a.tr("追加任务") + " · " + msg
		}
		pending.ElapsedMS = max(1, time.Since(started).Milliseconds())
		a.zCodeCheckpoint(q, pending)
	}
	save()
	a.watchZCode(ctx, task.live, live, scroll, generation, func(r *zCodeRecord, text string) {
		pending.ZCodeRun, pending.Content = r, text
		save()
	})
	go func() {
		result, err := task.runWithChanges(ctx, func(e zCodeEvent) {
			if e.job.State == "failed" {
				zap.L().Warn("ZCode subtask failed", zap.String("cli", e.job.Agent), zap.Int("round", e.job.Round), zap.Int("session", e.job.Session), zap.String("error", e.job.Report))
			}
			a.post(func() {
				if generation == a.aiGeneration && ctx.Err() == nil && a.aiPaneOpen {
					if e.index >= 0 {
						if e.index > len(pending.ZCodeJobs) {
							return
						}
						if e.index == len(pending.ZCodeJobs) {
							pending.ZCodeJobs = append(pending.ZCodeJobs, e.job)
						} else {
							pending.ZCodeJobs[e.index] = e.job
						}
						if !e.job.pending() {
							save()
						}
					}
					progress(e)
				}
			})
		})
		elapsed := time.Since(started)
		agent := task.agents[0]
		if err != nil && !errors.Is(err, context.Canceled) {
			zap.L().Warn("ZCode", zap.String("cli", agent.program), zap.Duration("elapsed", elapsed), zap.String("error", aiFailureMessage(err)))
		}
		a.post(func() {
			cancel()
			if generation != a.aiGeneration {
				return
			}
			a.aiCancel = nil
			for _, extra := range result.additions {
				question.Content += "\n\n" + a.tr("追加任务") + " · " + extra
			}
			record, partial, _, _ := task.live.snapshot(0)
			turn := chatTurn{Role: "assistant", ZCodeRun: &record, ZCodeJobs: result.jobs, Changes: result.changes, Content: result.answer, ElapsedMS: max(1, elapsed.Milliseconds())}
			for _, j := range result.jobs {
				if j.State == "deferred" && turn.Notice == "" {
					turn.Notice = a.tr("部分改动未合并，请在子任务记录中查看恢复补丁")
				}
				if j.State == "failed" {
					turn.Failed = true
					turn.Notice = a.tr("部分子任务失败，请查看子任务记录")
					if j.Recovery != "" {
						turn.Notice = a.tr("部分改动未合并，请在子任务记录中查看恢复补丁")
						break
					}
				}
			}
			if err != nil {
				turn.Interrupted = true
				if turn.Content == "" {
					turn.Content = partial
				}
				message := a.tr(aiFailureMessage(err))
				if errors.Is(err, context.Canceled) {
					message = a.tr("已停止")
				} else {
					turn.Failed = true
				}
				turn.Notice = agent.name + " · " + message
				if turn.Content == "" {
					turn.Content, turn.Notice = turn.Notice, ""
				}
			}
			if result.changeFailed {
				turn.Notice = strings.TrimSpace(turn.Notice + "\n" + a.tr(errZChangeSave.Error()))
			}
			a.zCodeCheckpoint(question, turn)
			if !a.aiPaneOpen {
				a.releaseAssistantView()
				return
			}
			finished()
		})
	}()
	return save
}
