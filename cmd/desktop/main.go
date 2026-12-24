//go:build !android && !ios

package main

//go:generate go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -ico ../../assets/sshsail.ico -o icon_windows_amd64.syso
//go:generate go run github.com/akavel/rsrc@v0.10.2 -arch arm64 -ico ../../assets/sshsail.ico -o icon_windows_arm64.syso

import "github.com/zatxm/sshsail/internal/app"

var version = "26.1204.180723"

func main() {
	app.Run(version)
}
