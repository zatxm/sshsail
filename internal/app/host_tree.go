package app

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/filelock"
)

const maxFolderLevels = 5

func folderDepth(f string) int {
	if f == "" {
		return 0
	}
	return 1 + strings.Count(f, "/")
}

func groupLeaf(group string) string { return group[strings.LastIndexByte(group, '/')+1:] }

func childGroup(parent, name string) (string, error) {
	name = strings.TrimSpace(name)
	if !validLeaf(name) || strings.ContainsAny(name, "/\\\r\n") {
		return "", errors.New("请输入有效的目录名称")
	}
	if folderDepth(parent) >= maxFolderLevels {
		return "", errors.New("目录最多支持五级")
	}
	if parent == "" {
		return name, nil
	}
	return parent + "/" + name, nil
}

// Restore missing ancestors as well as group names found only on older host records.
func (s *Settings) normalizeHostGroups() {
	seen := make(map[string]bool, len(s.HostGroups))
	for _, g := range s.HostGroups {
		for f := strings.TrimSpace(g); f != "" && !seen[f]; f = folderParent(f) {
			seen[f] = true
		}
	}
	for i := range s.Hosts {
		s.Hosts[i].Group = strings.TrimSpace(s.Hosts[i].Group)
		for f := s.Hosts[i].Group; f != "" && !seen[f]; f = folderParent(f) {
			seen[f] = true
		}
	}
	s.HostGroups = nil
	for f := range seen {
		s.HostGroups = append(s.HostGroups, f)
	}
	slices.Sort(s.HostGroups)
}

func (s Settings) hasHostGroup(group string) bool {
	return group == "" || slices.Contains(s.HostGroups, group)
}

func (s Settings) canMoveGroup(old, parent string) bool {
	if old == "" || parent == folderParent(old) || !s.hasHostGroup(parent) || noteInFolder(parent, old) {
		return false
	}
	dest, err := childGroup(parent, groupLeaf(old))
	if err != nil || s.hasHostGroup(dest) {
		return false
	}
	for _, g := range s.HostGroups {
		if noteInFolder(g, old) && folderDepth(dest)+folderDepth(g)-folderDepth(old) > maxFolderLevels {
			return false
		}
	}
	return true
}

// old == "" creates a group. Deleting a subtree keeps its hosts at the parent.
func (s *Settings) changeHostGroup(notes *noteLibrary, old, dest string, remove bool) error {
	if !s.hasHostGroup(old) || !s.hasHostGroup(folderParent(dest)) {
		return errors.New("目录已变更，请重新选择")
	}
	if remove {
		if old == "" {
			return errors.New("请选择目录")
		}
		dest = folderParent(old)
	} else {
		if dest == "" || !validNoteFolder(dest) {
			return errors.New("请输入有效的目录名称")
		}
		if dest == old {
			return nil
		}
		if s.hasHostGroup(dest) {
			return errors.New("已存在同名目录")
		}
		if old != "" && noteInFolder(dest, old) {
			return errors.New("不能移入自身或子目录")
		}
		if folderDepth(dest) > maxFolderLevels {
			return errors.New("目录最多支持五级")
		}
	}
	if old == "" {
		s.rememberHostGroup(dest)
		slices.Sort(s.HostGroups)
		return nil
	}
	var groups []string
	for _, group := range s.HostGroups {
		if noteInFolder(group, old) {
			if remove {
				continue
			}
			group = dest + strings.TrimPrefix(group, old)
			if folderDepth(group) > maxFolderLevels {
				return errors.New("目录最多支持五级")
			}
		}
		groups = append(groups, group)
	}
	slices.Sort(groups)
	s.HostGroups = groups
	for i, h := range s.Hosts {
		if noteInFolder(h.Group, old) {
			s.Hosts[i].Group = dest
			if !remove {
				s.Hosts[i].Group += strings.TrimPrefix(h.Group, old)
			}
		}
	}
	for i := range notes.Notes {
		n := &notes.Notes[i]
		var links []string
		changed := false
		for _, group := range n.Groups {
			if noteInFolder(group, old) {
				changed = true
				if remove {
					continue
				}
				group = dest + strings.TrimPrefix(group, old)
			}
			links = append(links, group)
		}
		if changed {
			n.Groups, n.Updated = links, time.Now().UTC()
		}
	}
	return nil
}

func persistHostGroup(old, dest string, remove bool) (Settings, error) {
	if old == "" && !remove {
		return updateSettings(func(s *Settings) error { return s.changeHostGroup(nil, "", dest, false) })
	}
	return updateSettingsWithNotes(func(s *Settings, notes *noteLibrary) error {
		return s.changeHostGroup(notes, old, dest, remove)
	})
}

func updateSettingsWithNotes(change func(*Settings, *noteLibrary) error) (Settings, error) {
	dir, err := dataDirectory()
	if err != nil {
		return Settings{}, err
	}
	lock, err := filelock.Acquire(filepath.Join(dir, ".library-write.lock"), filelock.Write)
	if err != nil {
		return Settings{}, err
	}
	defer lock.Close()
	if err := finishRestore(dir); err != nil {
		return Settings{}, err
	}
	s, err := readSettings(dir)
	if err != nil {
		return s, err
	}
	notes, err := readNoteLibrary(filepath.Join(dir, notebookIndex))
	if err != nil {
		return s, err
	}
	if err = change(&s, &notes); err != nil {
		return s, err
	}
	// Commit paths and note associations together; a restart can replay the journal.
	if err = stageJournal(dir, restoreJournal{Settings: s, Notes: notes}); err == nil {
		err = finishRestore(dir)
	}
	return s, err
}
