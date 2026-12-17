package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zatxm/fego/v26/ui"
)

func displayDirectory(path string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, err := filepath.Rel(home, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			if rel == "." {
				return "~"
			}
			return "~/" + filepath.ToSlash(rel)
		}
	}
	return path
}

func commandTitle(args []string) string {
	const limit = 128
	var b strings.Builder
	for _, arg := range args {
		// Process names rewritten in place can leave NUL padding in argv.
		arg = strings.TrimSpace(arg)
		if arg == "" {
			continue
		}
		if b.Len() != 0 {
			b.WriteByte(' ')
		}
		for _, r := range arg {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				r = ' '
			}
			if b.Len()+utf8.RuneLen(r) > limit {
				b.WriteRune('…')
				return b.String()
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Ordinary idle tabs sleep until the next submitted line. A one-off retry
// covers shells that start the foreground job after processing a prompt hook.
func (t *terminalTab) trackLocalTitle(l *lineLink) {
	if l.localState == nil {
		return
	}
	timer := time.NewTimer(30 * time.Millisecond)
	defer timer.Stop()
	retry := true
	var lastDir, lastCommand string
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-t.titleWake:
			retry = true
			timer.Reset(65 * time.Millisecond)
		case <-timer.C:
			dir, args := l.localState()
			command := commandTitle(args)
			if dir != lastDir || command != lastCommand {
				lastDir, lastCommand = dir, command
				if !t.onUI(func() { t.updateLocalTitle(dir, command) }) {
					return
				}
			}
			if command != "" || retry {
				timer.Reset(450 * time.Millisecond)
				retry = false
			}
		}
	}
}
func (t *terminalTab) updateLocalTitle(dir, command string) {
	if filepath.IsAbs(dir) {
		t.localDir = dir
	}
	wasReady := t.canSendSnippet()
	if t.command != "" && command == "" && !t.shellMarkers {
		t.shellBusy = false
		t.editingLine = false
	}
	t.command = command
	t.syncSendAction(wasReady)
	title := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, displayDirectory(t.localDir))
	if command != "" {
		if title == "" {
			title = command
		} else {
			title += " — " + command
		}
	}
	if title == "" || title == t.tab.title {
		return
	}
	t.tab.title = title
	if t.tab.customTitle == "" {
		t.a.refreshTabs()
	}
}

func localTabLabel(title string, bg ui.Color) *ui.Element {
	return ui.Canvas(1, 24, func(p *ui.Painter) {
		r := p.Bounds()
		width, h := p.Measure(title, 13, false)
		p.Label(title, 0, (r.H-h)/2, 13, p.Theme().Text, false)
		if width <= r.W {
			return
		}
		const fade = 16
		for i := 0; i < fade; i++ {
			color := bg
			color.A = uint8((i + 1) * 255 / fade)
			p.Rect(ui.Rect{X: r.W - fade + float32(i), W: 1, H: r.H}, color)
		}
	}).Clip().Grow(1)
}

func (t *terminalTab) openLocalFolder() {
	dir := t.localDir
	if t.tab.profile != nil || !filepath.IsAbs(dir) {
		return
	}
	// Query the shell again in case cd finished since the last title refresh.
	if line, ok := t.link.(*lineLink); ok && !t.ended && runtime.GOOS != "windows" && line.localState != nil {
		if current, _ := line.localState(); filepath.IsAbs(current) {
			dir = current
		}
	}
	go func() {
		if err := openDirectory(dir); err != nil {
			t.a.post(func() { t.a.noticeError(t.a.trf("无法打开文件夹：%s", err.Error())) })
		}
	}()
}

func openDirectory(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(dir) || !info.IsDir() {
		return &os.PathError{Op: "open", Path: dir, Err: syscall.ENOTDIR}
	}
	switch runtime.GOOS {
	case "windows":
		cmd := exec.Command("explorer.exe", dir)
		if err := cmd.Start(); err != nil {
			return err
		}
		// Explorer may report a nonzero exit status after handing off the folder.
		go cmd.Wait()
		return nil
	case "darwin":
		return exec.Command("open", dir).Run()
	default:
		if _, err := exec.LookPath("xdg-open"); err != nil {
			return exec.Command("gio", "open", dir).Run()
		}
		return exec.Command("xdg-open", dir).Run()
	}
}
