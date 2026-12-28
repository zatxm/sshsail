package app

import "github.com/zatxm/fego/v26/ui"

// Retain only tool identifiers and outcomes. Arguments, host names, previews
// and diagnostics do not belong in a saved operation list.
type chatStep struct {
	Number int    `json:"number"`
	Tool   string `json:"tool"`
	State  string `json:"state,omitempty"`
}

type chatSteps []chatStep

const recentChatSteps = 30

func (s chatSteps) next() int {
	if len(s) == 0 {
		return 1
	}
	return s[len(s)-1].Number + 1
}

func (s *chatSteps) record(tool string, err error) {
	step := chatStep{Number: s.next(), Tool: tool}
	// Some tools hand off to a local form or a background task. The handoff
	// does not mean that the user finished the operation.
	switch tool {
	case "export_backup", "restore_backup", "restore_cloud_backup", "overwrite_cloud_backup",
		"start_recording", "open_recording", "new_host", "edit_host", "new_snippet", "edit_snippet",
		"check_updates", "restart_app", "new_terminal", "open_host":
		step.State = "started"
	}
	if err != nil {
		step.State = "failed"
		if aiCancelled(err) {
			step.State = "canceled"
		}
	}
	if len(*s) == recentChatSteps {
		copy(*s, (*s)[1:])
		*s = (*s)[:recentChatSteps-1]
	}
	*s = append(*s, step)
}

func (a *workspace) chatStepList(steps chatSteps) *ui.Element {
	if len(steps) > recentChatSteps {
		steps = steps[len(steps)-recentChatSteps:]
	}
	title := a.trf("操作记录 · %d步", steps.next()-1)
	arrow := ui.Box(sizedGlyph("right", 14)).Size(14, 14)
	button := ui.Row(arrow, ui.Text(title).Muted().FontSize(12)).Gap(4).Height(24).Label(title)
	body := ui.Column().FillWidth().Gap(6).Hidden(true)
	open := false
	button.OnClick(func() {
		open = !open
		body.Hidden(!open)
		if !open {
			arrow.Children(sizedGlyph("right", 14))
			body.Children()
			return
		}
		arrow.Children(sizedGlyph("down", 14))
		if steps[0].Number > 1 {
			body.Append(ui.Text(a.trf("仅显示最近%d步", len(steps))).Muted().FontSize(12))
		}
		for _, step := range steps {
			tool, ok := assistantTools[step.Tool]
			if !ok {
				continue
			}
			status := "已完成"
			switch step.State {
			case "started":
				status = "已发起"
			case "failed":
				status = "失败"
			case "canceled":
				status = "已取消"
			}
			name := a.trf("第%d步 · %s", step.Number, a.tr(tool.label))
			body.Append(ui.Row(ui.WrappedText(name).FontSize(12).Grow(1),
				ui.Text(a.tr(status)).FontSize(12).TextColor(a.cfg.taskColor(step.State == "", step.State == "failed"))).Gap(6).FillWidth())
		}
	})
	return ui.Column(button, body).Gap(4).FillWidth()
}
