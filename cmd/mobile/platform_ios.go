package main

/*
#cgo LDFLAGS: -framework Security -framework UIKit -framework Foundation
#include <stdlib.h>
int storageKey(void *data);
void watchMemoryWarnings(void);
int browseURL(const char *target);
void pickDocument(const char *name);
*/
import "C"
import (
	"os"
	"path/filepath"
	"unsafe"

	"github.com/zatxm/sshsail/internal/mobile"
)

// iOS updates are handed to the App Store.
var install func(string) bool

//export sailPicked
func sailPicked(fd C.int, name *C.char) { chosen(int(fd), C.GoString(name)) }

//export sailMemoryWarning
func sailMemoryWarning() { mobile.ReleaseMemory() }

func device() (string, []byte) {
	C.watchMemoryWarnings()
	home, err := os.UserHomeDir()
	buf := make([]byte, 32)
	if err != nil || C.storageKey(unsafe.Pointer(&buf[0])) != 1 {
		return "", nil
	}
	return filepath.Join(home, "Library", "Application Support", "SshSail"), buf
}
func choose(name string) {
	arg := C.CString(name)
	defer C.free(unsafe.Pointer(arg))
	C.pickDocument(arg)
}

func browse(target string) bool {
	arg := C.CString(target)
	defer C.free(unsafe.Pointer(arg))
	return C.browseURL(arg) != 0
}
