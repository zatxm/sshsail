package app

import (
	"errors"
	"path"
	"strings"

	"github.com/zatxm/sshsail/internal/sshconn"
)

type archiveKind uint8

const (
	archiveNone archiveKind = iota
	archiveZip
	archiveTar
)

func archiveFormat(name string) (archiveKind, string) {
	lower := strings.ToLower(name)
	for _, ending := range []string{".zip", ".tar.gz", ".tar.bz2", ".tar.xz", ".tgz", ".tbz2", ".txz", ".tar"} {
		if strings.HasSuffix(lower, ending) {
			if ending == ".zip" {
				return archiveZip, ending
			}
			return archiveTar, ending
		}
	}
	return archiveNone, ""
}
func archiveKindOf(name string) archiveKind { k, _ := archiveFormat(name); return k }
func archiveFolderName(name string) string {
	_, ext := archiveFormat(name)
	return name[:len(name)-len(ext)]
}

func shellQuote(value string) string {
	return "'" + strings.Join(strings.Split(value, "'"), "'\\''") + "'"
}

// Keep filenames exclusively in positional parameters. Archive contents stay
// on the server, including when both the destination and the source are large.
const archiveScript = `set -eu
mode=$1
parent=$2
source=$3
target=$4
cd -- "$parent"
if [ -e "./$target" ] || [ -L "./$target" ]; then
  echo 'Destination already exists' >&2
  exit 17
fi
case "$mode" in
  zip) tools='zip mktemp ln' ;;
  gzip) tools='tar gzip mktemp ln' ;;
  unzip) tools=unzip ;;
  untar) tools=tar ;;
esac
for tool in $tools; do
  command -v "$tool" >/dev/null || { echo "SshSail: missing $tool" >&2; exit 127; }
done
case "$mode" in
  zip|unzip)
    for candidate in C.UTF-8 C.utf8 en_US.UTF-8 en_US.utf8; do
      charset=$(LC_ALL="$candidate" locale charmap 2>/dev/null) || continue
      case "$charset" in UTF-8|UTF8) export LC_ALL="$candidate"; break ;; esac
    done ;;
esac
case "$mode" in
  zip|gzip)
    stage=$(mktemp -d "./.sshsail-archive.XXXXXXXX")
    trap 'rm -rf -- "$stage"' 0
    case "$mode" in
      zip) zip -qr - -- "$source" >"$stage/$target" ;;
      gzip) tar -czf "$stage/$target" -- "$source" ;;
    esac
    ln -- "$stage/$target" . ;;
  unzip|untar)
    mkdir -- "./$target"
    if (cd -- "./$target" && case "$mode" in
      unzip) unzip -qn -- "../$source" ;;
      untar) tar -xf "../$source" ;;
    esac); then exit 0; else status=$?; fi
    rmdir -- "./$target" 2>/dev/null || true
    exit "$status" ;;
esac`

func archiveCommand(dir, source, target string, pack bool) (string, error) {
	if !validLeaf(source) || !validLeaf(target) || strings.ContainsAny(target, "\r\n") {
		return "", errors.New("请输入有效名称")
	}
	var mode string
	if pack {
		_, ext := archiveFormat(target)
		switch ext {
		case ".zip":
			mode = "zip"
		case ".tar.gz", ".tgz":
			mode = "gzip"
		default:
			return "", errors.New("请选择.zip、.tgz或.tar.gz格式")
		}
	} else {
		switch archiveKindOf(source) {
		case archiveZip:
			mode = "unzip"
		case archiveTar:
			mode = "untar"
		default:
			return "", errors.New("不支持此压缩文件格式")
		}
	}
	return strings.Join([]string{"sh -c", shellQuote(archiveScript), "sshsail-archive", mode, shellQuote(path.Clean(dir)), shellQuote(source), shellQuote(target), "2>&1"}, " "), nil
}

func (b *browser) archive(name string, pack bool) {
	dir := b.dir
	action, target := "解压到新目录", archiveFolderName(name)
	if pack {
		action, target = "压缩文件夹", name+".tar.gz"
	}
	b.input(action, "名称", target, func(value string) error {
		command, err := archiveCommand(dir, name, value, pack)
		if err != nil {
			return err
		}
		var shared *sshconn.Conn
		if b.owner != nil && b.owner.term != nil {
			if session, ok := b.owner.term.link.(nativeShell); ok {
				shared = session.conn
			}
		}
		b.archiveJobs++
		b.archiveIndicator.Hidden(false).Busy(true)
		b.message("")
		go b.runArchive(dir, command, shared)
		return nil
	})
}

func (b *browser) runArchive(dir, command string, conn *sshconn.Conn) {
	var err error
	if conn == nil {
		conn, _, err = nativeSSHConnect(b.ctx, b.profile, false, false)
		if err == nil {
			defer conn.Close()
		}
	}
	var output []byte
	if err == nil {
		output, err = conn.RunCommand(b.ctx, command, 8192)
	}
	b.app.post(func() {
		b.archiveJobs--
		b.archiveIndicator.Busy(b.archiveJobs > 0).Hidden(b.archiveJobs == 0)
		if b.ctx.Err() != nil {
			return
		}
		if err != nil {
			b.messageError(strings.TrimSpace(string(output) + " " + err.Error()))
			return
		}
		if b.dir == dir {
			b.read(dir)
		}
	})
}
