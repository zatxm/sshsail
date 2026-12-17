package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/ncruces/zenity"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/sftpclient"
	"golang.org/x/crypto/ssh"
)

func (a *workspace) chooseScriptFolder(start string, chosen func(string)) {
	if start == "" || !filepath.IsAbs(start) {
		start, _ = os.UserHomeDir()
	}
	a.filePicker(a.tr("选择本地文件夹"), a.tr("选择"), start, false, func(folder string) {
		chosen(filepath.Clean(folder))
	}, zenity.Directory())
}

func (a *workspace) prepareScriptFolder(panel *scriptRunPanel, script, command, preset string) {
	run := &panel.run
	remote := run.target.profile != nil
	localPath := ui.Text("").Clip().SelectableText().FillWidth().Hidden(true)
	summary := ui.WrappedText("").Muted().FillWidth().Hidden(true)
	destination := ui.TextInput("").FloatingLabel(a.tr("远端接收目录")).FillWidth().Hidden(!remote)
	baseHint := ui.WrappedText(a.tr("相对路径以远端登录目录为准")).Muted().FontSize(12).FillWidth().Hidden(true)
	var selected string
	var selecting bool
	choose := ui.Button(a.tr("选择本地文件夹"), nil)
	buttonText := "运行脚本"
	if remote {
		buttonText = "上传并运行"
	}
	launch := ui.PrimaryButton(a.tr(buttonText), nil)
	panel.refreshSetup = func() {
		active := a.activeScriptSession(panel)
		choose.Disabled(!active || selecting).Busy(selecting)
		destination.Disabled(!active || selecting)
		launch.Disabled(!active || selecting || selected == "" || remote && !validScriptDestination(destination.Text()))
		baseHint.Hidden(!remote || destination.Text() == "" || path.IsAbs(destination.Text()))
	}
	destination.OnChange(func(string) {
		if panel.refreshSetup != nil {
			panel.refreshSetup()
		}
	})
	inspect := func(folder string) {
		selected, selecting = "", true
		localPath.SetText(folder).Tooltip(folder).Hidden(false)
		summary.Hidden(true)
		run.failed, run.result = false, a.tr("正在读取文件夹…")
		ctx, cancel := context.WithCancel(run.target.ctx)
		panel.cancelSetup = cancel
		panel.refresh()
		go func() {
			files, bytes, err := inspectScriptFolder(ctx, folder, remote)
			a.post(func() {
				if a.scriptPanel != panel || run.done {
					return
				}
				interrupted := ctx.Err() != nil
				cancel()
				panel.cancelSetup = nil
				selecting = false
				run.result = ""
				if interrupted {
					run.failed, run.result = true, a.tr("目标终端正忙或已断开")
				} else if err != nil {
					run.failed, run.result = true, a.trf("无法读取文件夹：%s", a.tr(err.Error()))
				} else {
					selected = folder
					summary.SetText(a.trf("%d 个文件 · %s", files, sizeText(bytes))).Hidden(false)
					if remote {
						name := filepath.Base(folder)
						if name == string(filepath.Separator) || name == "." {
							name = "upload"
						}
						destination.SetText(path.Join(run.target.dir, name))
					}
				}
				panel.refresh()
			})
		}()
	}
	choose.OnClick(func() {
		if !a.activeScriptSession(panel) || selecting {
			return
		}
		a.chooseScriptFolder(selected, func(folder string) {
			if a.activeScriptSession(panel) {
				inspect(folder)
			}
		})
	})
	launch.OnClick(func() {
		if panel.refreshSetup == nil || !a.activeScriptSession(panel) || selecting || selected == "" {
			return
		}
		remotePath := ""
		if remote {
			remotePath = destination.Text()
			if !validScriptDestination(remotePath) {
				return
			}
			remotePath = path.Clean(remotePath)
			if len(command)+1+len(shellQuote(remotePath)) > maxShellSnippetBytes {
				run.failed, run.result = true, a.tr("脚本过长，无法在终端直接运行")
				panel.refresh()
				return
			}
		}
		panel.setup.Hidden(true).Children()
		panel.refreshSetup = nil
		a.launchScript(panel, script, command, selected, remotePath)
	})
	panel.setup.Children(choose, localPath, summary, destination, baseHint, launch).Hidden(false)
	if preset != "" {
		inspect(preset)
	}
}

func inspectScriptFolder(ctx context.Context, folder string, upload bool) (int, int64, error) {
	if !filepath.IsAbs(folder) {
		return 0, 0, fs.ErrInvalid
	}
	if upload {
		return sftpclient.InspectUploadDirectory(ctx, folder)
	}
	root, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return 0, 0, err
	}
	var files int
	var size int64
	err = filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == root && !entry.IsDir() {
			return fs.ErrInvalid
		}
		if entry.Type().IsRegular() {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			files++
			size += info.Size()
		}
		return nil
	})
	return files, size, err
}

func validScriptDestination(name string) bool {
	clean := path.Clean(name)
	return strings.TrimSpace(name) != "" && clean != "." && clean != ".." && clean != "/" &&
		!strings.ContainsAny(name, "\x00\r\n")
}

func (a *workspace) launchScript(panel *scriptRunPanel, script, command, folder, destination string) {
	run := &panel.run
	target := run.target
	ctx, cancel := context.WithCancel(target.ctx)
	run.cancel, run.failed = cancel, false
	run.uploading = destination != ""
	run.result = a.tr("正在启动脚本…")
	dial := target.batch && target.profile.nativeSSH()
	if run.uploading {
		run.result = a.tr("正在上传文件夹…")
		panel.setUpload(0)
	}
	if dial {
		run.uploading = false
		run.result = a.trf("正在连接%s…", target.title)
	}
	panel.refresh()
	go func() {
		var runErr error
		upload := false
		defer func() { a.finishScript(panel, runErr, ctx.Err() != nil, upload) }()
		if dial {
			conn, _, err := nativeSSHConnect(ctx, *target.profile, false, false)
			if err != nil {
				runErr = err
				return
			}
			target.conn = conn
			stop := context.AfterFunc(ctx, conn.Cancel)
			defer func() {
				stop()
				conn.Close()
			}()
		}
		argument := folder
		if destination != "" {
			upload = true
			if dial {
				a.post(func() {
					run.uploading = true
					run.result = a.tr("正在上传文件夹…")
					panel.refresh()
				})
			}
			var shared *ssh.Client
			if target.conn != nil {
				shared = target.conn.Client()
				if shared == nil {
					runErr = errors.New("SSH连接已关闭")
					return
				}
			}
			remotePath, err := uploadScriptDirectoryWithApproval(ctx, func() (sftpclient.Remote, error) {
				return openFileBrowserRemote(ctx, *target.profile, shared)
			}, folder, destination, func(percent int) {
				a.post(func() { panel.setUpload(percent) })
			}, func(name string) error { return a.confirmScriptDirectory(ctx, panel, name) })
			if err != nil || ctx.Err() != nil {
				runErr = err
				return
			}
			upload = false
			argument = remotePath
			a.post(func() {
				run.uploading = false
				run.result = a.tr("正在启动脚本…")
				panel.refresh()
			})
		} else if folder != "" {
			info, err := os.Stat(folder)
			if err == nil && !info.IsDir() {
				err = fs.ErrInvalid
			}
			if err != nil {
				runErr = err
				return
			}
		}
		runErr = a.executeScript(ctx, panel, target, script, command, argument)
	}()
}

func (a *workspace) confirmScriptDirectory(ctx context.Context, panel *scriptRunPanel, directory string) error {
	answer := make(chan error, 1)
	if !a.app.Post(func() {
		declined := errors.New(a.trf("已保留远端目录「%s」，脚本未运行", directory))
		if a.closed || a.scriptPanel != panel || ctx.Err() != nil {
			answer <- declined
			return
		}
		run := &panel.run
		keep := ui.Button(a.tr("保留目录"), nil)
		replace := ui.PrimaryButton(a.tr("删除并重建"), nil).Background(a.cfg.colorTheme().Danger)
		finish := func(approved bool) {
			panel.cancelSetup, panel.refreshSetup = nil, nil
			panel.setup.Hidden(true).Children()
			if approved {
				run.result = a.tr("正在重建目录并上传文件…")
				panel.setUpload(0)
			}
			panel.refresh()
			if approved {
				answer <- nil
			} else {
				answer <- declined
			}
		}
		panel.cancelSetup = func() { finish(false) }
		panel.refreshSetup = func() {
			replace.Disabled(!a.activeScriptSession(panel) || ctx.Err() != nil)
		}
		keep.OnClick(func() { finish(false) })
		replace.OnClick(func() {
			if a.activeScriptSession(panel) && ctx.Err() == nil {
				finish(true)
			}
		})
		run.result = a.tr("远端目录已存在")
		panel.setup.Children(ui.WrappedText(directory).SelectableText().FillWidth(),
			ui.WrappedText(a.tr("删除并重建会清除该目录中的全部内容。")).Muted().FillWidth(),
			ui.Row(keep, replace).Gap(8)).Hidden(false)
		if b := a.scriptBatch; b != nil && b.active == panel {
			a.selectBatchHost(b, b.activeIndex)
		}
		panel.refresh()
	}) {
		return context.Canceled
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-answer:
		return errors.Join(err, ctx.Err())
	}
}

// Keep the file worker isolated from the workspace's other transfers. A
// canceled upload must never be mistaken for a completed script argument.
func uploadScriptDirectory(ctx context.Context, open func() (sftpclient.Remote, error), local, destination string, progress func(int)) (string, error) {
	return uploadScriptDirectoryWithApproval(ctx, open, local, destination, progress, nil)
}

func uploadScriptDirectoryWithApproval(ctx context.Context, open func() (sftpclient.Remote, error), local, destination string, progress func(int), approve func(string) error) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !validScriptDestination(destination) {
		return "", fs.ErrInvalid
	}
	destination = path.Clean(destination)
	resolved := destination
	worker := sftpclient.NewWorker(func() (sftpclient.Remote, error) {
		remote, err := open()
		if err != nil || path.IsAbs(destination) {
			return remote, err
		}
		stop := context.AfterFunc(ctx, func() { _ = remote.Close() })
		home, err := remote.Getwd()
		if !stop() {
			return nil, ctx.Err()
		}
		if err != nil || !path.IsAbs(home) {
			_ = remote.Close()
			if err == nil {
				err = fs.ErrInvalid
			}
			return nil, err
		}
		resolved = path.Join(home, destination)
		return remote, nil
	}, nil)
	defer worker.Close()
	id, ok := worker.QueueUploadNewOrEmptyDirectory(local, destination)
	if !ok {
		return "", sftpclient.ErrCanceled
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	last := 0
	for {
		select {
		case <-ctx.Done():
			worker.CancelTransfer(id)
			return "", ctx.Err()
		case result, ok := <-worker.Results():
			if !ok {
				return "", sftpclient.ErrCanceled
			}
			if result.TransferID != id {
				continue
			}
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if result.Err != nil {
				conflict, exists := errors.AsType[*sftpclient.ConflictError](result.Err)
				if !exists || !conflict.IsDirectory() || !path.IsAbs(resolved) || resolved == "/" ||
					(conflict.Path != destination && conflict.Path != resolved) || approve == nil {
					return "", result.Err
				}
				ask := approve
				approve = nil
				if err := ask(resolved); err != nil {
					return "", err
				}
				if err := ctx.Err(); err != nil {
					return "", err
				}
				id, ok = worker.QueueRebuildUploadDirectory(local, resolved, conflict)
				if !ok {
					return "", sftpclient.ErrCanceled
				}
				last = 0
				continue
			}
			progress(100)
			return resolved, nil
		case <-ticker.C:
			snapshot, _ := worker.PanelUpload()
			if percent, ok := snapshot.UploadPercent(); ok && percent != last {
				last = percent
				progress(percent)
			}
		}
	}
}
