package sftpclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"github.com/zatxm/sshsail/internal/scpclient"
)

var ErrChannelNoise = errors.New("unexpected output on the remote file channel")
var ErrSCPNoEdit = errors.New("saving an edited file requires SFTP")

type scpRemote struct {
	client      *scpclient.Client
	start       scpclient.Start
	shutdown    func()
	mu          sync.Mutex
	channels    map[*remoteCommand]struct{}
	linkTargets map[string]string
}

type remoteCommand struct {
	scpclient.Channel
	close func() error
}

func (c *remoteCommand) Close() error { return c.close() }

func NewSCP(start scpclient.Start, release func()) Remote {
	r := &scpRemote{start: start, shutdown: release, channels: make(map[*remoteCommand]struct{})}
	r.client = scpclient.New(r.openCommand)
	return r
}

func IsSCP(remote Remote) bool { _, ok := remote.(*scpRemote); return ok }

func IsSubsystemRefused(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "subsystem") {
		return false
	}
	for _, refusal := range []string{"subsystem request failed", "denied", "refused", "not allowed"} {
		if strings.Contains(msg, refusal) {
			return true
		}
	}
	return strings.Contains(msg, "sftp: start subsystem") && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(msg, "eof"))
}

func (r *scpRemote) openCommand(script string) (scpclient.Channel, error) {
	r.mu.Lock()
	closed := r.channels == nil
	r.mu.Unlock()
	if closed {
		return nil, ErrCanceled
	}
	ch, err := r.start(script)
	if err != nil {
		return nil, err
	}
	cc := &remoteCommand{Channel: ch}
	cc.close = sync.OnceValue(func() error {
		r.mu.Lock()
		delete(r.channels, cc)
		r.mu.Unlock()
		return ch.Close()
	})
	r.mu.Lock()
	if r.channels == nil {
		r.mu.Unlock()
		cc.Close()
		return nil, ErrCanceled
	}
	r.channels[cc] = struct{}{}
	r.mu.Unlock()
	return cc, nil
}

func (r *scpRemote) Close() error {
	r.mu.Lock()
	pending := r.channels
	r.channels = nil
	r.linkTargets = nil
	r.mu.Unlock()
	if pending == nil {
		return nil
	}
	for ch := range pending {
		ch.Close()
	}
	if r.shutdown != nil {
		r.shutdown()
	}
	return nil
}

type fileInfo struct{ entry scpclient.Item }

func (f fileInfo) Name() string       { return f.entry.Name }
func (f fileInfo) Size() int64        { return f.entry.Size }
func (f fileInfo) Mode() fs.FileMode  { return f.entry.Mode }
func (f fileInfo) ModTime() time.Time { return f.entry.ModTime }
func (f fileInfo) IsDir() bool        { return f.entry.Mode.IsDir() }
func (f fileInfo) Sys() any           { return &sftp.FileStat{UID: f.entry.UID, GID: f.entry.GID} }

func (r *scpRemote) Getwd() (string, error) {
	data, err := r.client.Run("pwd", 4096)
	if err != nil {
		return "", err
	}
	dir := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if dir == "" {
		return "", errors.New("scp: empty working directory")
	}
	if !path.IsAbs(dir) || strings.ContainsAny(dir, "\r\n\x00") {
		return "", ErrChannelNoise
	}
	return dir, nil
}

func (r *scpRemote) ReadDir(dir string) ([]fs.FileInfo, error) {
	rows, err := r.client.List(dir)
	if err != nil {
		return nil, err
	}
	items := make([]fs.FileInfo, 0, len(rows))
	var targets map[string]string
	for _, row := range rows {
		items = append(items, fileInfo{row})
		if row.Mode&fs.ModeSymlink != 0 {
			if targets == nil {
				targets = make(map[string]string)
			}
			targets[path.Join(dir, row.Name)] = row.LinkTarget
		}
	}
	r.mu.Lock()
	if r.channels != nil {
		r.linkTargets = targets
	}
	r.mu.Unlock()
	return items, nil
}

// A parsed ls listing can omit unsupported file names. Probe on the host so
// hidden entries, broken links and names containing newlines still count.
func (r *scpRemote) directoryEmpty(name string) (bool, error) {
	command, err := scpclient.Command(`sh -c '
dir=$1
[ -d "$dir" ] && [ ! -L "$dir" ] && [ -r "$dir" ] && [ -x "$dir" ] || exit 1
for entry in "$dir"/* "$dir"/.[!.]* "$dir"/..?*; do
	if [ -e "$entry" ] || [ -L "$entry" ]; then
		printf "nonempty\n"
		exit
	fi
done
printf "empty\n"
' sh {}`, name)
	if err != nil {
		return false, err
	}
	data, err := r.client.Run(command, 32)
	if err != nil {
		return false, err
	}
	switch string(data) {
	case "empty\n":
		return true, nil
	case "nonempty\n":
		return false, nil
	default:
		return false, ErrChannelNoise
	}
}

func (r *scpRemote) lookup(name string, follow bool) (fs.FileInfo, error) {
	it, err := r.client.Stat(name, follow)
	if err != nil {
		return nil, err
	}
	return fileInfo{it}, nil
}
func (r *scpRemote) Stat(name string) (fs.FileInfo, error)  { return r.lookup(name, true) }
func (r *scpRemote) Lstat(name string) (fs.FileInfo, error) { return r.lookup(name, false) }
func (r *scpRemote) ReadLink(name string) (string, error) {
	r.mu.Lock()
	target, ok := r.linkTargets[path.Clean(name)]
	r.mu.Unlock()
	if ok {
		return target, nil
	}
	row, err := r.client.Stat(name, false)
	if err != nil {
		return "", err
	}
	if row.Mode&fs.ModeSymlink == 0 {
		return "", fmt.Errorf("%s: %w", name, fs.ErrInvalid)
	}
	return row.LinkTarget, nil
}

func (r *scpRemote) change(template string, args ...string) error {
	script, err := scpclient.Command(template, args...)
	if err != nil {
		return err
	}
	_, err = r.client.Run("LC_ALL=C "+script, 65536)
	r.mu.Lock()
	r.linkTargets = nil
	r.mu.Unlock()
	return err
}
func (r *scpRemote) Mkdir(name string) error { return r.change("mkdir -p -- {}", name) }
func (r *scpRemote) CreateFile(name string) error {
	return r.change("sh -C -c ': > \"$1\"' sh {}", name)
}
func (r *scpRemote) Symlink(target, name string) error {
	return r.change("ln -s -- {} {}", target, name)
}
func (r *scpRemote) Remove(name string) error          { return r.change("rm -- {}", name) }
func (r *scpRemote) RemoveDirectory(name string) error { return r.change("rmdir -- {}", name) }
func (r *scpRemote) Chmod(name string, mode fs.FileMode) error {
	return r.change(fmt.Sprintf("chmod %04o -- {}", mode.Perm()), name)
}
func (r *scpRemote) Rename(oldName, newName string) error {
	return r.change("sh -c 'if [ -e \"$2\" ] || [ -L \"$2\" ]; then echo \"File exists\" >&2; exit 1; fi; mv -n -- \"$1\" \"$2\" && [ ! -e \"$1\" ] && [ ! -L \"$1\" ]' sh {} {}", oldName, newName)
}

func (r *scpRemote) MkdirExclusive(name string) error { return r.change("mkdir -- {}", name) }

func (r *scpRemote) PosixRename(from, to string) error { return r.change("mv -f -- {} {}", from, to) }

func (r *scpRemote) WriteFile(name string, contents io.Reader, size int64) error {
	return r.client.Upload(path.Dir(name), false, func(out *scpclient.Sender) error {
		return out.File(path.Base(name), 0600, time.Time{}, size, contents)
	})
}

type previewSource struct {
	io.Reader
	close func()
}

func (p previewSource) Close() error { p.close(); return nil }

type previewSink struct{ io.Writer }

func (p previewSink) Dir(string, fs.FileMode, time.Time) error { return fs.ErrInvalid }
func (p previewSink) File(string, fs.FileMode, time.Time, int64) (scpclient.FileWriter, error) {
	return p, nil
}
func (p previewSink) Commit() error { return nil }
func (p previewSink) Abort()        {}

// A preview owns only its exec channel. Closing the preview interrupts a peer
// waiting for a header as well as one already streaming file data.
func (r *scpRemote) Open(name string) (io.ReadCloser, error) {
	if _, err := scpclient.Quote(name); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	reader, writer := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		c := scpclient.New(func(cmd string) (scpclient.Channel, error) {
			if ctx.Err() != nil {
				return nil, ErrCanceled
			}
			ch, err := r.openCommand(cmd)
			if err == nil {
				context.AfterFunc(ctx, func() { ch.Close() })
			}
			return ch, err
		})
		_, err := c.Download(name, false, previewSink{writer})
		writer.CloseWithError(err)
	}()
	return previewSource{reader, func() { cancel(); reader.CloseWithError(ErrCanceled); <-done }}, nil
}
