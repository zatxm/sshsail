package main

import (
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

var appKitFonts = sync.OnceValue(func() bool {
	_, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	return err == nil
})

func desktopTerminalFont() (string, string, float64) {
	if appKitFonts() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
		defer pool.Send(objc.RegisterName("drain"))
		font := objc.ID(objc.GetClass("NSFont")).Send(objc.RegisterName("userFixedPitchFontOfSize:"), float64(0))
		if font != 0 {
			family := font.Send(objc.RegisterName("familyName"))
			name := objc.Send[string](family, objc.RegisterName("UTF8String"))
			size := objc.Send[float64](font, objc.RegisterName("pointSize"))
			if name != "" && size > 0 {
				style := "Regular"
				manager := objc.ID(objc.GetClass("NSFontManager")).Send(objc.RegisterName("sharedFontManager"))
				switch traits := manager.Send(objc.RegisterName("traitsOfFont:"), font); traits & 3 {
				case 1:
					style = "Italic"
				case 2:
					style = "Bold"
				case 3:
					style = "Bold Italic"
				}
				return name, style, size
			}
		}
	}
	return "Menlo", "Regular", 12
}
