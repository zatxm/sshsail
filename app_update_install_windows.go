package main

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
)

func applyAppInstaller(path, executable, latest, failure string) (bool, error) {
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }
	dataDir, err := configuredDataDirectory()
	if err != nil {
		return false, err
	}
	args := `/S /DATADIR="` + dataDir + `\." /D=` + filepath.Dir(executable)
	// NSIS cannot replace the running Windows executable. Wait for the UI process
	// to exit and release its settings lock before running the verified package.
	script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$package = %s
$exe = %s
try {
    $app = Get-Process -Id %d -ErrorAction SilentlyContinue
    if ($null -ne $app) { $app.WaitForExit() }
    $setup = Start-Process -FilePath $package -ArgumentList %s -Wait -PassThru
    if ($setup.ExitCode -ne 0) { throw "NSIS exit code $($setup.ExitCode)" }
    $probe = Join-Path ([IO.Path]::GetDirectoryName($package)) 'version.txt'
    $process = Start-Process -FilePath $exe -ArgumentList '--version' -RedirectStandardOutput $probe -Wait -PassThru
    if ($process.ExitCode -ne 0 -or (Get-Content -Raw -LiteralPath $probe).Trim() -ne %s) {
        throw 'Unexpected installed version'
    }
    Remove-Item -LiteralPath $probe, $package -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath ([IO.Path]::GetDirectoryName($package)) -ErrorAction SilentlyContinue
    Start-Process -FilePath $exe
} catch {
    Add-Type -AssemblyName System.Windows.Forms
    [void][Windows.Forms.MessageBox]::Show(%s + [Environment]::NewLine + $_.Exception.Message + [Environment]::NewLine + $package, 'SshSail')
    if (Test-Path -LiteralPath $exe) { Start-Process -FilePath $exe }
}
`, quote(path), quote(executable), os.Getpid(), quote(args), quote(appName+" "+latest), quote(failure))
	encoded := make([]byte, 0, 2*len(script))
	for _, ch := range utf16.Encode([]rune(script)) {
		encoded = binary.LittleEndian.AppendUint16(encoded, ch)
	}
	powershell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.Command(powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	go cmd.Wait()
	return true, nil
}
