package sftpclient

import (
	"cmp"
	"context"
	"os"
	"path"
	"slices"
	"sync"
	"unicode"
	"unicode/utf8"
)

type DirReader interface {
	ReadDir(string) ([]os.FileInfo, error)
}

type WalkOptions struct {
	Skip                           func(os.FileInfo) bool
	Prune                          func(string) bool
	MaxEntries, MaxDepth, Parallel int
}

type Found struct {
	Dir   string // Relative to the search root.
	Entry Entry
}

type WalkSummary struct {
	Entries, Folders, Failed int
	Truncated, Canceled      bool
	RootErr                  error
}

type searchDirectory struct {
	rel   string
	depth int
}

// Walk reports siblings in name order and visits directories nearest first.
// Reads may overlap, but only the calling goroutine publishes search results.
func Walk(ctx context.Context, remote DirReader, root string, opt WalkOptions, report func([]Found)) WalkSummary {
	var stats WalkSummary
	if opt.MaxDepth < 0 {
		stats.Truncated = true
		return stats
	}
	pending := []searchDirectory{{}}
	for len(pending) > 0 {
		if ctx.Err() != nil {
			stats.Canceled = true
			break
		}
		n := min(len(pending), max(1, opt.Parallel))
		dirs := pending[:n]
		pending = pending[n:]
		type listing struct {
			files []os.FileInfo
			err   error
		}
		batch := make([]listing, n)
		var wg sync.WaitGroup
		read := func(i int) {
			dir := root
			if dirs[i].rel != "" {
				dir = path.Join(root, dirs[i].rel)
			}
			files, err := remote.ReadDir(dir)
			batch[i] = listing{files, err}
		}
		for i := 1; i < n; i++ {
			wg.Go(func() { read(i) })
		}
		read(0)
		wg.Wait()
		for i, result := range batch {
			if ctx.Err() != nil {
				stats.Canceled = true
				return stats
			}
			dir := dirs[i]
			if result.err != nil {
				stats.Failed++
				if dir.depth == 0 {
					stats.RootErr = result.err
				}
				if result.files == nil {
					continue
				}
			}
			stats.Folders++
			files := slices.DeleteFunc(result.files, func(f os.FileInfo) bool {
				return f == nil || !safeRemoteName(f.Name()) || (opt.Skip != nil && opt.Skip(f))
			})
			slices.SortFunc(files, func(a, b os.FileInfo) int { return compareFold(a.Name(), b.Name()) })
			count := min(len(files), max(0, opt.MaxEntries-stats.Entries))
			found := make([]Found, count)
			for j, f := range files[:count] {
				found[j] = Found{Dir: dir.rel, Entry: fileEntry(f)}
				if f.Mode().Type() != os.ModeDir {
					continue
				}
				child := path.Join(dir.rel, f.Name())
				if opt.Prune != nil && opt.Prune(path.Join(root, child)) {
					continue
				}
				if dir.depth == opt.MaxDepth {
					stats.Truncated = true
				} else {
					pending = append(pending, searchDirectory{child, dir.depth + 1})
				}
			}
			if count != 0 {
				stats.Entries += count
				report(found)
			}
			if count != len(files) {
				stats.Truncated = true
				return stats
			}
		}
	}
	return stats
}

func compareFold(a, b string) int {
	for len(a) > 0 && len(b) > 0 {
		x, nx := utf8.DecodeRuneInString(a)
		y, ny := utf8.DecodeRuneInString(b)
		if order := cmp.Compare(unicode.ToLower(x), unicode.ToLower(y)); order != 0 {
			return order
		}
		a, b = a[nx:], b[ny:]
	}
	return cmp.Compare(len(a), len(b))
}
