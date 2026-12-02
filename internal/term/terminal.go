package term

const (
	maxCols            = 1000
	maxRows            = 500
	maxMarks           = 32
	maxTitle           = 1024
	maxOSC             = 4096
	maxTextRun         = 4096
	maxHyperlinkTarget = 2048
	maxHyperlinks      = 8192

	DefaultScrollback   = 5000
	defaultHistoryBytes = 16 << 20
	historyLineOverhead = 112
	historyCellBytes    = 16
	historyMarkBytes    = 8
	historyLinkBytes    = 4
	historyLinkOverhead = 24
)

type CursorStyle uint8

const (
	CursorBlock CursorStyle = iota
	CursorUnderline
	CursorBar
)

type Cursor struct {
	X, Y    int
	Visible bool
	Style   CursorStyle
	Steady  bool // The foreground program suppressed blinking.
}

type Modes struct {
	Autowrap, Insert, Newline      bool
	Origin, AltScreen, Sync        bool
	AppCursorKeys, AppKeypad       bool
	CursorVisible, ReverseVideo    bool
	BracketedPaste, FocusReporting bool
	AlternateScroll, Win32Input    bool
	Mouse                          MouseMode
	MouseEncoding                  MouseEncoding
}

type charset uint8

const (
	charsetASCII charset = iota
	charsetGraphics
)

type pen struct {
	fg, bg    Color
	attr      Attr
	hyperlink uint32
}

func (p pen) cell() Cell {
	return Cell{Attr: p.attr, FG: p.fg, BG: p.bg}
}

type savedCursor struct {
	pen      pen
	x, y     int
	charsets [4]charset
	gl       uint8
	valid    bool
	pend     bool
	origin   bool
}

type screen struct {
	lines      []*line
	kittyStack []uint32
	saved      savedCursor
	kittyFlags uint32
}

// Terminal owns the VT screen, input modes and scrollback. Its caller must
// serialize access, including mutations made by the byte-stream parser.
type Terminal struct {
	parser

	main, alt   screen
	scr         *screen
	cols, rows  int
	top, bot    int
	cx, cy      int
	pen         pen
	charsets    [4]charset
	gl          uint8
	pend, onAlt bool
	modes       Modes
	tabs        []bool

	cursor, defaultCursor      CursorStyle
	cursorStyled, cursorSteady bool
	cellPixelsW, cellPixelsH   int
	defFG, defBG               [3]uint8
	haveDefaults               bool
	wordSeparators             string
	title                      string
	cwd                        Cwd

	hist                           []*line
	histSpare                      *line
	histHead, histCount, histBytes int
	histMax, histBudget, view      int
	scrolled, version, generation  uint64
	nextID                         uint64
	lastRune                       rune
	runBuf                         []rune
	reflow                         reflow
	clock                          func() int64
	clockAt                        int64
	clockValid                     bool

	inputStart                Point
	inputStartSet             bool
	promptToken               string
	promptLine                uint64
	promptStart, promptCol    int
	promptActive, promptStale bool
	promptSaved               []*line

	hyperlinks        []hyperlinkRecord
	hyperlinkByTarget map[string]uint32
	nextHyperlink     uint32
	kittyNotes        []kittyPending

	replyFn            func([]byte)
	clipboardFn        func(ClipboardWrite)
	notifyFn           func(Notification)
	bellFn             func()
	cwdFn, cwdReportFn func(Cwd)
	promptReadyFn      func()
	promptStartFn      func()
	inputEnvironmentFn func(InputEnvironment)
	homeDirectoryFn    func(string)
	commandStartFn     func()
	commandFinishedFn  func(int)
	syncFn             func(bool)
}

func New(cols, rows, scrollback int) *Terminal {
	t := &Terminal{
		cols: clampInt(cols, 1, maxCols), rows: clampInt(rows, 1, maxRows),
		histMax: max(0, scrollback), histBudget: defaultHistoryBytes,
	}
	t.main.lines = t.blankLines(t.rows)
	t.alt.lines = t.blankLines(t.rows)
	t.scr = &t.main
	t.initializeModes()
	return t
}

func clampInt(value, low, high int) int {
	return max(low, min(high, value))
}

func (t *Terminal) Size() (int, int)                          { return t.cols, t.rows }
func (t *Terminal) AtPrompt() bool                            { return !t.onAlt && t.promptActive }
func (t *Terminal) Version() uint64                           { return t.version }
func (t *Terminal) BufferGeneration() uint64                  { return t.generation }
func (t *Terminal) Title() string                             { return t.title }
func (t *Terminal) Modes() Modes                              { return t.modes }
func (t *Terminal) Scrollback() int                           { return t.histCount }
func (t *Terminal) ScrollbackLimit() int                      { return t.histMax }
func (t *Terminal) ViewOffset() int                           { return t.view }
func (t *Terminal) ScrollToBottom() bool                      { return t.Scroll(-t.view) }
func (t *Terminal) SetReply(fn func([]byte))                  { t.replyFn = fn }
func (t *Terminal) SetSyncHold(fn func(bool))                 { t.syncFn = fn }
func (t *Terminal) SetClipboardWrite(fn func(ClipboardWrite)) { t.clipboardFn = fn }

func (t *Terminal) SetCellPixels(w, h int) {
	t.cellPixelsW = max(0, w)
	t.cellPixelsH = max(0, h)
}

func (t *Terminal) SetDefaultColors(fg, bg [3]uint8) {
	t.haveDefaults = true
	t.defFG, t.defBG = fg, bg
}

func (t *Terminal) setSync(active bool) {
	if active != t.modes.Sync {
		t.modes.Sync = active
		if t.syncFn != nil {
			t.syncFn(active)
		}
	}
}

func (t *Terminal) SetDefaultCursor(style CursorStyle) {
	if style != t.defaultCursor {
		t.defaultCursor = style
		if !t.cursorStyled {
			t.cursor = style
		}
		t.version++
	}
}

// Reset clears both grids and restarts the VT state; previously retained
// scrollback stays available.
func (t *Terminal) Reset() {
	t.parser = parser{}
	t.pen, t.title = pen{}, ""
	t.scr, t.onAlt, t.view = &t.main, false, 0
	for _, grid := range [2]*screen{&t.main, &t.alt} {
		grid.saved = savedCursor{}
		for i, row := range grid.lines {
			grid.lines[i] = t.recycle(row)
		}
	}
	t.generation++
	t.initializeModes()
}

func (t *Terminal) initializeModes() {
	t.setSync(false)
	t.modes = Modes{Autowrap: true, CursorVisible: true, AlternateScroll: true}
	t.cx, t.cy, t.pend = 0, 0, false
	t.top, t.bot = 0, t.rows-1
	t.gl, t.charsets = 0, [4]charset{}
	t.cursor, t.cursorStyled, t.cursorSteady = t.defaultCursor, false, false
	t.inputStartSet, t.promptActive, t.promptStale = false, false, false
	t.dropPromptRows()
	t.ResetKeyboard()
	t.resizeTabs(nil)
	t.version++
}

func (t *Terminal) SetClock(now func() int64) {
	t.clock = now
	t.clockValid = false
}

func (t *Terminal) clockNow() int64 {
	if !t.clockValid {
		t.clockAt = t.clock()
		t.clockValid = true
	}
	return t.clockAt
}

func (t *Terminal) stamp(row *line) {
	if t.clock != nil {
		row.at = t.clockNow()
	}
}
