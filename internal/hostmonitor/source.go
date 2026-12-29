package hostmonitor

import (
	"context"
	_ "embed"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/zatxm/sshsail/internal/sshconn"
)

//go:embed collect.sh
var script string

//go:embed mac.sh
var macScript string

// Platform-specific files replace the local collector on Windows and macOS.
var Local = linuxStream(localShell)

func linuxStream(open pipes) Stream {
	return func(ctx context.Context, q query, publish func(Snapshot)) error {
		return collectShell(ctx, open, q, false, publish)
	}
}

// Remote always samples the linked host, including when the client runs
// on a different OS. Never substitute a local sample on connection failure.
func Remote(conn *sshconn.Conn) Stream {
	return func(ctx context.Context, q query, publish func(Snapshot)) error {
		system := conn.Status().System
		if system == sshconn.SystemUnknown {
			// A monitor can open before connection-time identification finishes.
			probe, cancel := context.WithTimeout(ctx, sampleTimeout)
			out, err := conn.RunCommand(probe, "uname -s", 256)
			switch strings.TrimSpace(string(out)) {
			case "Darwin":
				system = sshconn.SystemDarwin
			case "Linux":
				system = sshconn.SystemLinux
			default:
				if err != nil {
					if ver, e := conn.RunCommand(probe, "cmd.exe /d /c ver", 512); e == nil && strings.Contains(string(ver), "Windows") {
						system = sshconn.SystemWindows
					}
				}
			}
			cancel()
		}
		if system == sshconn.SystemWindows {
			return collectWindows(ctx, q, publish, func(ctx context.Context, args []string, read func(io.Reader) error) error {
				return conn.RunCommandPipes(ctx, windowsCommand(args), func(_ io.Writer, out io.Reader) error { return read(out) })
			})
		}
		mac := system == sshconn.SystemDarwin
		code := script
		if mac {
			count := "0"
			if q.once {
				count = "2"
			}
			code = strings.NewReplacer("SAMPLE_INTERVAL", strconv.Itoa(max(1, int(q.interval/time.Second))), "SAMPLE_COUNT", count).Replace(macScript)
		}
		cmd := "sh -c '" + strings.ReplaceAll(code, "'", "'\"'\"'") + "'"
		return collectShell(ctx, func(ctx context.Context, f func(io.Writer, io.Reader) error) error {
			return conn.RunCommandPipes(ctx, cmd, f)
		}, q, mac, publish)
	}
}

func localShell(ctx context.Context, exchange func(io.Writer, io.Reader) error) error {
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer output.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() {
		_ = input.Close()
		_ = output.Close()
	})
	defer stop()
	err = exchange(input, output)
	_ = input.Close()
	_ = output.Close()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.Join(err, waitErr)
}
