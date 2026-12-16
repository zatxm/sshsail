package app

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

func applyAppInstaller(path, executable, latest, failure string) (bool, error) {
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }
	var args, stage string
	if portableBuild == "1" {
		var err error
		stage, err = os.MkdirTemp(filepath.Dir(executable), ".sshsail-update-*")
		if err != nil {
			return false, err
		}
		if err := unpackPortableUpdate(path, stage); err != nil {
			os.RemoveAll(stage)
			return false, err
		}
	} else {
		dataDir, err := configuredDataDirectory()
		if err != nil {
			return false, err
		}
		args = `/S /DATADIR="` + dataDir + `\." /D=` + filepath.Dir(executable)
	}
	// NSIS cannot replace the running Windows executable. Wait for the UI process
	// to exit and release its settings lock before running the verified package.
	script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$package = %s
$exe = %s
$stage = %s
$probe = Join-Path ([IO.Path]::GetDirectoryName($package)) 'version.txt'
$placedNotices = $false
if ($stage) {
    $oldExe = Join-Path $stage 'previous.exe'
    $notices = Join-Path ([IO.Path]::GetDirectoryName($exe)) 'SshSail-notices.zip'
    $oldNotices = Join-Path $stage 'previous-notices.zip'
}
try {
    $app = Get-Process -Id %d -ErrorAction SilentlyContinue
    if ($null -ne $app) { $app.WaitForExit() }
    if ($stage) {
        [IO.File]::Move($exe, $oldExe)
        [IO.File]::Move((Join-Path $stage 'SshSail.exe'), $exe)
        if ([IO.File]::Exists($notices)) { [IO.File]::Move($notices, $oldNotices) }
        [IO.File]::Move((Join-Path $stage 'SshSail-notices.zip'), $notices)
        $placedNotices = $true
    } else {
        $setup = Start-Process -FilePath $package -ArgumentList %s -Wait -PassThru
        if ($setup.ExitCode -ne 0) { throw "NSIS exit code $($setup.ExitCode)" }
    }
    $process = Start-Process -FilePath $exe -ArgumentList '--version' -RedirectStandardOutput $probe -Wait -PassThru
    if ($process.ExitCode -ne 0 -or (Get-Content -Raw -LiteralPath $probe).Trim() -ne %s) {
        throw 'Unexpected installed version'
    }
    Start-Process -FilePath $exe
    if ($stage) { Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue }
    Remove-Item -LiteralPath $probe, $package -Force -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath ([IO.Path]::GetDirectoryName($package)) -ErrorAction SilentlyContinue
} catch {
    $detail = $_.Exception.Message
    if ($stage) {
        try {
            if ([IO.File]::Exists($oldExe)) {
                [IO.File]::Delete($exe)
                [IO.File]::Move($oldExe, $exe)
            }
            if ($placedNotices) { [IO.File]::Delete($notices) }
            if ([IO.File]::Exists($oldNotices)) { [IO.File]::Move($oldNotices, $notices) }
            Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue
        } catch {
            $detail += [Environment]::NewLine + $_.Exception.Message + [Environment]::NewLine + $stage
        }
    }
    Add-Type -AssemblyName System.Windows.Forms
    [void][Windows.Forms.MessageBox]::Show(%s + [Environment]::NewLine + $detail + [Environment]::NewLine + $package, 'SshSail')
    if (Test-Path -LiteralPath $exe) { Start-Process -FilePath $exe }
}
`, quote(path), quote(executable), quote(stage), os.Getpid(), quote(args), quote(appName+" "+latest), quote(failure))
	encoded := make([]byte, 0, 2*len(script))
	for _, ch := range utf16.Encode([]rune(script)) {
		encoded = binary.LittleEndian.AppendUint16(encoded, ch)
	}
	powershell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := backgroundCommand(context.Background(), powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded))
	if err := cmd.Start(); err != nil {
		if stage != "" {
			os.RemoveAll(stage)
		}
		return false, err
	}
	go cmd.Wait()
	return true, nil
}
