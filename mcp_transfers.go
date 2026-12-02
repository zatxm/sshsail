package main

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
func (a *workspace) transferRoots() *ui.Element {
	save := func(roots []string) {
		s := a.cfg
		s.MCP.Roots = roots
		if a.savePreferences(s) {
			a.mcpPage()
		}
	}
	add := func() {
		a.filePicker(a.tr("允许传输的本地目录"), a.tr("选择"), "", false, func(root string) {
			root, e := filepath.EvalSymlinks(root)
			if e != nil {
				a.notice(e.Error())
				return
			}
			if !slices.Contains(a.cfg.MCP.Roots, root) {
				save(append(slices.Clone(a.cfg.MCP.Roots), root))
			}
		}, zenity.Directory())
	}
	rows := []*ui.Element{settingsRow("folder-item", a.tr("允许传输的本地目录"), iconButton("plus", a.tr("添加目录"), add))}
	for _, root := range a.cfg.MCP.Roots {
		rows = append(rows, settingsRow("folder-item", root, iconButton("trash", a.tr("移除目录"), func() {
			save(slices.DeleteFunc(slices.Clone(a.cfg.MCP.Roots), func(v string) bool { return v == root }))
		})))
	}
	return mcpSection(a.tr("SFTP传输"), rows...)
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
	base := a.cfg.MCP.Roots[0]
	if name == "sftp_request_upload" {
		a.filePicker(a.tr("选择上传文件")+" · "+b.profile.Name+" · "+dir, a.tr("上传"), base, false, func(local string) {
			st, e := os.Stat(local)
			if !allowed(local) || e != nil || !st.Mode().IsRegular() {
				a.notice("请选择允许目录中的普通文件")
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
				a.notice("请选择允许的本地目录")
				return
			}
			_, ok := b.worker.QueueDownload(path.Join(dir, item.Name), filepath.Join(local, dest), false, sftpclient.ExistingFail)
			b.queued(ok)
		}, zenity.Directory())
	}
	return mcpContent("Awaiting the user's local file selection")
}
