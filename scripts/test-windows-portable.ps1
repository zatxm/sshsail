param([string]$Arch, [string]$Version, [string]$Package)
$ErrorActionPreference = 'Stop'
$machine = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
$expected = if ($Arch -eq 'arm64') { 'Arm64' } else { 'X64' }
if ($machine -ne $expected) { throw "Unexpected runner architecture: $machine" }

$temp = Join-Path $env:RUNNER_TEMP ("SshSail portable test " + [Guid]::NewGuid().ToString('N'))
$original = Join-Path $temp 'Original folder'
$moved = Join-Path $temp 'Moved folder'
$stdout = Join-Path $temp 'stdout.txt'
$key = 'HKCU:\Software\SshSail'
$installedDir = (Get-ItemProperty $key -Name DataDir -ErrorAction SilentlyContinue).DataDir
function Invoke-PortableCli([string]$Executable, [string]$Argument) {
    $p = Start-Process $Executable -ArgumentList $Argument -RedirectStandardOutput $stdout -Wait -PassThru
    if ($p.ExitCode) { throw "Portable CLI failed ($($p.ExitCode))" }
    return (Get-Content $stdout -Raw).Trim()
}

try {
    Expand-Archive -LiteralPath $Package -DestinationPath $original
    $bin = Join-Path $original 'SshSail.exe'
    $data = Join-Path $original 'user-data'
    if (!(Test-Path -LiteralPath $data -PathType Container)) { throw 'Portable user-data folder missing' }
    if (!(Test-Path -LiteralPath (Join-Path $original 'SshSail-notices.zip'))) { throw 'Documentation missing' }
    $bytes = [IO.File]::ReadAllBytes($bin)
    $pe = [BitConverter]::ToInt32($bytes, 0x3C)
    $target = if ($Arch -eq 'arm64') { 0xAA64 } else { 0x8664 }
    if ([BitConverter]::ToUInt16($bytes, $pe + 4) -ne $target) { throw 'Portable executable has the wrong architecture' }
    if ((Invoke-PortableCli $bin '--version') -ne "SshSail $Version") { throw 'Portable version mismatch' }
    if ((Invoke-PortableCli $bin '--print-data-dir') -ne $data) { throw 'Portable executable chose the wrong data directory' }

    Set-Content -LiteralPath (Join-Path $data 'release-test') -Value 'preserve'
    Move-Item -LiteralPath $original -Destination $moved
    $bin = Join-Path $moved 'SshSail.exe'
    $data = Join-Path $moved 'user-data'
    if ((Invoke-PortableCli $bin '--print-data-dir') -ne $data) { throw 'Moving the archive did not move its data directory' }
    if ((Get-Content -LiteralPath (Join-Path $data 'release-test')) -ne 'preserve') { throw 'Portable data was lost' }

    $app = Start-Process $bin -WorkingDirectory $temp -PassThru
    try {
        # The first log entry is written after the window is created.
        $logDir = Join-Path $data 'logs'
        $logReady = $false
        for ($i = 0; $i -lt 80; $i++) {
            $app.Refresh()
            if ($app.HasExited) { throw "Portable application exited during startup (exit code $($app.ExitCode))" }
            if ($app.MainWindowHandle -ne [IntPtr]::Zero -and (Test-Path -LiteralPath $logDir -PathType Container)) {
                $log = Get-ChildItem -LiteralPath $logDir -File -Filter 'sshsail-????-??-??.log' | Select-Object -First 1
                if ($log) {
                    # Directory listings can report a stale length while the writer is open.
                    $stream = [IO.File]::Open($log.FullName, 'Open', 'Read', 'ReadWrite')
                    try { $logReady = $stream.ReadByte() -ge 0 } finally { $stream.Dispose() }
                    if ($logReady) {
                        Write-Host "Verified $($log.Name) (directory listing: $($log.Length) bytes)"
                        break
                    }
                }
            }
            Start-Sleep -Milliseconds 250
        }
        if ($app.MainWindowHandle -eq [IntPtr]::Zero) { throw 'No portable application window opened within 20 seconds' }
        if (!$logReady) { throw "No non-empty daily log appeared in '$logDir' within 20 seconds" }
    } finally {
        if (!$app.HasExited) { Stop-Process -Id $app.Id -Force; $app.WaitForExit() }
    }
    if ((Get-ItemProperty $key -Name DataDir -ErrorAction SilentlyContinue).DataDir -ne $installedDir) {
        throw 'Portable launch changed the installed data directory'
    }
} finally {
    if (Test-Path -LiteralPath $temp) { Remove-Item -LiteralPath $temp -Recurse -Force }
}
