package rdp

import (
	"errors"
	"math"
	"strings"
	"sync"

	"github.com/zatxm/sshsail/internal/desktop"
	rdpcore "github.com/zatxm/sshsail/internal/rdpcore"
)

type clipboardState struct {
	enabled  bool
	mu       sync.Mutex
	text     *string
	files    *desktop.ReceivedFiles
	progress desktop.FileProgress
	active   bool
}

func (s *Session) bindClipboard() {
	b := &s.clip
	b.enabled = true
	s.client.OnClipboardText(func(v string) {
		b.mu.Lock()
		b.text = &v
		b.mu.Unlock()
		s.wake()
	})
	s.client.OnClipboardFiles(func(v rdpcore.ClipboardFiles, err error) {
		result := &desktop.ReceivedFiles{Paths: v.Paths, Files: v.Files, Folders: v.Folders, Bytes: v.Bytes, Skipped: v.Skipped, Err: err}
		b.mu.Lock()
		b.files = result
		b.mu.Unlock()
		s.wake()
	})
	s.client.OnClipboardFilesProgress(s.fileProgress)
	s.client.OnClipboardUpdate(func(text, _, files bool) {
		switch {
		case files:
			_ = s.client.RequestClipboardFiles()
		case text:
			_ = s.client.RequestClipboard()
		}
	})
}

func progressBucket(p desktop.FileProgress) int64 {
	if p.Size <= 0 {
		return p.Done >> 20
	}
	return int64(100 * (float64(p.Done) / float64(p.Size)))
}
func (s *Session) fileProgress(v rdpcore.ClipboardFilesProgress) {
	var p desktop.FileProgress
	if v.Active {
		p = desktop.FileProgress{Name: strings.ReplaceAll(v.Name, "\\", "/"), Done: int64(min(v.Done, math.MaxInt64)), Size: -1}
		if v.HasTotal {
			p.Size = int64(min(v.Total, math.MaxInt64))
		}
	}
	b := &s.clip
	b.mu.Lock()
	old, active := b.progress, b.active
	b.progress, b.active = p, v.Active
	b.mu.Unlock()
	if active != v.Active || old.Name != p.Name || old.Size != p.Size || progressBucket(old) != progressBucket(p) {
		s.wake()
	}
}
func (s *Session) RemoteClipboard() (string, bool) {
	b := &s.clip
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.text == nil {
		return "", false
	}
	v := *b.text
	b.text = nil
	return v, true
}
func (s *Session) RemoteFiles() (desktop.ReceivedFiles, bool) {
	b := &s.clip
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.files == nil {
		return desktop.ReceivedFiles{}, false
	}
	v := *b.files
	b.files = nil
	return v, true
}
func (s *Session) ReceivingFiles() (desktop.FileProgress, bool) {
	b := &s.clip
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.progress, b.active
}
func (s *Session) CancelReceivingFiles() { s.client.CancelClipboardFiles() }
func (s *Session) SetClipboard(text string) error {
	if s.clip.enabled {
		return s.client.SetClipboard(text)
	}
	return nil
}
func (s *Session) SetClipboardImage(png []byte) error {
	if s.clip.enabled {
		return s.client.SetClipboardImage(png)
	}
	return nil
}
func (s *Session) SetClipboardFiles(paths []string) (desktop.FileOffer, error) {
	if !s.clip.enabled {
		return desktop.FileOffer{}, desktop.ErrClipboardOff
	}
	v, err := s.client.SetClipboardFiles(paths)
	if err != nil {
		for _, pair := range [...]struct{ source, target error }{
			{rdpcore.ErrClipboardNotReady, desktop.ErrClipboardNotReady},
			{rdpcore.ErrClipboardOff, desktop.ErrClipboardOff},
			{rdpcore.ErrTooManyFiles, desktop.ErrTooManyFiles},
			{rdpcore.ErrNothingToOffer, desktop.ErrNothingToOffer},
			{rdpcore.ErrClipboardFilesUnsupported, desktop.ErrFilesUnsupported},
			{rdpcore.ErrFileNameTooLong, desktop.ErrPathTooLong},
		} {
			if errors.Is(err, pair.source) {
				err = pair.target
				break
			}
		}
	}
	return desktop.FileOffer(v), err
}
