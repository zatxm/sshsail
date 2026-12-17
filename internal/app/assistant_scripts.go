package app

import (
	"encoding/json"
	"errors"
)

func (r *assistantReview) dismissRun() {
	r.take().finish("已取消，未运行指令集", true)
}

func (r *assistantReview) readyToRun() bool {
	if r.active() {
		return true
	}
	r.take().finish("对话或会话已变更，未运行指令集", true)
	return false
}

// This report deliberately excludes names, output, prompts, paths, and raw
// errors. It describes the workspace's latest script panel, not a shell tab.
type scriptReport struct {
	Mode      string
	State     string
	ExitCode  *int `json:",omitempty"`
	Total     int  `json:",omitempty"`
	Succeeded int  `json:",omitempty"`
	Failed    int  `json:",omitempty"`
	Canceled  int  `json:",omitempty"`
}

func (a *workspace) scriptStatus() scriptReport {
	if b := a.scriptBatch; b != nil {
		s := scriptReport{Mode: "batch", State: "finished", Total: len(b.hosts), Succeeded: b.succeeded, Failed: b.failed, Canceled: b.canceled}
		if b.running {
			s.State = "running"
		}
		return s
	}
	if panel := a.scriptPanel; panel != nil {
		run := &panel.run
		if run.done {
			return run.summary
		}
		s := scriptReport{Mode: "single", State: "starting"}
		switch {
		case panel.refreshSetup != nil && run.uploading:
			s.State = "awaiting_directory_choice"
		case panel.refreshSetup != nil:
			s.State = "awaiting_folder"
		case run.uploading:
			s.State = "uploading"
		case run.send != nil:
			s.State = "running"
		}
		return s
	}
	return scriptReport{Mode: "none", State: "none"}
}

func (a *workspace) assistantScriptPanel(name string) (string, error) {
	s := a.scriptStatus()
	if name == "script_status" {
		data, err := json.Marshal(s)
		return string(data), err
	}
	if s.Mode == "none" {
		return "", errors.New("暂无脚本运行记录")
	}
	a.setScriptPaneVisible(true)
	return a.tr("已打开脚本运行面板"), nil
}

func scriptExitCode(err error) *int {
	var remote interface{ ExitStatus() int }
	var local interface{ ExitCode() int }
	var code int
	switch {
	case err == nil:
	case errors.As(err, &remote):
		code = remote.ExitStatus()
	case errors.As(err, &local):
		code = local.ExitCode()
	default:
		return nil
	}
	if code < 0 {
		return nil
	}
	return &code
}

func scriptCompletion(err error, stopped, upload bool) scriptReport {
	s := scriptReport{Mode: "single"}
	switch {
	case stopped && upload:
		s.State = "upload_canceled"
	case stopped:
		s.State = "stopped"
	case upload:
		s.State = "upload_failed"
	case err != nil:
		s.State = "failed"
		s.ExitCode = scriptExitCode(err)
	default:
		s.State = "succeeded"
		s.ExitCode = scriptExitCode(nil)
	}
	return s
}

func (s scriptReport) receipt(a *workspace) (string, bool) {
	switch s.State {
	case "succeeded":
		return a.tr("脚本执行成功"), false
	case "stopped":
		return a.tr("脚本已停止"), true
	case "upload_canceled":
		return a.tr("已取消上传，脚本未运行"), true
	case "upload_failed":
		return a.tr("上传失败，脚本未运行，请查看脚本运行面板"), true
	case "failed":
		if s.ExitCode != nil {
			return a.trf("脚本执行失败（退出码 %d）", *s.ExitCode), true
		}
	}
	return a.tr("脚本执行失败，请查看脚本运行面板"), true
}
