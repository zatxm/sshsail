package app

import (
	"archive/zip"
	"errors"
	"path/filepath"
)

// Extract only the two replaceable files. User data and executable paths are
// never taken from the archive.
func unpackPortableUpdate(path, dest string) error {
	z, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer z.Close()
	required := map[string]bool{"SshSail.exe": false, "SshSail-notices.zip": false}
	var bytes uint64
	for _, entry := range z.File {
		seen, wanted := required[entry.Name]
		if !wanted {
			continue
		}
		size := entry.UncompressedSize64
		if seen || !entry.Mode().IsRegular() || size == 0 || size > maxUpdateSize-bytes {
			return errors.New("免安装更新包内容无效")
		}
		required[entry.Name] = true
		bytes += size
		input, err := entry.Open()
		if err != nil {
			return err
		}
		if err := errors.Join(writeAtomic(filepath.Join(dest, entry.Name), input), input.Close()); err != nil {
			return err
		}
	}
	for _, present := range required {
		if !present {
			return errors.New("免安装更新包内容无效")
		}
	}
	return nil
}
