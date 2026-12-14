package main

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zatxm/fego/v26"
	"github.com/zatxm/fego/v26/ui"
	"github.com/zatxm/sshsail/internal/term"
	"go.uber.org/zap"
)

//go:embed assets/sshsail.png
var iconData []byte

var version = "26.1204.180723"

const minWindowWidth, minWindowHeight = 1036, 640
const appName = "SshSail"

type tab struct {
	visitID     string
	mcpID       string
	remote      *remoteTab
	title       string
	customTitle string
	profile     *Profile
	platformTab
	term    *terminalTab
	visible bool
	bounds  image.Rectangle
}

type settingsTab struct {
	tab
	page        string
	resume      func()
	pairLayouts []func()
	parents     []func()

	refreshUpdate func()
}

type workspace struct {
	monitorPane                                    *ui.Element
	monitor                                        *monitorPanel
	monitorWorker                                  *monitorWorker
	monitorWidth                                   float32
	monitorUnfocused                               bool
	scriptPane                                     *ui.Element
	scriptPanel                                    *scriptRunPanel
	scriptPaneOpen, scriptPaneDrag                 bool
	preferences                                    *settingsTab
	toolbox                                        *toolboxTab
	toolboxNav                                     *ui.Element
	update                                         appUpdateState
	toast                                          noticeToast
	caretPeriod                                    time.Duration
	caretChecked                                   time.Time
	termFace, systemFace                           terminalFontStyle
	fontSelection                                  terminalDisplay
	modelCancel                                    context.CancelFunc
	syncStatus                                     string
	syncTests                                      map[string]*syncConnectionTest
	backupTargetID                                 string
	nextSync, nextMCPPrune                         time.Time
	aiModel, chatID                                string
	chatWriteDone                                  <-chan struct{}
	aiNav, aiOpenAction, aiPane, aiRow             *ui.Element
	aiHistory                                      *chatHistoryPopup
	aiHistorySlot                                  *ui.Element
	completionLayer, completionCard                *ui.Element
	completionOwner                                *terminalTab
	completionBounds                               ui.Rect
	completionIndex                                []string
	completionIndexStarted                         bool
	completionToggleHeld                           string
	aiPaneOpen, aiPaneDrag                         bool
	aiPanePage                                     string
	aiPaneContext                                  func()
	aiDraft                                        string
	aiImages                                       []chatImage
	aiAgent                                        bool
	aiTarget                                       *tab
	aiRisk                                         *int
	journal                                        *visitWriter
	aiProviderID                                   string
	aiProviderPage                                 int
	guard                                          *appGuard
	lockView                                       fego.View
	guardReady, guardTimer                         func()
	aiCancel                                       context.CancelFunc
	aiGeneration                                   uint64
	aiChat                                         []chatTurn
	mcp                                            *mcpService
	backupCancel                                   context.CancelFunc
	backupBusy                                     bool
	backupMode                                     string
	notes                                          *notesView
	notesExpanded                                  bool
	modalBackdrop                                  *ui.Element
	noteLayer                                      *ui.Element
	noteOwner                                      *tab
	noteDrag, noteResizing, noteResizeCursor       bool
	preferredNoteWidth, noteResizeOffset           float32
	restartPath                                    string
	restartPipe                                    *os.File
	restartHandoff                                 *os.File
	restartNav                                     *ui.Element
	notesNav                                       *ui.Element
	promptGate                                     chan struct{}
	dialogs                                        []modal
	footer, actions, snippetsNav                   *ui.Element
	collapsedSnippets                              map[string]bool
	recordingWrites                                sync.WaitGroup
	recordingPaths                                 map[string]bool
	hideBars                                       bool
	app                                            *fego.Application
	w                                              *fego.Window
	d                                              *desktop
	doc                                            *ui.Document
	view                                           fego.View
	logo                                           image.Image
	lastWindow                                     windowState
	startupRestore                                 *windowState
	windowContentScale                             float32
	cfg                                            Settings
	tabs                                           []*tab
	active                                         *tab // Last selected terminal or remote desktop, including while viewing settings.
	rail, bar, body, status, canvas                *ui.Element
	hostPanel, panelContent, controlBody, fileSlot *ui.Element
	fileView                                       *browser
	fileViews                                      map[fileSession]*browser
	fileCopy                                       *fileCopySelection
	filesExpanded                                  bool
	hostPanelOpen                                  bool
	panelSection                                   controlKind
	hostPanelWidth, preferredPanelWidth            float32
	panelDragging, panelResizeCursor               bool
	panelDragOffset                                float32
	controlList                                    *ui.VirtualListView
	controlQueries                                 map[controlKind]string
	controlTitle, controlCollapse, controlClose    *ui.Element
	controlRows                                    []controlRow
	hostsCollapsed, keysExpanded, snippetsExpanded bool
	lastHostClick                                  time.Time
	lastHostName                                   string
	copiedHostName                                 string
	collapsedGroups                                map[string]bool
	controlKeys                                    []Identity
	controlFileKeys                                map[string]keyDetails
	controlKeyError                                string
	controlKeyRequest                              uint64
	controlKeysLoaded                              bool
	stopSlide                                      func()
	hostsNav, keychainNav                          *ui.Element
	loginCard, lockNav, settingsNav                *ui.Element
	recordShortcut                                 *shortcutRecorder
	page                                           string
	navWidth                                       int
	focused                                        bool
	uiTyping                                       bool
	tabEdit                                        *tabTitleEdit
	lastTitleClick                                 time.Time
	lastTitleTab                                   *tab
	tabStrip                                       []tabStripItem
	tabStripStart                                  int
	tabDrag                                        tabDragState
	fileDialogOpen                                 bool
	blinking                                       *terminalTab
	stopBlink                                      func()
	uiCursor, notebookCursor                       string
	textCursor, closed                             bool
	sessionCaret                                   image.Rectangle
	visibleRemote                                  *tab
	machine                                        string
	cancel                                         context.CancelFunc
	ctx                                            context.Context
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "mcp-directory" {
		var err error
		runningDataDir, err = configuredDataDirectory()
		if err == nil {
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
			zap.Must(zap.NewProduction()).Fatal("读取用户数据目录失败", zap.Error(err))
		}
		fmt.Println(dir)
		return
	}
	previous := previousWorkspace()
	lock, err := prepareStorage(setDir)
	if err != nil {
		zap.Must(zap.NewProduction()).Fatal("准备用户数据目录失败", zap.Error(err))
	}
	defer lock.Close()
	if setDir != "" {
		return
	}
	runningDataDir, err = configuredDataDirectory()
	if err != nil {
		zap.Must(zap.NewProduction()).Fatal("读取用户数据目录失败", zap.Error(err))
	}
	closeLog := initLogging()
	defer closeLog()
	logger := zap.L()
	if e := recoverRestore(runningDataDir); e != nil {
		logger.Fatal("恢复数据失败", zap.Error(e))
	}
	s, err := loadSettings()
	if err != nil {
		logger.Fatal("读取设置失败", zap.Error(err))
	}
	logo, err := png.Decode(bytes.NewReader(iconData))
	if err != nil {
		logger.Fatal("读取应用图标失败", zap.Error(err))
	}
	a := &workspace{logo: logo, cfg: s, focused: true}
	defer func() {
		if a.restartPipe != nil {
			_ = a.restartPipe.Close()
		}
	}()
	a.machine, _ = os.Hostname()
	a.promptGate = make(chan struct{}, 1)
	a.ctx, a.cancel = context.WithCancel(context.WithValue(context.Background(), promptWorkspace{}, a))
	a.app = fego.NewAppWithOptions(fego.AppOptions{ID: "io.github.zatxm.SshSail", Name: appName, Icon: logo})
	a.guard, err = newGuard(runningDataDir)
	if err != nil {
		logger.Fatal("读取应用锁失败", zap.Error(err))
	}
	a.guard.windows[a] = struct{}{}
	a.build()
	var startErr error
	restoreBackend := selectDisplayBackend(s.Display)
	a.app.WhenReady(func() {
		// Fego has chosen its backend; keep the choice out of child shells and restarts.
		restoreBackend()
		title := appName
		if runtime.GOOS == "linux" && !a.nativeWayland() {
			// The X11 surface connection identifies this window before the UI starts.
			title = fmt.Sprintf("%s · %d", appName, os.Getpid())
		}
		initial := s.initialWindow(runningDataDir, *windowed)
		a.lastWindow = initial
		a.w, startErr = a.app.NewWindow(fego.WindowOptions{
			Title: title, Width: initial.Width, Height: initial.Height,
			MinWidth: minWindowWidth, MinHeight: minWindowHeight,
			Content: a, X11Render: true, GPU: (s.GPU || *gpu) && !*cpu,
		})
		if startErr != nil {
			return
		}
		if startErr = a.initDesktop(title, previous); startErr != nil {
			a.w.Close()
			return
		}
		if title != appName {
			a.w.SetTitle(appName)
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
				a.blockWorkspace()
			} else {
				start()
			}
		}
		if !a.deferStart(launch) {
			launch()
		}
		a.guardTick()
		logger.Info("桌面已启动", zap.String("version", version))
	})
	err = a.app.Run()
	if err = errors.Join(startErr, err); err != nil {
		logger.Fatal("运行桌面失败", zap.Error(err))
	}
	if a.restartPath != "" {
		cmd := exec.Command(a.restartPath, os.Args[1:]...)
		if err := cmd.Start(); err != nil {
			logger.Fatal("重启应用失败", zap.Error(err))
		}
		_ = cmd.Process.Release()
	}
}
func (a *workspace) confirmRestart() {
	restart := func() {
		if a.notes != nil && !a.notes.flush() {
			return
		}
		path, err := os.Executable()
		if err != nil {
			a.notice(err.Error())
			return
		}
		a.doc.CloseDialog()
		a.saveWindowState()
		if err := a.beginRestart(path); err != nil {
			a.notice(err.Error())
		}
	}
	a.showDialog(ui.Dialog(a.tr("重启应用"), ui.Text(a.tr("确定重启SshSail？当前会话将关闭。")), ui.Button(a.tr("取消"), a.doc.CloseDialog), ui.PrimaryButton(a.tr("重启"), restart)), nil)
}

func (a *workspace) post(fn func()) {
	a.app.Post(func() {
		if !a.closed {
			fn()
		}
	})
}

type workspaceUIHost struct {
	*fego.Window
	workspace *workspace
}

func (h workspaceUIHost) Size() (int, int, float32) {
	return h.workspace.layoutWindowContent(h.Window.Size())
}

func (h workspaceUIHost) SetCursor(cursor string) {
	a := h.workspace
	a.uiCursor = cursor
	if !a.textCursor && !a.panelResizeCursor && a.notebookCursor == "" {
		h.Window.SetCursor(cursor)
	}
}

func (h workspaceUIHost) TextInput(active bool, caret image.Rectangle) {
	h.workspace.setUIInput(h.Window, active, caret)
}

func (h workspaceUIHost) SetAccessibility(nodes []fego.AccessNode) {
	a := h.workspace
	a.captureNotebookCaret(nodes)
	if reader := a.noteReaderFocus(); reader != nil {
		reader.selection = fego.AccessNode{}
		for _, node := range nodes {
			if node.Focused && node.Label == a.tr("笔记内容") {
				reader.selection = node
				break
			}
		}
	}
	h.Window.SetAccessibility(nodes)
}

func (h workspaceUIHost) SetClipboard(text string) {
	if reader := h.workspace.noteReaderFocus(); reader != nil {
		text = reader.copySelection(text)
	}
	h.Window.SetClipboard(h.workspace.filterNotebookClipboard(text, true))
}

func (h workspaceUIHost) Clipboard() string {
	text := h.Window.Clipboard()
	if text == "" {
		if c := h.workspace.editingNotebookCanvas(); c != nil && c.layer.ContainsFocus() && c.focusedEditor() != nil {
			c.pasteImage(c.caret)
		}
	}
	return h.workspace.filterNotebookClipboard(text, false)
}

func (a *workspace) Mount(h fego.Host) fego.View {
	if w, ok := h.(*fego.Window); ok {
		h = workspaceUIHost{Window: w, workspace: a}
	}
	a.view = a.doc.Mount(h)
	a.refreshSystemCaret()
	return a
}
func (a *workspace) PaintIfDirty() {
	if a.isLocked() {
		if a.lockView != nil {
			a.lockView.(interface{ PaintIfDirty() }).PaintIfDirty()
		}
		return
	}
	a.view.(interface{ PaintIfDirty() }).PaintIfDirty()
	a.applySessionNoteWrap()
	a.layoutTerminal()
}
func (a *workspace) ResetPresenter() {
	if a.lockView != nil {
		a.lockView.(interface{ ResetPresenter() }).ResetPresenter()
	}
	a.view.(interface{ ResetPresenter() }).ResetPresenter()
}
func (a *workspace) Event(e fego.Event) {
	if e.Kind == fego.Focus {
		a.monitorUnfocused = !e.Focused
		a.syncMonitor()
	}

	if e.Kind == fego.Resize && a.w != nil {
		a.captureWindowState()
	}
	if a.guardEvent(e) {
		a.cancelTabDrag()
		return
	}
	if canvas := a.editingNotebookCanvas(); canvas != nil {
		if canvas.menuEvent(e) {
			return
		}
		if (e.Kind == fego.Text || e.Kind == fego.TextEdit) &&
			strings.ContainsFunc(e.Text, notebookObjectRune) {
			e.Text = a.filterNotebookClipboard(e.Text, false)
		}
		if e.Kind == fego.PointerDown || e.Kind == fego.PointerUp || e.Kind == fego.PointerCancel {
			if e.Kind == fego.PointerUp || e.Kind == fego.PointerCancel {
				defer canvas.updateSelectionTools()
			}
			if draft := canvas.draftClickedAway(e); draft != nil {
				defer func() {
					if canvas.draft == draft {
						canvas.discardDraft()
					}
				}()
			}
		}
	}
	if a.aiHistory != nil && a.chatHistoryEvent(e) {
		return
	}
	if e.Kind == fego.Focus {
		a.focused = e.Focused
		if !e.Focused {
			a.completionToggleHeld = ""
			a.noteDrag = false
			if canvas := a.editingNotebookCanvas(); canvas != nil {
				canvas.pointer(e)
			}
		}
		if e.Focused {
			a.refreshSystemCaret()
		}
		if e.Focused && a.notes != nil && (a.noteOwner != nil || a.hostPanelOpen && a.notesExpanded || a.notebookVisible()) {
			a.notes.onFocus()
		}
		a.sessionCaret = image.Rectangle{}
		a.updateCursorBlink()
	}
	// Preserve the terminal's pointer capture until release or cancellation.
	if a.active != nil && a.active.term != nil {
		if t := a.active.term; t.dragging || t.mouse != term.MouseButtonNone {
			switch {
			case e.Kind == fego.PointerCancel || e.Kind == fego.Focus && !e.Focused || a.doc.OverlayOpen():
				t.endSelectionDrag()
				t.mouse = term.MouseButtonNone
			case t.dragging && (e.Kind == fego.PointerMove || e.Kind == fego.PointerUp):
				t.pointer(e)
				return
			}
		}
	}
	if record := a.recordShortcut; record != nil && record.panel == a.currentDialog() {
		switch e.Kind {
		case fego.KeyDown:
			record.keyDown(e)
			return
		case fego.KeyUp, fego.Text, fego.TextEdit, fego.TextSelection:
			return
		}
	}
	if a.handleTitleEdit(e) || a.handleTabPointer(e) {
		return
	}
	if a.monitorPointer(e) || !a.doc.OverlayOpen() && a.scriptPointer(e) {
		return
	}
	if a.handleNoteResize(e) || a.handlePanelResize(e) {
		return
	}
	if a.doc.OverlayOpen() {
		if n := a.notes; n != nil && n.dialog != nil && a.currentDialog() == n.dialog && n.editorKey(e) {
			return
		}
		a.setTextCursor(false)
		a.view.Event(e)
		if e.Kind == fego.Paint || e.Kind == fego.Resize {
			a.layoutNotebook()
		}
		return
	}
	if a.handleAppUpdateProgressPointer(e) {
		return
	}
	if a.completionPointer(e) {
		return
	}
	// A repeated sidebar click must also leave keyboard focus in the current control.
	if e.Kind == fego.PointerDown && e.Button == 1 && a.rail.Bounds().W > 0 {
		scale := a.contentScale()
		x, y := e.X/scale, e.Y/scale
		inside := func(button *ui.Element) bool {
			if button == nil {
				return false
			}
			r := button.Bounds()
			return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
		}
		if inside(a.selectedSectionNav()) || a.aiPaneOpen && !a.scriptPaneOpen && a.aiPanePage == "chat" && inside(a.aiNav) ||
			a.settingsVisible() && inside(a.settingsNav) || a.page == "toolbox" && inside(a.toolboxNav) {
			return
		}
	}
	if e.Kind == fego.KeyDown && e.Key == "Escape" && a.noteOwner != nil && a.notes.sessionEditing != nil && a.noteLayer.ContainsFocus() {
		a.notes.finishSessionEdit()
		return
	}
	if a.assistantPointer(e) || a.handleNoteLayerPointer(e) {
		return
	}
	if a.fileView != nil && a.fileView.handleEvent(e) {
		return
	}
	if a.notebookVisible() && a.notes.notebookEvent(e) {
		return
	}
	if a.notes != nil && a.notes.compact != nil && a.noteLayer.ContainsFocus() &&
		a.notes.compact.editorShortcut(e) {
		return
	}
	if a.handleShortcut(e) {
		return
	}
	uiPointer := false
	if a.uiTyping || a.monitor != nil && a.monitor.visible && a.monitorPane.ContainsFocus() || a.scriptPaneOpen && a.scriptPane.ContainsFocus() || a.update.progress.shown && a.update.progress.card.ContainsFocus() ||
		a.noteLayer.ContainsFocus() || a.aiPaneOpen && a.aiPane.ContainsFocus() {
		switch e.Kind {
		case fego.KeyDown, fego.KeyUp, fego.Text, fego.TextEdit, fego.TextSelection, fego.TextPreedit:
			if e.Kind == fego.KeyDown && (e.Control || e.Super) &&
				(e.Key == "c" || e.Key == "C" || e.Key == "x" || e.Key == "X") && a.noteReaderFocus() != nil {
				// Publish the latest selection before Fego copies it.
				a.view.(interface{ PaintIfDirty() }).PaintIfDirty()
			}
			a.view.Event(e)
			return
		case fego.PointerDown:
			// Let the native UI release text focus when the terminal is clicked.
			a.view.Event(e)
			uiPointer = true
		}
	}
	if a.active != nil && a.page == "" && a.active.term != nil && a.active.term.handle(e) {
		return
	}
	if a.active != nil && a.active.remote != nil && a.page == "" && a.active.remote.handle(e) {
		return
	}
	if !uiPointer {
		a.view.Event(e)
	}
	if e.Kind == fego.PointerDown {
		a.sessionCaret = image.Rectangle{}
	}
	if e.Kind == fego.Resize && a.w != nil {
		if a.contentWidth() != a.navWidth {
			a.refreshTabs()
		}
	}
	if e.Kind == fego.Paint || e.Kind == fego.Resize {
		a.applySessionNoteWrap()
		a.layoutTerminal()
	}

}
func (a *workspace) Close() {
	a.dismissNotice()
	a.saveWindowState()
	a.stopMCP()
	if a.aiCancel != nil {
		a.aiCancel()
	}
	if a.guardTimer != nil {
		a.guardTimer()
	}
	if a.guard != nil {
		delete(a.guard.windows, a)
	}
	if a.lockView != nil {
		a.lockView.Close()
	}
	if a.notes != nil {
		a.notes.close()
	}
	a.closed = true
	a.closeMonitor()
	a.stopScriptRun()
	for _, b := range a.fileViews {
		a.closeFiles(b)
	}
	a.stopCursorBlink()
	if a.stopSlide != nil {
		a.stopSlide()
	}
	a.cancel()
	for _, t := range a.tabs {
		a.release(t)
	}
	if a.journal != nil {
		close(a.journal.jobs)
		<-a.journal.done
	}
	if a.chatWriteDone != nil {
		<-a.chatWriteDone
	}
	a.recordingWrites.Wait()
	a.closeDesktop()
	a.view.Close()
}
func (a *workspace) build() {
	a.caretPeriod = cursorBlinkInterval
	a.hostsNav = iconButton("hosts", a.tr("主机"), func() { a.toggleControlSection(hostSection) }).Size(36, 37)
	a.keychainNav = iconButton("keychain", a.keysSectionLabel(), func() { a.toggleControlSection(keySection) }).Size(36, 37)
	a.snippetsNav = iconButton("command-set", a.tr("指令集"), func() { a.toggleControlSection(snippetSection) }).Size(36, 37)
	a.notesNav = iconButton("notes", a.tr("笔记"), func() { a.toggleControlSection(notesSection) }).Size(36, 37)
	a.restartNav = iconButton("refresh", a.tr("重启应用"), a.confirmRestart).Size(36, 37)
	a.lockNav = iconButton("lock", a.tr("锁定工作区"), a.lockWorkspace).Size(36, 37).Disabled(!a.canLock())
	a.aiNav = iconButton("ai", a.tr("AI"), a.assistant).Size(36, 37)
	a.updateAssistantEntries()
	a.settingsNav = iconButton("settings", a.tr("设置"), a.openSettings).Size(36, 37)
	a.toolboxNav = iconButton("toolbox", a.tr("工具箱"), a.openToolbox).Size(36, 37)
	logo := ui.Box(ui.Image(a.logo).Size(34, 34)).Height(42).Center()
	a.rail = ui.Column(logo, ui.Separator(), a.hostsNav, a.keychainNav, a.snippetsNav, a.notesNav, ui.Box().Grow(1), a.toolboxNav, a.restartNav, a.lockNav, a.aiNav, a.settingsNav).
		Width(46).FillHeight().Padding(10, 5).Gap(5).AlignItems(ui.Center)
	a.bar = ui.Row().Height(49).Gap(4).Padding(5, 10).Clip()
	a.body = ui.Box().Fill().Clip()
	a.noteLayer = ui.Column().Width(defaultSessionNoteWidth).FillHeight().Padding(12).Gap(8).Radius(0).Clip().Hidden(true)
	a.canvas = ui.Canvas(1, 1, func(p *ui.Painter) {
		if a.active != nil && a.active.remote != nil && a.active.remote.surface != nil {
			a.active.remote.surface.paint(p)
		}
	}).Fill()
	a.status = ui.Text("").FontSize(12).Muted()
	a.actions = ui.Row().Gap(3)
	controls := ui.Row(a.actions, a.status.Grow(1).Clip()).FillWidth().Height(32).Padding(0, 8).Gap(10)
	a.footer = ui.Column(ui.Separator(), controls).Label(a.tr("操作栏")).FillWidth().Gap(0)
	a.completionLayer = ui.Box().Hidden(true)
	sessions := ui.Stack(a.body, a.noteLayer, a.completionLayer).AlignItems(ui.End).Grow(1).FillHeight().Clip()
	a.aiPane = ui.Column().Width(386).FillHeight().Hidden(true).Clip()
	a.scriptPane = ui.Column().Width(defaultSessionNoteWidth).FillHeight().Padding(12).Gap(8).Hidden(true).Clip()
	a.monitorPane = ui.Box().Width(defaultMonitorWidth).FillHeight().Clip().Hidden(true)
	a.aiRow = ui.Row(sessions, a.aiPane, a.scriptPane, a.monitorPane).Gap(0).Grow(1).FillWidth().Clip()
	right := ui.Column(a.bar, ui.Separator(), a.aiRow, a.footer).Gap(0).Grow(1).FillHeight()
	a.hostPanel = ui.Box().Width(0).FillHeight().Clip().Hidden(true)
	content := ui.Row(a.rail, rule(), a.hostPanel, right).Gap(0).Fill()
	overlays := ui.Column(a.buildNotice(), a.buildAppUpdateProgress()).AlignItems(ui.End).Gap(0)
	a.modalBackdrop = ui.Stack().AlignItems(ui.Center).Justify(ui.Center).Fill().Padding(16).Hidden(true)
	a.doc = ui.View(ui.Stack(content, overlays, a.modalBackdrop).AlignItems(ui.End).Justify(ui.End).Fill())
	a.updateTerminalFont()
	a.applyTheme()
}

// nativeWayland reports whether Fego drives this window through native Wayland
// rather than X11 or XWayland.
func (a *workspace) nativeWayland() bool { return a.app != nil && a.app.Platform() == "wayland" }

// selectDisplayBackend picks the Linux window system for Fego from the
// setting. Automatic uses native Wayland in Wayland sessions; Fego falls back
// to X11 when Wayland is unavailable. An explicit FEGO_BACKEND always wins.
func selectDisplayBackend(choice string) (restore func()) {
	restore = func() {}
	if runtime.GOOS != "linux" || os.Getenv("FEGO_BACKEND") != "" {
		return
	}
	backend := choice
	if backend != "wayland" && backend != "x11" {
		if os.Getenv("WAYLAND_DISPLAY") == "" && os.Getenv("XDG_SESSION_TYPE") != "wayland" {
			return
		}
		backend = "wayland"
	}
	if os.Setenv("FEGO_BACKEND", backend) != nil {
		return
	}
	return func() { os.Unsetenv("FEGO_BACKEND") }
}

func (s Settings) colorTheme() ui.Theme {
	theme := ui.Light
	if s.Theme == "dark" {
		theme = ui.Dark
		theme.Muted = ui.RGB(184, 184, 184)
	} else {
		theme.Muted = ui.RGB(89, 89, 89)
	}
	theme.FontSize = 15
	return theme
}
func (a *workspace) applyTheme() {
	theme := a.cfg.colorTheme()
	a.doc.Theme(theme)
	a.rail.Background(theme.Sidebar)
	a.footer.Background(theme.Sidebar)
	a.noteLayer.Background(theme.Surface).Border(theme.Border)
	a.scriptPane.Background(theme.Surface).Border(theme.Border)
	a.monitorPane.Background(theme.Surface).Border(theme.Border)
	if a.monitor != nil {
		a.monitor.buildPage()
	}

	a.hostPanel.Background(theme.Sidebar)
	a.refreshControlRows()
	for _, tab := range a.tabs {
		if tab.term != nil {
			tab.term.setTheme(theme)
		}
		if tab.remote != nil && tab.remote.failureText != nil {
			tab.remote.failureText.TextColor(theme.Danger)
		}
	}
}
func (a *workspace) notice(msg string) {
	if msg == "" {
		a.dismissNotice()
	}
	if a.visiblePageTab() != nil && msg != "" {
		a.showNotice(a.tr(msg))
		return
	}
	a.status.SetText(a.tr(msg))
}
func (a *workspace) refreshNav() {
	a.refreshActions()
	a.refreshRail()
	a.refreshTabs()
}
func (a *workspace) selectedSectionNav() *ui.Element {
	if a.hostPanelOpen {
		switch a.panelSection {
		case hostSection:
			return a.hostsNav
		case keySection:
			return a.keychainNav
		case snippetSection:
			return a.snippetsNav
		case notesSection:
			return a.notesNav
		}
	}
	return nil
}

func (a *workspace) refreshRail() {
	highlight := func(button *ui.Element, selected bool) {
		background := ui.Color{}
		if selected {
			background = a.cfg.colorTheme().Raised
		}
		button.Background(background)
	}
	a.lockNav.Disabled(!a.canLock())
	highlight(a.aiNav, a.aiPaneOpen)
	selected := a.selectedSectionNav()
	for _, button := range []*ui.Element{a.hostsNav, a.snippetsNav, a.keychainNav, a.notesNav} {
		highlight(button, button == selected)
	}
	highlight(a.settingsNav, a.settingsVisible())
	highlight(a.toolboxNav, a.page == "toolbox")
}
func (a *workspace) tabDescription(t *tab) string {
	if t.term != nil && t.term.recording != nil {
		return t.displayTitle() + " · " + a.tr("正在录制")
	}
	return t.displayTitle()
}
func (a *workspace) refreshTabs() {
	theme := a.cfg.colorTheme()
	selected := a.selectedTab()
	if a.preferences != nil {
		a.preferences.title = a.tr("设置")
	}
	if a.toolbox != nil {
		a.toolbox.title = a.tr("工具箱")
	}
	if a.notes != nil && a.notes.notebook != nil {
		a.notes.notebook.tab.title = a.tr("笔记本")
	}
	var top []*ui.Element
	clear(a.tabStrip)
	a.tabStrip = a.tabStrip[:0]
	a.tabDrag.mark = nil
	a.navWidth = a.contentWidth()
	available := max(120, a.navWidth-210-int(a.hostPanelTarget()))
	count := max(1, available/155)
	tabWidth := float32(min(278, available/max(1, min(count, len(a.tabs)))))
	if len(a.tabs) > count {
		var menu []ui.MenuItem
		for _, t := range a.tabs {
			menu = append(menu, ui.MenuItem{Label: a.tabDescription(t), Action: func() { a.selectTab(t) }})
		}
		top = append(top, ui.Menu(a.tr("标签页"), menu...))
	}
	start := max(0, min(slices.Index(a.tabs, selected)-count+1, len(a.tabs)-count))
	if a.tabDrag.dragging {
		start = max(0, min(a.tabStripStart, len(a.tabs)-count))
	}
	a.tabStripStart = start
	for _, t := range a.tabs[start:min(len(a.tabs), start+count)] {
		active := t == selected && (a.page == "" || a.isPageTab(t))
		background := theme.Background
		if active {
			background = theme.Raised
		}
		if edit := a.tabEdit; edit != nil && edit.tab == t {
			top = append(top, edit.row.Width(tabWidth))
			continue
		}
		title := t.displayTitle()
		label := ui.Text(title).FontSize(13).Grow(1)
		if t.term != nil && t.profile == nil {
			label = localTabLabel(title, background)
		}
		label.Tooltip(a.tabDescription(t))
		var items []*ui.Element
		switch {
		case a.isSettingsTab(t):
			items = append(items, glyph("settings"))
		case a.isToolboxTab(t):
			items = append(items, glyph("toolbox"))
		case a.isNotebookTab(t):
			items = append(items, glyph("notes"))
		case t.term != nil && t.term.recording != nil:
			items = append(items, glyph("recording-dot"))
		case t.remote != nil:
			items = append(items, glyph("sessions"))
		}
		closeBtn := iconButton("close", a.trf("关闭%s", title), func() { a.removeTab(t) }).Size(24, 26)
		body := ui.Row(append(items, label, closeBtn)...).Grow(1).Height(34).Padding(0, 6).Gap(5).Radius(7).Label(a.tabDescription(t)).OnClick(func() {
			a.selectTab(t)
			if t.term != nil && t.profile == nil {
				a.lastTitleClick, a.lastTitleTab = time.Now(), t
			}
		})
		if active {
			body.Background(background)
		}
		before, after := ui.Box().Size(2, 24).Radius(1), ui.Box().Size(2, 24).Radius(1)
		row := ui.Row(before, body, after).Gap(0).Width(tabWidth).Height(34).AlignItems(ui.Center)
		a.tabStrip = append(a.tabStrip, tabStripItem{tab: t, row: row, label: label, close: closeBtn, beforeMark: before, afterMark: after})
		top = append(top, row)
	}
	top = append(top, iconButton("plus", a.tr("新建本地终端"), func() { a.openTerm(nil) }))
	a.bar.Children(top...)
}
func (a *workspace) activeFileSession() bool {
	t := a.active
	return a.page == "" && t != nil && t.term != nil && t.profile != nil && t.profile.supportsFiles()
}
func (a *workspace) showPage(id string, e *ui.Element) {
	if a.page != id {
		a.dismissNotice()
		if a.notebookVisible() {
			a.notes.flush()
			if c := a.notes.canvas; c != nil && !c.importing {
				a.notes.suspendNotebook()
			}
		}
	}
	if edit := a.tabEdit; edit != nil && (id != "" || a.active != edit.tab) {
		a.endTitleEdit(true)
	}
	a.lastTitleTab = nil
	if id != "security" {
		a.loginCard = nil
	}
	if a.page == "ai-models" && id != "ai-models" && a.modelCancel != nil {
		a.modelCancel()
		a.modelCancel = nil
	}
	a.setTextCursor(false)
	for _, t := range a.tabs {
		if t.term != nil && (t != a.active || id != "") {
			t.term.endSelectionDrag()
			t.term.hideCompletion()
		}
		if t.remote != nil {
			t.remote.activate(t == a.active && id == "")
		}
	}
	a.page = id
	a.syncMonitor()
	if a.scriptPaneOpen && a.scriptPanel != nil {
		a.scriptPanel.refreshReply()
	}
	a.showChrome(id != "" || a.active == nil || a.active.remote == nil || !a.hideBars)
	if a.aiPaneContext != nil {
		a.aiPaneContext()
	}
	if a.noteOwner != nil && (id != "" || a.noteOwner != a.active) {
		a.closeSessionNotes()
	}
	if a.notesExpanded {
		a.refreshControlRows()
	}
	a.body.Children(e)
	a.refreshNav()
	a.layoutTerminal()
}
func (a *workspace) selectTab(t *tab) {
	if a.isSettingsTab(t) {
		a.openSettings()
		return
	}
	if a.isToolboxTab(t) {
		a.openToolbox()
		return
	}
	if a.isNotebookTab(t) {
		a.notes.openNotebook("")
		return
	}
	if t == nil {
		a.showPage("", ui.Box())
		if !a.uiTyping {
			a.w.TextInput(false, image.Rectangle{})
		}
		return
	}
	changedTab := t != a.active
	if changedTab {
		if a.filesExpanded && a.fileView != nil && a.fileView.owner != nil && a.fileView.owner != t {
			a.setFilesExpanded(false)
		}
		a.hideBars = t.remote != nil && t.profile.HideBars
	}
	a.active = t

	if t.remote != nil {
		r := t.remote
		if r.hasDisplay() {
			a.showPage("", a.canvas)
		} else {
			a.showPage("", r.panel)
		}
	} else {
		a.showPage("", t.term.panel)
		t.term.repaint(true)
	}
	a.notice("")
}
func (a *workspace) add(t *tab) { a.startVisit(t); a.tabs = append(a.tabs, t); a.selectTab(t) }
func (a *workspace) problem(err error) {
	zap.L().Warn("工作区操作失败", zap.Error(err))
	a.notice(err.Error())
	if len(a.tabs) == 0 {
		a.showPage("error", ui.Column(ui.Text(a.tr("无法打开终端")).Bold(), ui.Text(a.tr(err.Error())), ui.Button(a.tr("重试"), func() { a.openTerm(nil) })).Padding(24))
	}
}
func (a *workspace) release(t *tab) {
	if a.monitor != nil && a.monitor.owner.tab == t {
		a.closeMonitor()
	}

	a.endVisit(t, "已结束")
	if t.remote != nil {
		t.remote.close()
	}
	if t.profile != nil {
		if b := a.fileViews[fileSession{fileProfile(*t.profile), t}]; b != nil {
			a.closeFiles(b)
		}
	}
	if t.term != nil {
		t.term.close()
	}

}
func (a *workspace) removeTab(t *tab) {
	i := slices.Index(a.tabs, t)
	if i < 0 {
		return
	}
	if a.isNotebookTab(t) && !a.notes.flush() {
		return
	}
	if a.tabDrag.source == t {
		a.cancelTabDrag()
	}
	a.tabs = slices.Delete(a.tabs, i, i+1)
	if a.aiTarget == t {
		a.aiTarget = nil
		if a.aiPaneContext != nil {
			a.aiPaneContext()
		}
	}
	if a.isPageTab(t) {
		visible := t == a.selectedTab()
		switch {
		case a.isSettingsTab(t):
			a.preferences = nil
		case a.isToolboxTab(t):
			a.toolbox = nil
		case a.isNotebookTab(t):
			a.notes.closeNotebook()
		}
		if visible {
			a.notice("")
			next := a.active
			if next == nil && len(a.tabs) != 0 {
				next = a.tabs[min(i, len(a.tabs)-1)]
			}
			a.selectTab(next)
		} else {
			a.refreshNav()
		}
		return
	}
	a.release(t)
	if len(a.tabs) == 0 {
		a.active = nil
		a.hideBars = false
		a.notice("")
		if a.page == "" {
			a.selectTab(nil)
		} else {
			a.refreshNav()
		}
		return
	}
	if t != a.active {
		a.refreshNav()
		return
	}
	next := a.tabs[min(i, len(a.tabs)-1)]
	if a.visiblePageTab() != nil || a.isPageTab(next) {
		a.active = nil
		a.hideBars = false
		for offset := range len(a.tabs) {
			candidate := a.tabs[(i+offset)%len(a.tabs)]
			if !a.isPageTab(candidate) {
				a.active = candidate
				a.hideBars = candidate.remote != nil && candidate.profile.HideBars
				break
			}
		}
		if a.visiblePageTab() != nil {
			a.refreshNav()
			return
		}
	}
	a.selectTab(next)
}
func (a *workspace) layoutTerminal() {
	if a.w == nil || a.closed || a.isLocked() {
		return
	}
	a.layoutAssistant()
	a.layoutMonitor()
	a.layoutNotebook()
	a.layoutCompletion()
	if p := a.toolbox; a.page == "toolbox" && p != nil && p.selected == toolboxPasswordTool && p.layoutPasswordOptions != nil {
		p.layoutPasswordOptions()
	}
	if a.settingsVisible() && !a.doc.OverlayOpen() {
		for _, layout := range a.preferences.pairLayouts {
			layout()
		}
	}
	scale := a.contentScale()
	overlay := a.doc.OverlayOpen()
	if a.noteOwner != nil {
		a.updateSessionNoteWidth()
		a.notes.layoutSessionFormats()
	}
	if a.active != nil && a.active.term != nil && a.page == "" {
		t := a.active.term
		if a.stopSlide == nil && !a.panelDragging && !a.noteResizing {
			t.layout(scale)
		}
	}
	a.syncSessionInput(a.w, scale)
	a.updateCursorBlink()
	next := a.active
	if overlay || a.page != "" || next == nil || next.remote == nil || !next.remote.hasDisplay() {
		next = nil
	}
	if prev := a.visibleRemote; prev != nil && prev != next {
		prev.remote.surface.layout(prev.bounds, false)
		prev.visible = false
		a.visibleRemote = nil
	}
	if next == nil {
		return
	}
	rect := remotePixelBounds(a.canvas.Bounds(), scale)
	if rect.Empty() {
		next.remote.surface.layout(next.bounds, false)
		next.visible = false
		a.visibleRemote = nil
		return
	}
	if next.bounds != rect {
		next.bounds = rect
		next.remote.resizeView()
	}
	next.remote.surface.layout(rect, true)
	next.remote.surface.clipAppOverlay(a.update.progress.bounds(scale).Union(a.toast.bounds(scale)))
	next.visible = true
	a.visibleRemote = next
}
func (a *workspace) shortcut(action string) {
	switch action {
	case "new":
		a.openTerm(nil)
	case "close":
		if t := a.selectedTab(); t != nil {
			a.removeTab(t)
		}
	case "next", "previous":
		if n := len(a.tabs); n > 0 {
			i := slices.Index(a.tabs, a.selectedTab()) + 1
			if action == "previous" {
				i -= 2
			}
			a.selectTab(a.tabs[(i+n)%n])
		}
	case "chrome":
		if a.page == "" && a.active != nil && a.active.remote != nil {
			a.hideBars = !a.hideBars
			a.showChrome(!a.hideBars)
		}
	case "maximize":
		a.maximize(2)
	case "hosts":
		a.toggleControlSection(hostSection)
	case "restart":
		a.confirmRestart()
	case "assistant":
		a.assistant()
	case "settings":
		a.openSettings()
	case "command-completion":
		a.setCommandCompletion(!a.cfg.Terminal.Completion)
		if a.page == "terminal-settings" {
			a.terminalSettings()
		}
	case "files":
		if a.activeFileSession() {
			a.openFiles(*a.active.profile)
		}
	default:
		if digit, ok := strings.CutPrefix(action, "tab-"); ok {
			if n, err := strconv.Atoi(digit); err == nil && n > 0 && n <= len(a.tabs) {
				a.selectTab(a.tabs[n-1])
			}
		}
	}
}
func (a *workspace) connect(p Profile) {
	if err := p.validate(); err != nil {
		a.problem(err)
		return
	}
	switch p.Protocol {
	case "SFTP", "FTP":
		a.openFiles(p)
	case "VNC", "RDP":
		a.openRemote(p)
	case "ADB":
		a.openADB(p)
	default:
		a.openTerm(&p)
	}
}

func (a *workspace) maximize(action uint32) {
	a.w.SetMaximized(action == 1 || action == 2 && !a.w.Maximized())
}

func (a *workspace) showChrome(visible bool) {
	if !visible {
		a.cancelTabDrag()
	}
	a.bar.Hidden(!visible)
	a.rail.Hidden(!visible)
	a.footer.Hidden(!visible || a.visiblePageTab() != nil)
}
