package sftpclient

import (
	"cmp"
	"errors"
	"os"
	"path"
	"slices"

	"github.com/pkg/sftp"
)

const maxNameEntries = 2048

func fileEntry(info os.FileInfo) Entry {
	return Entry{Name: info.Name(), Mode: info.Mode(), Size: info.Size(), ModTime: info.ModTime()}
}

func fileOrder(aDir, bDir bool, a, b string) int {
	switch {
	case aDir == bDir:
		return cmp.Compare(a, b)
	case aDir:
		return -1
	default:
		return 1
	}
}

func (w *Worker) readListing(r Remote, dir string, gen uint64, namesOnly bool) (string, []Entry, error) {
	if dir == "" {
		wd, err := r.Getwd()
		if err != nil {
			return "", nil, err
		}
		dir = wd
	}
	files, err := r.ReadDir(dir)
	if err != nil {
		return dir, nil, err
	}
	if w.canceled(gen) {
		return dir, nil, ErrCanceled
	}

	// Sort file handles before allocating rich rows. An autocompletion request
	// on a very large directory retains at most maxNameEntries result rows.
	files = slices.DeleteFunc(files, func(f os.FileInfo) bool { return f == nil || !safeRemoteName(f.Name()) })
	slices.SortFunc(files, func(a, b os.FileInfo) int {
		return fileOrder(a.IsDir(), b.IsDir(), a.Name(), b.Name())
	})
	var ids IDNames
	if namesOnly {
		files = files[:min(len(files), maxNameEntries)]
	} else {
		ids = w.listingAccounts(r, gen)
	}
	items := make([]Entry, len(files))
	for i, f := range files {
		items[i] = fileEntry(f)
		if !namesOnly {
			if s, ok := f.Sys().(*sftp.FileStat); ok && s != nil {
				items[i].HasOwner, items[i].UID, items[i].GID = true, s.UID, s.GID
				items[i].Owner, items[i].Group = ids.Users[s.UID], ids.Groups[s.GID]
			}
		}
	}
	if w.canceled(gen) {
		return dir, nil, ErrCanceled
	}
	return dir, items, nil
}

// Accounts exposes the current connection's last published read-only maps.
func (w *Worker) Accounts() IDNames {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ids
}

func (w *Worker) listingAccounts(r Remote, gen uint64) IDNames {
	w.mu.Lock()
	cached, loaded := w.ids, w.idsTried
	w.mu.Unlock()
	if loaded {
		return cached
	}
	// All UI listings run on the worker's request loop. Cancel can detach
	// the connection while its account files are being read.
	names := IDNames{Users: readIDFile(r, "/etc/passwd"), Groups: readIDFile(r, "/etc/group")}
	w.mu.Lock()
	if w.generation == gen {
		w.ids, w.idsTried = names, true
	}
	w.mu.Unlock()
	return names
}

func (w *Worker) resolveLinks(job linkJob) {
	r, ok := job.client.(remoteLinks)
	if !ok {
		return
	}
	remaining := maxLinkLookups
	for i := range job.entries {
		link := &job.entries[i]
		if !link.IsLink() {
			continue
		}
		if w.canceled(job.generation) {
			return
		}
		name := path.Join(job.directory, link.Name)
		if target, err := r.ReadLink(name); err == nil {
			link.LinkTarget = target
		}
		info, err := r.Stat(name)
		link.LinkDir = err == nil && info != nil && info.IsDir()
		link.LinkBroken = errors.Is(err, os.ErrNotExist)
		remaining--
		if remaining == 0 {
			break
		}
	}
	if w.canceled(job.generation) {
		return
	}
	slices.SortFunc(job.entries, func(a, b Entry) int {
		return fileOrder(a.IsDir(), b.IsDir(), a.Name, b.Name)
	})
	w.publish(Result{Operation: OperationList, FollowUp: true, ListID: job.listID,
		Path: job.directory, Entries: job.entries, Approximate: job.approximate, Background: job.background})
}
