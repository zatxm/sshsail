package app

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// Use the same journal as the host tree so nested hosts and linked notes move together.
func (a *workspace) assistantHostFolder(c assistantCall, d *assistantDispatch) (string, error) {
	old, dest := c.folder, c.destination
	if c.name == "create_host_folder" {
		old, dest = "", c.folder
	}
	if old != "" && (!validNoteFolder(old) || !a.cfg.hasHostGroup(old)) {
		return "", errors.New("目录已变更，请重新选择")
	}
	if c.name == "delete_host_folder" {
		a.deleteHostGroup(old, a.newAssistantReview(d, nil))
		return "", nil
	}
	if !validNoteFolder(dest) || dest == "" || old == dest {
		return "", errors.New("请输入有效的目录名称")
	}
	path, err := childGroup(folderParent(dest), groupLeaf(dest))
	if err != nil {
		return "", err
	}
	if path != dest {
		return "", errors.New("请输入有效的目录名称")
	}
	if a.notes != nil && !a.notes.flush() {
		return "", errors.New("笔记正在编辑，请稍后重试")
	}
	s, err := persistHostGroup(old, dest, false)
	if err != nil {
		return "", err
	}
	a.refreshHostGroup(s, old, dest, false)
	if old == "" {
		return a.trf("已新建主机目录「%s」", dest), nil
	}
	return a.trf("主机目录「%s」已改为「%s」", old, dest), nil
}

var chatSnippetKinds = map[string]string{"command": "命令", "script": "Shell脚本"}

// Never expose script contents, local upload paths or managed file names when listing.
func (s Settings) assistantSnippetList(c assistantCall) (string, error) {
	folders := s.SnippetGroups
	if c.folder != "" {
		if c.folder != "/" && !slices.Contains(folders, c.folder) {
			return "", errors.New("目录已变更，请重新选择")
		}
		folders = []string{c.folder}
	}
	filter := strings.ToLower(c.filter)
	type entry struct{ Name, Folder, Kind string }
	items := []entry{}
	for _, v := range s.Snippets {
		item := entry{v.Name, v.Group, "command"}
		if item.Folder == "" {
			item.Folder = "/"
		}
		if v.ShellScript {
			item.Kind = "script"
		}
		if c.folder != "" && item.Folder != c.folder || c.snippetKind != "" && c.snippetKind != item.Kind {
			continue
		}
		if filter != "" && !strings.Contains(strings.ToLower(item.Name), filter) {
			continue
		}
		items = append(items, item)
	}
	result := map[string]any{"snippets": items}
	if c.folder != "" || filter == "" && c.snippetKind == "" {
		result["folders"] = append([]string{}, folders...)
	}
	data, _ := json.Marshal(result)
	if len(data) > 64<<10 {
		return "", errors.New("指令集过多，请按名称、目录或类型筛选")
	}
	return string(data), nil
}

func (s Settings) assistantSnippetIndex(c assistantCall) (int, error) {
	index := -1
	folder := c.folder
	if folder == "/" {
		folder = ""
	}
	for i, v := range s.Snippets {
		if v.Name != c.snippetName || c.folder != "" && folder != v.Group {
			continue
		}
		if index >= 0 {
			return -1, errors.New("存在同名指令集，请指定目录")
		}
		index = i
	}
	if index < 0 {
		return -1, errors.New("未找到对应的指令集")
	}
	return index, nil
}

func (a *workspace) assistantSnippet(c assistantCall, d *assistantDispatch) (string, error) {
	switch c.name {
	case "list_snippets":
		return a.cfg.assistantSnippetList(c)
	case "delete_snippet_folder":
		if err := a.cfg.checkEmptySnippetGroup(c.folder); err != nil {
			return "", err
		}
		a.deleteSnippetGroup(c.folder, a.newAssistantReview(d, nil))
		return "", nil
	case "create_snippet_folder", "rename_snippet_folder":
		old, next := "", c.folder
		if c.name == "rename_snippet_folder" {
			old, next = c.folder, c.destination
		}
		if err := a.saveSnippetGroup(old, next); err != nil {
			return "", err
		}
		if old != "" {
			return a.trf("指令集目录「%s」已改为「%s」", old, next), nil
		}
		return a.trf("已新建指令集目录「%s」", next), nil
	}
	i, err := a.cfg.assistantSnippetIndex(c)
	if err != nil {
		return "", err
	}
	v := a.cfg.Snippets[i]
	switch c.name {
	case "read_snippet":
		if len(v.Command) > 32<<10 {
			return "", errors.New("指令集正文超过32KiB，请选取部分内容发送")
		}
		return v.Command, nil
	case "rename_snippet", "move_snippet":
		return a.organizeSnippet(c, v)
	case "edit_snippet":
		a.snippetForm(i, v)
		return a.trf("已打开：%s", c.title(a.cfg.Language)), nil
	case "delete_snippet":
		a.confirmDeleteSnippet(v, a.newAssistantReview(d, nil))
		return "", nil
	case "prepare_script_batch":
		if !v.ShellScript {
			return "", errors.New("批量运行仅支持Shell脚本")
		}
		if a.scriptBatch != nil && a.scriptBatch.running || a.scriptPanel != nil && a.scriptPanel.run.cancel != nil {
			return "", errors.New("请先结束正在运行的脚本")
		}
		if len(batchScriptHosts(a.cfg.Hosts)) == 0 {
			return "", errors.New("没有可批量运行脚本的主机")
		}
		a.reviewScriptBatch(v, a.newAssistantReview(d, nil))
		if a.currentDialog() == nil {
			return "", errors.New("无法打开批量运行窗口")
		}
		return a.trf("已选中脚本「%s」，请选择主机并确认运行", v.Name), nil
	case "prepare_snippet":
		// The model only selects an existing item. The local picker owns execution,
		// parameter expansion, destination selection and any upload prompts.
		target := a.aiTarget
		if !a.validChatTarget(target) || !target.term.active() || target.term.ctx.Err() != nil {
			return "", errors.New("请先选择当前终端连接")
		}
		if !target.term.canSendSnippet() {
			return "", errors.New("目标终端正忙或已断开")
		}
		a.showSnippetPicker(target.term, i, a.newAssistantReview(d, target.term))
		return a.trf("已选中「%s」，请在「%s」确认运行", v.Name, a.chatTargetName(target)), nil
	}
	return "", errors.New("助手请求了不支持的工具")
}

func (a *workspace) organizeSnippet(c assistantCall, old snippet) (string, error) {
	next := old
	if c.name == "move_snippet" {
		next.Group = c.destination
		if next.Group == "/" {
			next.Group = ""
		}
	} else {
		next.Name = strings.TrimSpace(c.destination)
	}
	s, err := updateSettings(func(s *Settings) error {
		i, err := s.assistantSnippetIndex(c)
		if err != nil {
			return err
		}
		if s.Snippets[i] != old {
			return errors.New("指令集已变更，请重新选择")
		}
		if next.Group != "" && !slices.Contains(s.SnippetGroups, next.Group) {
			return errors.New("目录已变更，请重新选择")
		}
		for j, v := range s.Snippets {
			if i != j && v.Name == next.Name && v.Group == next.Group {
				return errors.New("目录内已存在同名命令")
			}
		}
		s.Snippets[i] = next
		return nil
	})
	if err != nil {
		return "", err
	}
	a.cfg = s
	delete(a.collapsedSnippets, next.Group)
	a.refreshControlRows()
	if c.name == "move_snippet" {
		return a.trf("已移动指令集「%s」到「%s」", old.Name, c.destination), nil
	}
	return a.trf("指令集「%s」已改名为「%s」", old.Name, next.Name), nil
}
