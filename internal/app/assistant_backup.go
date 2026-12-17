package app

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// Report only typed outcomes. UI text may contain conflict keys, paths or server errors.
type backupOutcome struct {
	Operation, Result string
	At                time.Time
	ConflictCategory  string `json:",omitempty"`
}

func (a *workspace) recordBackupOutcome(mode string, p syncPrefs, err error) {
	if p.ID != "" && p != a.cfg.activeSync() {
		return
	}
	outcome := backupOutcome{Operation: mode, Result: "success", At: time.Now().Truncate(time.Second)}
	if err != nil {
		outcome.Result = "failed"
		if key, ok := strings.CutPrefix(err.Error(), "同步冲突 · "); ok {
			outcome.Result = "conflict"
			outcome.ConflictCategory = backupCategory(key)
		}
	}
	switch mode {
	case "auto", "sync":
		a.lastSync = outcome
	case "export", "restore", "remote", "overwrite":
		a.lastBackup = outcome
	}
}

func (a *workspace) assistantBackupStatus() (string, error) {
	p := a.cfg.activeSync()
	status := struct {
		Provider             string
		AutoSync             bool
		Selected             []string
		Busy                 bool
		Operation            string        `json:",omitempty"`
		ConnectionTest       string        `json:",omitempty"`
		LastSync, LastBackup backupOutcome `json:",omitzero"`
	}{Selected: []string{}, Busy: a.backupBusy, LastSync: a.lastSync, LastBackup: a.lastBackup}
	if p.ID != "" && slices.Contains(syncKinds, p.Kind) {
		status.Provider, status.AutoSync = p.Kind, p.AutoRef != ""
		if probe := a.syncTests[p.ID]; probe != nil && probe.target == p {
			switch {
			case !probe.done:
				status.ConnectionTest = "running"
			case probe.err != nil:
				status.ConnectionTest = "failed"
			default:
				status.ConnectionTest = "success"
			}
		}
	}
	if a.backupBusy {
		status.Operation = a.backupMode
	}
	for _, section := range backupSections {
		if a.cfg.BackupScope.enabled(section.id) {
			status.Selected = append(status.Selected, a.tr(section.title))
		}
	}
	data, err := json.Marshal(status)
	return string(data), err
}

func (a *workspace) assistantBackup(c assistantCall, d *assistantDispatch) (string, error) {
	if a.isLocked() || a.closed {
		return "", errors.New("工作区已锁定")
	}
	if c.name == "backup_status" {
		return a.assistantBackupStatus()
	}
	if a.backupRevision != c.backupRevision {
		return "", errors.New("同步服务或备份内容已变更，请重新操作")
	}
	if a.backupBusy {
		return "", errors.New("已有备份或同步任务正在运行")
	}
	if a.fileDialogOpen {
		return "", errors.New("请先关闭当前弹窗")
	}
	if c.name == "export_backup" || c.name == "restore_backup" {
		mode := "export"
		if c.name == "restore_backup" {
			mode = "restore"
		}
		a.backupPassword(mode, syncPrefs{})
		return a.tr("请在本机输入备份密码并选择文件"), nil
	}
	p := a.cfg.activeSync()
	if p.ID == "" || !slices.Contains(syncKinds, p.Kind) {
		return "", errors.New("请先启用同步服务")
	}
	if c.provider != "" && c.provider != p.Kind {
		return "", errors.New("指定的服务不是当前启用的同步服务")
	}
	switch c.name {
	case "test_sync_service":
		a.backupPage()
		probe := a.testSync(p)
		if probe == nil {
			return "", errors.New("任务未启动，请查看备份和同步页面")
		}
		if probe.receipt == nil {
			probe.receipt = newOperationReceipt()
		}
		d.job = probe.receipt
		return a.tr("正在测试当前同步服务"), nil
	case "overwrite_cloud_backup":
		a.confirmCloudOverwrite(p)
		return a.tr("请确认是否覆盖云端备份"), nil
	case "sync_now":
		a.backupPage()
		d.job = newOperationReceipt()
		if p.PassRef == "" {
			a.promptBackupPassword("sync", p, d.job)
			return a.tr("请在本机输入备份密码"), nil
		}
		a.runBackup("sync", "", "", p, "", d.job)
		return a.tr("已开始同步，请在备份和同步页面查看结果"), nil
	case "restore_cloud_backup":
		a.backupPage()
		a.remoteBackupAction("remote", p)
		if p.PassRef == "" {
			return a.tr("请在本机输入备份密码"), nil
		}
		if !a.backupBusy {
			return "", errors.New("任务未启动，请查看备份和同步页面")
		}
		return a.tr("正在读取云端备份，恢复前需确认"), nil
	}
	return "", errors.New("助手请求了不支持的工具")
}
