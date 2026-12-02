package term

// ReclaimApplicationModes clears modes that a finished application may have
// left behind. The shell can keep its bracketed-paste setting.
func (t *Terminal) ReclaimApplicationModes() {
	if t.onAlt {
		t.switchBuffer(false, false)
		if t.scr.saved.valid {
			t.restoreCursor()
		}
	}
	t.view = 0
	t.setSync(false)
	t.softReset()
	t.modes.Mouse = MouseOff
	t.modes.MouseEncoding = MouseEncodingX10
	t.modes.FocusReporting = false
	t.modes.Win32Input = false
	t.modes.ReverseVideo = false
	t.modes.AlternateScroll = true
	t.modes.Newline = false
	t.ResetKeyboard()
	t.version++
}
