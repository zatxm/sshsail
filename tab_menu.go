package main

import (
	"slices"

	"github.com/zatxm/fego/v26/ui"
)

func (a *workspace) tabMenu(t *tab) []ui.MenuItem {
	i := slices.Index(a.tabs, t)
	if i < 0 {
		return nil
	}
	var items []ui.MenuItem
	if t.canRename() {
		items = append(items, ui.MenuItem{Label: a.tr("设置名称"), Action: func() { a.beginTitleEdit(t) }})
	}
	return append(items,
		ui.MenuItem{Label: a.tr("关闭"), Action: func() { a.removeTab(t) }},
		ui.MenuItem{Label: a.tr("关闭其他"), Disabled: len(a.tabs) <= 1, Action: func() {
			if slices.Contains(a.tabs, t) {
				a.closeTabRange(0, t)
			}
		}},
		ui.MenuItem{Label: a.tr("关闭右侧"), Disabled: i == len(a.tabs)-1, Action: func() {
			if i := slices.Index(a.tabs, t); i >= 0 {
				a.closeTabRange(i+1, nil)
			}
		}},
		ui.MenuItem{Label: a.tr("全部关闭"), Action: func() { a.closeTabRange(0, nil) }},
	)
}

func (a *workspace) closeTabRange(start int, keep *tab) {
	// Close the visible tab last to avoid activating sessions that are about to be closed.
	selected := a.selectedTab()
	tabs := slices.Clone(a.tabs[start:])
	for _, t := range slices.Backward(tabs) {
		if t != keep && t != selected {
			a.removeTab(t)
		}
	}
	if selected != keep && slices.Contains(tabs, selected) {
		a.removeTab(selected)
	}
}
