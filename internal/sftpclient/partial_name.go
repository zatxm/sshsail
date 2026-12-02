package sftpclient

import (
	"crypto/sha256"
	"fmt"
	"path"
	"path/filepath"
)

// Hash the leaf as well as the upload source: two uploads with the same
// destination can resume independently, and the staging name has fixed length.
func stageLeaf(leaf, source string) string {
	key := sha256.Sum256([]byte(leaf + "\x00" + source))
	return fmt.Sprintf(".sshsail-%x.part", key[:16])
}
func remotePartialPath(dst, source string) string {
	return path.Join(path.Dir(dst), stageLeaf(path.Base(dst), source))
}
func localPartialPath(dst string) string {
	return filepath.Join(filepath.Dir(dst), stageLeaf(filepath.Base(dst), ""))
}
