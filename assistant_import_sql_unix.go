//go:build linux || darwin

package main

import (
	"github.com/ebitengine/purego"
	"runtime"
)

func openImportSQLite() (uintptr, func(), error) {
	name := "libsqlite3.so.0"
	if runtime.GOOS == "darwin" {
		name = "/usr/lib/libsqlite3.dylib"
	}
	h, e := purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_LOCAL)
	return h, func() { _ = purego.Dlclose(h) }, e
}
