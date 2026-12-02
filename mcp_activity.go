package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/filelock"
	"go.uber.org/zap"
)

const mcpRetention = 30 * 24 * time.Hour

// Readers, appenders and pruning share the lock with older desktop versions.
func mcpLogLines(file string) ([]string, error) {
	lock, err := filelock.Acquire(file+".lock", filelock.Write)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	b, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	lines := strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
	before := len(lines)
	cutoff := time.Now().Add(-mcpRetention).Format(time.DateTime)
	lines = slices.DeleteFunc(lines, func(line string) bool { return len(line) < len(cutoff) || line[:len(cutoff)] < cutoff })
	if len(lines) < before {
		if len(lines) == 0 {
			err = os.Remove(file)
		} else {
			err = writeAtomic(file, strings.NewReader(strings.Join(lines, "\n")+"\n"))
		}
	}
	return lines, err
}

func pruneMCPActivity(dir string) {
	if _, err := mcpLogLines(filepath.Join(dir, "mcp-activity.log")); err != nil {
		zap.L().Warn("清理MCP调用记录失败", zap.Error(err))
	}
}

func editMCPLog(dir, line string) error {
	file := filepath.Join(dir, "mcp-activity.log")
	lock, err := filelock.Acquire(file+".lock", filelock.Write)
	if err != nil {
		return err
	}
	defer lock.Close()
	if line == "" {
		err := os.Remove(file)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(line + "\n")
	return errors.Join(err, f.Close())
}

// Record only the tool name and result code, never arguments, tokens or output.
func recordMCP(dir, source, name string, code int) {
	if _, ok := mcpPermissionLabels[name]; !ok {
		name = "?"
	}
	line := time.Now().Format(time.DateTime) + "   " + source + "   " + name + "   " + strconv.Itoa(code)
	if err := editMCPLog(dir, line); err != nil {
		zap.L().Warn("写入MCP活动记录失败", zap.Error(err))
	}
}

func (a *workspace) mcpActivityPage() {
	dir, err := dataDirectory()
	if err != nil {
		a.problem(err)
		return
	}
	lines, err := mcpLogLines(filepath.Join(dir, "mcp-activity.log"))
	if err != nil {
		a.problem(err)
		return
	}
	slices.Reverse(lines)
	list := ui.Column().Gap(8).FillWidth()
	const size = 12
	var show func(int)
	show = func(page int) {
		if len(lines) == 0 {
			list.Children(settingsCard(ui.Box(ui.Text(a.tr("暂无记录")).Muted()).Height(68).Center().FillWidth()))
			return
		}
		start := (page - 1) * size
		row := func(stamp, source, tool, code string) *ui.Element {
			return ui.Row(ui.Text(stamp).Width(165), ui.Text(source).Width(75), ui.Text(tool).Grow(1).Clip(), ui.Text(code).Width(75)).
				Height(36).Gap(8).Padding(0, 14).FillWidth()
		}
		rows := []*ui.Element{row(a.tr("时间"), a.tr("来源"), a.tr("工具"), a.tr("结果"))}
		for _, line := range lines[start:min(start+size, len(lines))] {
			fields := strings.SplitN(line, "   ", 4)
			if len(fields) == 4 {
				rows = append(rows, row(fields[0], fields[1], fields[2], fields[3]))
			} else {
				rows = append(rows, ui.Text(line).Padding(8, 14).FillWidth())
			}
		}
		list.Children(settingsCard(rows...), listPagination(page, (len(lines)+size-1)/size, len(lines), show))
	}
	show(1)
	clear := iconButton("trash", a.tr("清空记录"), func() {
		a.showDialog(a.deleteDialog(a.tr("所有工具调用记录"), nil, a.deleteButton(func() {
			if err := editMCPLog(dir, ""); err != nil {
				a.problem(err)
				return
			}
			a.doc.CloseDialog()
			a.mcpActivityPage()
		})), nil)
	}).Disabled(len(lines) == 0)
	actions := ui.Row(ui.Text(a.tr("仅保留最近30天的工具调用记录。")).Muted().Grow(1), iconButton("refresh", a.tr("刷新"), a.mcpActivityPage), clear).Gap(8).FillWidth()
	a.settingsContent("mcp-activity", a.tr("工具调用记录"), a.settingsBackIcon(), actions, list)
}
