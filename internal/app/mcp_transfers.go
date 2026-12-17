package app

import (
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/ncruces/zenity"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sftpclient"
)

func withinTransferRoot(name string, roots []string) bool {
	target, e := filepath.EvalSymlinks(name)
	if e != nil {
		return false
	}
	for _, root := range roots {
		base, e := filepath.EvalSymlinks(root)
		if e != nil {
			continue
		}
		rel, e := filepath.Rel(base, target)
		if e == nil && (rel == "." || filepath.IsLocal(rel)) {
			return true
		}
	}
	return false
}

func firstTransferDir(dirs ...string) string {
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	return ""
}

func (a *workspace) transferRootRows() []*ui.Element {
	save := func(roots []string) {
		s := a.cfg
		s.MCP.Roots = roots
		if a.savePreferences(s) {
			a.mcpPage()
		}
	}
	label := a.tr("SFTP允许传输的本地目录")
	add := func() {
		// An empty start lets the desktop restore a previously deleted folder.
		home, _ := os.UserHomeDir()
		cwd, _ := os.Getwd()
		start := firstTransferDir(home, cwd)
		if start == "" {
			a.noticeError("无法打开本地目录")
			return
		}
		a.filePicker(label, a.tr("选择"), start, false, func(root string) {
			root, e := filepath.EvalSymlinks(root)
			if e != nil {
				a.noticeError(e.Error())
				return
			}
			if firstTransferDir(root) == "" {
				a.noticeError("请选择目录")
				return
			}
			if !slices.Contains(a.cfg.MCP.Roots, root) {
				save(append(slices.Clone(a.cfg.MCP.Roots), root))
			}
		}, zenity.Directory())
	}
	rows := []*ui.Element{settingsRow("folder-item", label, iconButton("plus", a.tr("添加目录"), add))}
	for _, root := range a.cfg.MCP.Roots {
		remove := iconButton("trash", a.tr("移除目录"), func() {
			save(slices.DeleteFunc(slices.Clone(a.cfg.MCP.Roots), func(v string) bool { return v == root }))
		})
		rows = append(rows, ui.Row(ui.Text(root).Clip().Tooltip(root).Grow(1), remove).Gap(10).Padding(0, 18, 0, 48).Height(44).FillWidth())
	}
	return rows
}
func (a *workspace) sharedBrowser() *browser {
	b := a.fileView
	if b == nil || b.owner == nil || !b.visible() || b.owner != a.active || b.dir == "" || b.worker == nil || !slices.Contains(a.cfg.MCP.Hosts, mcpHostID(b.profile)) {
		return nil
	}
	return b
}
func (a *workspace) mcpFiles(name string) (any, int, string) {
	b := a.sharedBrowser()
	if b == nil {
		return nil, -32602, "Open the shared host's SFTP panel first"
	}
	if name == "sftp_list" {
		list := make([]map[string]any, 0, min(len(b.shown), 512))
		for _, e := range b.shown[:min(len(b.shown), 512)] {
			list = append(list, map[string]any{"name": e.Name, "directory": e.IsDir(), "size": e.Size})
		}
		return mcpContent(map[string]any{"host": b.profile.Name, "directory": b.dir, "entries": list})
	}
	if len(a.cfg.MCP.Roots) == 0 || a.fileDialogOpen || a.currentDialog() != nil {
		return nil, -32001, "File selection unavailable"
	}
	service, dir := a.mcp, b.dir
	allowed := func(file string) bool {
		return !a.isLocked() && a.cfg.MCP.allowsTool(name) && a.mcp == service && a.sharedBrowser() == b && dir == b.dir && withinTransferRoot(file, a.cfg.MCP.Roots)
	}
	base := firstTransferDir(a.cfg.MCP.Roots...)
	if base == "" {
		return nil, -32001, "No available local SFTP folder. Check the MCP transfer folders in Settings."
	}
	if name == "sftp_request_upload" {
		a.filePicker(a.tr("选择上传文件")+" · "+b.profile.Name+" · "+dir, a.tr("上传"), base, false, func(local string) {
			st, e := os.Stat(local)
			if !allowed(local) || e != nil || !st.Mode().IsRegular() {
				a.noticeError("请选择允许目录中的普通文件")
				return
			}
			_, ok := b.worker.QueueUpload(local, path.Join(dir, filepath.Base(local)), false, sftpclient.ExistingFail)
			b.queued(ok)
		})
	} else {
		entries := b.selection()
		if len(entries) != 1 || entries[0].IsDir() {
			return nil, -32602, "Select one file in the SFTP panel"
		}
		item := entries[0]
		dest := sftpclient.SafeLocalName(item.Name)
		if !filepath.IsLocal(dest) || filepath.Base(dest) != dest {
			return nil, -32602, "Invalid file"
		}
		a.filePicker(a.tr("选择下载目录")+" · "+b.profile.Name+" · "+item.Name, a.tr("下载"), base, false, func(local string) {
			if !allowed(local) {
				a.noticeError("请选择允许的本地目录")
				return
			}
			_, ok := b.worker.QueueDownload(path.Join(dir, item.Name), filepath.Join(local, dest), false, sftpclient.ExistingFail)
			b.queued(ok)
		}, zenity.Directory())
	}
	return mcpContent("Awaiting the user's local file selection")
}
