package app

import (
	"errors"
	"slices"
	"time"
)

// Match the original record again under the settings lock before committing an edit.
func (a *workspace) storeHost(old *Profile, next Profile, group hostGroupChoice) (Settings, error) {
	if old != nil && a.hostBusy(old.Name) {
		return Settings{}, errors.New("请先断开主机连接")
	}
	save := func(s *Settings) error {
		edit := -1
		if old != nil {
			edit = slices.Index(s.Hosts, *old)
			if edit < 0 {
				return errors.New("此主机配置已变更，请重新选择。")
			}
		}
		if other := s.hostIndex(next.Name); other >= 0 && other != edit {
			return errors.New("已存在同名连接")
		}
		if err := group.apply(s); err != nil {
			return err
		}
		if edit < 0 {
			s.Hosts = append(s.Hosts, next)
		} else {
			s.Hosts[edit] = next
		}
		s.rememberKeyFile(next.Key)
		s.rememberKeyFile(next.Tunnel.Key)
		return nil
	}
	if old == nil || old.Name == next.Name {
		return updateSettings(save)
	}
	if a.notes != nil && !a.notes.flush() {
		return Settings{}, errors.New("笔记正在编辑，请稍后重试")
	}
	return updateSettingsWithNotes(func(s *Settings, notes *noteLibrary) error {
		if err := save(s); err != nil {
			return err
		}
		s.renameHostLinks(*old, next, notes)
		return nil
	})
}

func (s *Settings) renameHostLinks(old, next Profile, notes *noteLibrary) {
	for i := range s.Hosts {
		if s.Hosts[i].JumpHost == old.Name {
			s.Hosts[i].JumpHost = next.Name
		}
	}
	for i := range s.SyncServices {
		if target := &s.SyncServices[i]; target.isFileServer() && target.Server.Name == old.Name {
			target.Server.Name = next.Name
		}
	}
	for i := range notes.Notes {
		n := &notes.Notes[i]
		if idx := slices.Index(n.Hosts, old.Name); idx >= 0 {
			if slices.Contains(n.Hosts, next.Name) {
				n.Hosts = slices.Delete(n.Hosts, idx, idx+1)
			} else {
				n.Hosts[idx] = next.Name
			}
			n.Updated = time.Now().UTC()
		}
	}
	// Never transfer a grant or bookmarks to a different endpoint or login.
	if old.Protocol != next.Protocol || old.User != next.User || old.Address != next.Address || old.Port != next.Port {
		return
	}
	if i := slices.Index(s.MCP.Hosts, mcpHostID(old)); i >= 0 {
		s.MCP.Hosts[i] = mcpHostID(next)
	}
	if marks, ok := s.FileBookmarks[old.bookmarkKey()]; ok {
		key := next.bookmarkKey()
		for _, mark := range marks {
			if !slices.Contains(s.FileBookmarks[key], mark) {
				s.FileBookmarks[key] = append(s.FileBookmarks[key], mark)
			}
		}
		delete(s.FileBookmarks, old.bookmarkKey())
	}
}

func (a *workspace) hostSaved(s Settings, old *Profile, next Profile) {
	a.cfg = s
	a.revealHostGroup(next.Group)
	if old != nil && old.Name != next.Name {
		if a.copiedHostName == old.Name {
			a.copiedHostName = next.Name
		}
		if a.notes != nil {
			a.notes.reload()
		}
		a.refreshBackupPage()
	}
	a.refreshHostLogins()
	a.refreshControlRows()
}
