package main

import "golang.org/x/sys/windows"

func openImportSQLite() (uintptr, func(), error) {
	h, e := windows.LoadLibraryEx("winsqlite3.dll", 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	return uintptr(h), func() { _ = windows.FreeLibrary(h) }, e
}
