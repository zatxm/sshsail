package main

/*
#cgo LDFLAGS: -framework Security -framework UIKit -framework Foundation
#include <stdlib.h>
int storageKey(void *data);
void pickDocument(const char *name);
*/
import "C"
import (
	"os"
	"path/filepath"
	"unsafe"
)

//export sailPicked
func sailPicked(fd C.int, name *C.char) { chosen(int(fd), C.GoString(name)) }

func device() (string, []byte) {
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
