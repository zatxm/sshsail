package sftpclient

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
)

// InspectUploadDirectory reports what the upload planner would send. The
// worker plans the upload again after confirmation to validate the live tree.
func InspectUploadDirectory(ctx context.Context, root string) (files int, bytes int64, err error) {
	tree, err := localTransferSource().plan(root, true, func() bool { return ctx.Err() != nil })
	if err != nil {
		return 0, 0, err
	}
	if !tree.entries[0].info.IsDir() {
		return 0, 0, fs.ErrInvalid
	}
	return tree.files, tree.bytes, nil
}

type transferEntry struct {
	source, relative, link string
	info                   fs.FileInfo
}

type transferTree struct {
	entries []transferEntry // parent before children, root at index zero
	files   int
	bytes   int64
}

type transferSource struct {
	stat func(string) (fs.FileInfo, error)
	list func(string) ([]fs.FileInfo, error)
	link func(string) (string, error)
	join func(...string) string
}

func listLocalFiles(name string) ([]fs.FileInfo, error) {
	d, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	var entries []fs.FileInfo
	for {
		batch, err := d.Readdir(256)
		entries = append(entries, batch...)
		if len(entries) >= maxTransferItems {
			return nil, fmt.Errorf("sftp: folder %q exceeds transfer limits", name)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	slices.SortFunc(entries, func(a, b fs.FileInfo) int { return cmp.Compare(a.Name(), b.Name()) })
	return entries, nil
}

func localTransferSource() transferSource {
	return transferSource{os.Lstat, listLocalFiles, os.Readlink, filepath.Join}
}

func remoteTransferSource(r transferRemote) transferSource {
	source := transferSource{stat: r.Lstat, list: r.ReadDir, join: path.Join}
	if links, ok := r.(interface{ ReadLink(string) (string, error) }); ok {
		source.link = links.ReadLink
	}
	return source
}

// Discover the entire selection before touching its destination. Readlink is
// only used for nested entries; selecting a link as the root fails.
func (src transferSource) plan(root string, recursive bool, stop func() bool) (transferTree, error) {
	var tree transferTree
	if stop() {
		return tree, ErrCanceled
	}
	root = src.join(root) // Strip trailing separators before checking for a selected symlink.
	info, err := src.stat(root)
	if err != nil {
		return tree, err
	}
	if info.IsDir() && !recursive {
		return tree, fmt.Errorf("sftp: folder %q requires recursive transfer", root)
	}
	var visit func(transferEntry, int) error
	visit = func(item transferEntry, depth int) error {
		if stop() {
			return ErrCanceled
		}
		if depth > maxTransferDepth || len(tree.entries) >= maxTransferItems {
			return fmt.Errorf("sftp: folder %q exceeds transfer limits", root)
		}
		mode := item.info.Mode()
		switch {
		case mode&fs.ModeSymlink != 0:
			if depth == 0 || src.link == nil {
				return fmt.Errorf("%w: %s", ErrSymbolicLink, item.source)
			}
			target, err := src.link(item.source)
			if err != nil {
				return err
			}
			if target == "" {
				return fmt.Errorf("sftp: empty symbolic link at %q", item.source)
			}
			item.link = target
		case mode.IsRegular():
			tree.files++
			tree.bytes += item.info.Size()
		case !mode.IsDir():
			return fmt.Errorf("sftp: unsupported file type at %q", item.source)
		}
		tree.entries = append(tree.entries, item)
		if !mode.IsDir() {
			return nil
		}
		children, err := src.list(item.source)
		if err != nil {
			return err
		}
		for _, child := range children {
			if child == nil {
				continue
			}
			name := child.Name()
			if !safeRemoteName(name) {
				return fmt.Errorf("%w: invalid entry %q", ErrPathTraversal, name)
			}
			next := transferEntry{source: src.join(item.source, name), relative: path.Join(item.relative, name), info: child}
			if err := visit(next, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	err = visit(transferEntry{source: root, relative: ".", info: info}, 0)
	if err != nil {
		return transferTree{}, err
	}
	return tree, nil
}
