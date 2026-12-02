package sftpclient

import (
	"io/fs"
	"os"

	"golang.org/x/sys/windows"
)

func openLocalStage(name string, flags int) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	how := uint32(windows.OPEN_EXISTING)
	if flags&os.O_EXCL != 0 {
		how = windows.CREATE_NEW
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, how, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err == nil && (info.NumberOfLinks != 1 || info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0) {
		err = fs.ErrInvalid
	}
	if err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), name), nil
}

func moveLocal(source, dest string, overwrite bool) error {
	paths := [2]*uint16{}
	for i, s := range []string{source, dest} {
		p, err := windows.UTF16PtrFromString(s)
		if err != nil {
			return err
		}
		paths[i] = p
	}
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if overwrite {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	return windows.MoveFileEx(paths[0], paths[1], flags)
}
