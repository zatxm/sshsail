package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/sshsail/assets"
	"go.uber.org/zap"
)

var version string

// Run starts SshSail or handles one of its command-line entry points.
func Run(buildVersion string) {
	version = buildVersion
	if len(os.Args) == 2 && os.Args[1] == "mcp-directory" {
		var err error
		runningDataDir, err = configuredDataDirectory()
		if err == nil {
			initCredentialStore(runningDataDir)
			err = mcpDirectory(os.Stdin, os.Stdout)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "mcp-bridge" {
		if err := mcpBridge(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if os.Getenv("SSHSAIL_ASKPASS") == "1" {
		os.Exit(askpass())
	}
	ver := flag.Bool("version", false, "显示版本")
	windowed := flag.Bool("windowed", false, "以窗口模式启动")
	gpu := flag.Bool("gpu", false, "启用GPU呈现")
	cpu := flag.Bool("cpu", false, "使用CPU呈现")
	var setDir string
	var printDir bool
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		flag.Func("set-data-dir", "安装时选择用户数据目录", func(dir string) error {
			if !filepath.IsAbs(dir) {
				return errors.New("请选择绝对路径")
			}
			setDir = dir
			return nil
		})
		flag.BoolVar(&printDir, "print-data-dir", false, "显示当前用户数据目录")
	}
	flag.Parse()
	if *ver {
		fmt.Println(appName, version)
		return
	}
	if printDir {
		dir, err := configuredDataDirectory()
		if err != nil {
			zap.Must(zap.NewProduction()).Fatal("读取用户数据目录失败", logError(err))
		}
		fmt.Println(dir)
		return
	}
	previous := previousWorkspace()
	lock, err := prepareStorage(setDir)
	if err != nil {
		zap.Must(zap.NewProduction()).Fatal("准备用户数据目录失败", logError(err))
	}
	defer lock.Close()
	if setDir != "" {
		return
	}
	runningDataDir, err = configuredDataDirectory()
	if err != nil {
		zap.Must(zap.NewProduction()).Fatal("读取用户数据目录失败", logError(err))
	}
	initCredentialStore(runningDataDir)
	logs := initLogging(runningDataDir)
	defer logs.close()
	logger := zap.L()
	if e := recoverRestore(runningDataDir); e != nil {
		logger.Fatal("恢复数据失败", logError(e))
	}
	s, err := loadSettings()
	if err != nil {
		logger.Fatal("读取设置失败", logError(err))
	}
	logo, err := png.Decode(strings.NewReader(assets.IconPNG))
	if err != nil {
		logger.Fatal("读取应用图标失败", logError(err))
	}
	a := &workspace{logo: logo, cfg: s, focused: true, logs: logs}
	defer func() {
		if a.restartPipe != nil {
			_ = a.restartPipe.Close()
		}
	}()
	a.machine, _ = os.Hostname()
	a.promptGate = make(chan struct{}, 1)
	a.ctx, a.cancel = context.WithCancel(context.WithValue(context.Background(), promptWorkspace{}, a))
	a.app = fego.NewAppWithOptions(fego.AppOptions{ID: "io.github.zatxm.SshSail", Name: appName, Icon: logo})
	logs.notify = func() {
		a.post(func() {
			if p := a.preferences; a.page == "logs" && p != nil && p.refreshLogs != nil {
				p.refreshLogs()
			}
		})
	}
	logs.configure(s.Logs)
	a.guard, err = newGuard(runningDataDir)
	if err != nil {
		logger.Fatal("读取应用锁失败", logError(err))
	}
	a.guard.windows[a] = struct{}{}
	a.build()
	var startErr error
	restoreBackend := selectDisplayBackend(s.Display)
	a.app.WhenReady(func() {
		// Fego has chosen its backend; keep the choice out of child shells and restarts.
		restoreBackend()
		const blankTitle = " " // An empty title defaults to the application name in Fego.
		title := blankTitle
		if runtime.GOOS == "linux" && !a.nativeWayland() {
			// Identify the X11 window before attaching remote desktop surfaces.
			title = fmt.Sprintf("%s · %d", appName, os.Getpid())
		}
		initial := s.initialWindow(runningDataDir, *windowed)
		a.lastWindow = initial
		a.w, startErr = a.app.NewWindow(fego.WindowOptions{
			Title: title, Width: initial.Width, Height: initial.Height,
			MinWidth: minWindowWidth, MinHeight: minWindowHeight,
			Content: a, TitleBarIcon: logo, X11Render: true, GPU: (s.GPU || *gpu) && !*cpu,
		})
		if startErr != nil {
			return
		}
		if startErr = a.initDesktop(title, previous); startErr != nil {
			a.w.Close()
			return
		}
		if title != blankTitle {
			a.w.SetTitle(blankTitle)
		}
		a.w.OnReady(func() {
			if initial.Maximized {
				if runtime.GOOS == "linux" {
					a.lastWindow.Maximized = a.w.Maximized()
					a.startupRestore = &initial
				}
				a.w.SetMaximized(true)
			} else if runtime.GOOS == "linux" {
				// GNOME may auto-maximize a newly mapped window, replacing its normal dimensions.
				a.w.SetMaximized(false)
				a.w.SetSize(initial.Width, initial.Height)
			}
		})
		start := func() {
			if runtime.GOOS == "windows" {
				a.selectTab(nil)
			} else {
				a.openTerm(nil)
			}
			a.ensureMCP()
			if a.cfg.AutoCheckUpdates {
				a.checkAppUpdate(true)
			}
		}
		launch := func() {
			if a.isLocked() {
				a.guardReady = start
			} else {
				start()
			}
		}
		waiting := a.deferStart(launch)
		// Wayland restart handoff waits for the first frame. A locked workspace
		// must draw its unlock screen before it can start accepting input.
		if a.isLocked() {
			a.blockWorkspace()
		}
		if !waiting {
			launch()
		}
		a.guardTick()
		logger.Info("桌面已启动", zap.String("version", version), zap.String("os", runtime.GOOS), zap.String("arch", runtime.GOARCH))
	})
	err = a.app.Run()
	if err = errors.Join(startErr, err); err != nil {
		logger.Fatal("运行桌面失败", logError(err))
	}
	logger.Info("桌面已退出", zap.Bool("restart", a.restartPath != ""))
	if a.restartPath != "" {
		cmd := exec.Command(a.restartPath, os.Args[1:]...)
		if err := cmd.Start(); err != nil {
			logger.Fatal("重启应用失败", logError(err))
		}
		_ = cmd.Process.Release()
	}
}
