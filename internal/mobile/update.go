package mobile

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"time"

	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/app"
	"github.com/zatxm/sshsail/internal/backup"
)

func (s state) updateProxy() bool {
	return get[struct{ UseUpdateProxy bool }](s.Items, "proxy/preferences").UseUpdateProxy
}

func (a *phone) updates() {
	auto := ui.Switch("", !a.DisableAutoUpdate).Label("自动更新")
	auto.OnToggle(func(on bool) {
		s := a.state
		s.DisableAutoUpdate = !on
		if !a.save(s) {
			auto.SetChecked(!a.DisableAutoUpdate)
			return
		}
		a.scheduleUpdate(6 * time.Hour)
		if on {
			a.checkUpdate(false)
		}
	})
	proxy := ui.Switch("", a.updateProxy()).Label("更新代理")
	proxy.OnToggle(func(on bool) {
		if on && a.Proxy == "" {
			proxy.SetChecked(false)
			a.fail(errors.New("请先在「设置 → 代理」填写代理地址"))
			return
		}
		a.change(func(items backup.Records) error {
			fields := get[backup.Records](items, "proxy/preferences")
			if fields == nil {
				fields = backup.Records{}
			}
			put(fields, "UseUpdateProxy", on)
			put(fields, "ProxyURL", a.Proxy)
			put(items, "proxy/preferences", fields)
			return nil
		}, func() { a.info("") })
		proxy.SetChecked(a.updateProxy())
	})
	source := "GitHub Releases"
	if runtime.GOOS == "ios" {
		source = "App Store"
	}
	detail := "启动时及前台每6小时检查，确认后更新。"
	if version == development {
		detail = "仅提醒正式版更新，两个版本的数据独立。"
	}
	a.show("应用更新", a.settings, scroll(
		tile(row(app.MobileIcon("refresh", 22, blue), title("SshSail").Grow(1), badge(version)), hint(source)),
		section(row(ui.Text("自动更新").Grow(1), auto).Height(52),
			row(ui.Text("使用代理").Grow(1), proxy).Height(52)),
		hint(detail).FillWidth(), primary("检查更新", func() { a.checkUpdate(false) })))
}

func (a *phone) canAutoUpdate() bool {
	return !a.DisableAutoUpdate && !a.background && !a.locked && !a.busy && !a.syncing &&
		a.rootPage && !a.doc.OverlayOpen()
}

func (a *phone) scheduleUpdate(delay time.Duration) {
	if a.stopUpdateTimer != nil {
		a.stopUpdateTimer()
		a.stopUpdateTimer = nil
	}
	if a.DisableAutoUpdate || a.win == nil {
		return
	}
	a.stopUpdateTimer = a.win.After(delay, func() {
		if !a.canAutoUpdate() || a.checkingUpdate != nil {
			a.scheduleUpdate(time.Minute)
			return
		}
		a.checkUpdate(true)
		a.scheduleUpdate(6 * time.Hour)
	})
}

func updateError(err error) error {
	var network *url.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("检查更新超时，请稍后重试")
	case errors.As(err, &network):
		return errors.New("无法连接更新服务，请检查网络和代理设置")
	default:
		return fmt.Errorf("检查更新失败：%w", err)
	}
}

func (a *phone) checkUpdate(auto bool) {
	if a.checkingUpdate == a.page {
		return
	}
	a.checkingUpdate = a.page
	if !auto {
		a.info("正在检查更新…")
	}
	current := version
	if current == development {
		current = "0.0.0"
	}
	ctx, useProxy, proxy := a.page, a.updateProxy(), a.Proxy
	go func() {
		u, err := app.CheckAppUpdate(ctx, current, runtime.GOOS, "", useProxy, proxy)
		a.Post(func() {
			if a.checkingUpdate == ctx {
				a.checkingUpdate = nil
			}
			if ctx.Err() != nil || auto && (!a.canAutoUpdate() || err != nil || !u.Newer) {
				return
			}
			if err != nil {
				a.fail(updateError(err))
				return
			}
			if !auto {
				a.info("")
			}
			if !u.Newer {
				a.success("已是最新版本")
				return
			}
			if version == development {
				if auto && a.TestNotified == u.Version {
					return
				}
				if a.TestNotified != u.Version {
					s := a.state
					s.TestNotified = u.Version
					a.save(s)
				}
			}
			if runtime.GOOS == "ios" || version == development {
				a.confirm("最新正式版", "SshSail "+u.Version, "查看版本", func() {
					if !a.browse(u.NotesURL) {
						a.fail(errors.New("无法打开版本页面"))
					}
				})
				return
			}
			if u.Asset.Name == "" {
				if !auto {
					a.info("新版 Android 安装包尚未就绪，请稍后重试")
				}
				return
			}
			msg := fmt.Sprintf("SshSail %s · %.1f MiB\n更新会断开连接，请先保存。", u.Version, float64(u.Asset.Size)/(1<<20))
			a.confirm("发现新版本", msg, "下载更新", func() { a.downloadUpdate(u) })
		})
	}()
}

func (a *phone) downloadUpdate(u app.AppUpdate) {
	bar := ui.Progress(0).FillWidth().Height(6).Label("下载进度")
	progress := ui.Text("0%").TextColor(blue)
	a.show("应用更新", a.updates, scroll(tile(title("SshSail "+u.Version), bar, progress),
		button("取消下载", a.updates)))
	path := filepath.Join(a.store.dir, "update.apk")
	useProxy, proxy := a.updateProxy(), a.Proxy
	ctx := a.page
	a.info("正在下载并校验安装包…")
	go func() {
		err := u.Download(ctx, useProxy, proxy, path, func(n int) {
			a.Post(func() {
				if ctx.Err() == nil {
					bar.SetValue(float64(n) / 100)
					progress.SetText(fmt.Sprintf("%d%%", n))
				}
			})
		})
		a.Post(func() {
			if ctx.Err() != nil {
				return
			}
			a.updates()
			if err != nil {
				a.fail(errors.New("更新下载或校验失败，请检查网络后重试"))
				return
			}
			install := func() {
				if a.install == nil || !a.install(u.Version) {
					a.fail(errors.New("无法打开系统安装程序"))
				}
			}
			if a.background {
				a.confirm("下载完成", "安装 SshSail "+u.Version+"？", "安装", install)
			} else {
				install()
			}
		})
	}()
}
