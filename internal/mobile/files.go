package mobile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/pkg/sftp"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sftpclient"
)

func (s *session) fileClient(ctx context.Context) (*sftp.Client, func(), error) {
	client := s.conn.Client()
	if client == nil {
		return nil, nil, errors.New("会话已断开")
	}
	c, err := sftp.NewClient(client)
	if err != nil {
		return nil, nil, errors.New("无法打开 SFTP，请检查服务器配置")
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	return c, func() {
		if stop() {
			c.Close()
		}
	}, nil
}

func (s *session) files() {
	a := s.a
	back := s.view
	if s.h.Protocol == "SFTP" {
		back = a.sessionList
	}
	list := ui.Column().Fill()
	bar := row().Padding(6, 14)
	area := col(bar, list).Gap(0).Fill()
	reload := glyph("更多", nil)
	upload := action("上传", nil).Disabled(true)
	a.show("远程文件", back, area, upload)
	if s.h.Protocol == "SFTP" {
		a.active = s
	}
	dir := s.path
	ctx := a.page
	task(a, "正在读取文件…", nil, func(ctx context.Context) ([]os.FileInfo, error) {
		c, closeClient, err := s.fileClient(ctx)
		if err != nil {
			return nil, err
		}
		defer closeClient()
		if dir == "" {
			dir, err = c.Getwd()
			if err != nil {
				return nil, err
			}
		}
		entries, err := c.ReadDir(dir)
		slices.SortFunc(entries, func(x, y os.FileInfo) int {
			if x.IsDir() != y.IsDir() {
				if x.IsDir() {
					return -1
				}
				return 1
			}
			return strings.Compare(x.Name(), y.Name())
		})
		return entries, err
	}, func(files []os.FileInfo) {
		s.path = dir
		reload.OnClick(func() {
			a.doc.ShowDialog(ui.Dialog("远程文件", col(button("刷新", func() { a.doc.CloseDialog(); s.files() }), button("新建目录", func() {
				a.doc.CloseDialog()
				input := field("目录名称", "")
				a.doc.ShowDialog(ui.Dialog("新建目录", input, button("取消", a.doc.CloseDialog), primary("新建", func() {
					name := strings.TrimSpace(input.Text())
					a.doc.CloseDialog()
					if !component(name) {
						a.fail(errors.New("目录名称无效"))
						return
					}
					task(a, "正在创建…", area, func(ctx context.Context) (string, error) {
						c, closeClient, e := s.fileClient(ctx)
						if e != nil {
							return "", e
						}
						defer closeClient()
						return name, c.Mkdir(path.Join(dir, name))
					}, func(string) { s.files() })
				})))
			})), button("取消", a.doc.CloseDialog)))
		})
		bar.Children(action("上级", func() { s.path = path.Dir(dir); s.files() }).Disabled(dir == "/"), ui.Text(dir).Clip().Grow(1), reload)
		upload.Disabled(false).OnClick(func() {
			task(a, "正在上传…", area, func(ctx context.Context) (string, error) {
				f, e := a.pick("")
				if e != nil {
					return "", e
				}
				defer f.Close()
				if !component(f.Name()) {
					return "", errors.New("文件名无效")
				}
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				c, closeClient, e := s.fileClient(ctx)
				if e != nil {
					return "", e
				}
				defer closeClient()
				dest := path.Join(dir, f.Name())
				out, e := c.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_EXCL)
				if e != nil {
					return "", errors.New("无法创建文件，请检查权限或同名文件")
				}
				_, e = io.Copy(out, f)
				if closeErr := out.Close(); e == nil {
					e = closeErr
				}
				if e != nil {
					_ = c.Remove(dest)
				}
				return f.Name(), e
			}, func(string) { s.files(); a.transferSuccess("上传完成") })
		})
		if len(files) == 0 {
			list.Children(hint("空目录").Padding(18))
			return
		}
		list.Children(virtual(len(files), 68, func(i int) *ui.Element {
			f := files[i]
			name := f.Name()
			info := size(float64(f.Size()))
			if f.IsDir() {
				info = "目录"
			}
			item := row(col(title(name), hint(info+"   "+f.ModTime().Format("2006-01-02 15:04"))).Gap(4).Grow(1).Clip(), icon("进入", muted)).Height(67).Padding(0, 16).Background(white).OnClick(func() {
				if !component(name) || a.page != ctx {
					return
				}
				remote := path.Join(dir, name)
				if f.IsDir() {
					s.path = remote
					s.files()
					return
				}
				a.confirm("下载文件", name+" · "+info, "下载", func() {
					task(a, "正在下载…", area, func(ctx context.Context) (string, error) {
						c, closeClient, e := s.fileClient(ctx)
						if e != nil {
							return "", e
						}
						defer closeClient()
						in, e := c.Open(remote)
						if e != nil {
							return "", e
						}
						defer in.Close()
						file, e := a.pick(sftpclient.SafeLocalName(name))
						if e != nil {
							return "", e
						}
						n, e := io.Copy(file, in)
						if closeErr := file.Close(); e == nil {
							e = closeErr
						}
						if e == nil && f.Mode().IsRegular() && n != f.Size() {
							e = errors.New("文件大小已变化，请重新下载")
						}
						return name, e
					}, func(name string) { a.success("已下载 · " + name) })
				})
			})
			return col(item, ui.Separator()).Gap(0)
		}))
	})
}
func component(name string) bool {
	return validName(name) && name != "." && name != ".." && !strings.ContainsAny(name, "/\\")
}
func size(n float64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	for i, u := range units {
		if n < 1024 || i == len(units)-1 {
			return fmt.Sprintf("%.1f %s", n, u)
		}
		n /= 1024
	}
	return ""
}
