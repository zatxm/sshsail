package app

import (
	"encoding/json"
	"errors"
	"time"
)

func (a *workspace) assistantRecording(name string, d *assistantDispatch) (string, error) {
	if a.closed || a.isLocked() {
		return "", errors.New("工作区已锁定")
	}
	if a.fileDialogOpen && (name == "start_recording" || name == "open_recording") {
		return "", errors.New("请先关闭当前弹窗")
	}
	if name == "open_recording" {
		a.openRecording(nil)
		return a.tr("请在本机选择要回放的录制文件"), nil
	}
	target := a.aiTarget
	if !a.canChooseTerminal(target, "recording_status") {
		return "", errors.New("请先选择终端连接")
	}
	t := target.term
	switch name {
	case "recording_status":
		status := struct {
			Recording      bool
			ElapsedSeconds int64
			Bytes          int
		}{}
		if r := t.recording; r != nil {
			status.Recording = true
			status.ElapsedSeconds = max(0, int64(time.Since(r.wall)/time.Second))
			status.Bytes = r.bytes
		}
		data, err := json.Marshal(status)
		return string(data), err
	case "start_recording":
		if t.recording != nil {
			return "", errors.New("该终端已在录制")
		}
		if !a.canChooseTerminal(target, name) {
			return "", errors.New("请切换到已连接且未录制的终端")
		}
		generation := a.aiGeneration
		a.pickRecordingPath(t, func() bool { return generation == a.aiGeneration && a.aiTarget == target })
		return a.tr("请选择保存位置，确认后将录制终端和键盘输入"), nil
	case "stop_recording":
		if t.recording == nil {
			return "", errors.New("该终端未在录制")
		}
		d.job = newOperationReceipt()
		t.finishRecording(d.job)
		return a.tr("已停止录制，正在保存文件"), nil
	}
	return "", errors.New("助手请求了不支持的工具")
}
