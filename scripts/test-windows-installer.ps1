param([string]$Arch, [string]$Version, [string]$Package)
$ErrorActionPreference = 'Stop'
$machine = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
$expectedMachine = if ($Arch -eq 'arm64') { 'Arm64' } else { 'X64' }
if ($machine -ne $expectedMachine) { throw "Unexpected runner architecture: $machine" }
$install = Join-Path $env:RUNNER_TEMP 'SshSail test install'
$data = Join-Path $env:RUNNER_TEMP 'SshSail test data'
$setup = Start-Process $Package -ArgumentList "/S /DATADIR=`"$data`" /D=$install" -Wait -PassThru
if ($setup.ExitCode) { throw "Installer failed ($($setup.ExitCode))" }
$bin = Join-Path $install 'SshSail.exe'
if ((Get-ItemPropertyValue 'HKCU:\Software\SshSail' DataDir) -ne $data) { throw 'Data directory was not saved' }
if (!(Test-Path "$install/SshSail-notices.zip")) { throw 'Documentation missing' }
$bytes = [IO.File]::ReadAllBytes($bin)
$pe = [BitConverter]::ToInt32($bytes, 0x3C)
$target = if ($Arch -eq 'arm64') { 0xAA64 } else { 0x8664 }
if ([BitConverter]::ToUInt16($bytes, $pe + 4) -ne $target) { throw 'Installed binary has the wrong architecture' }
$file = Join-Path $env:RUNNER_TEMP 'sshsail-version.txt'
$p = Start-Process $bin -ArgumentList '--version' -RedirectStandardOutput $file -PassThru -Wait
if ($p.ExitCode -or (Get-Content $file -Raw).Trim() -ne "SshSail $Version") { throw 'Installed version mismatch' }
$app = Start-Process $bin -PassThru
try {
    for ($i = 0; $i -lt 80; $i++) {
        $app.Refresh()
        if ($app.HasExited -or $app.MainWindowHandle -ne [IntPtr]::Zero) { break }
        Start-Sleep -Milliseconds 250
    }
    if ($app.HasExited -or $app.MainWindowHandle -eq [IntPtr]::Zero) { throw 'No application window opened' }
} finally {
    if (!$app.HasExited) { Stop-Process -Id $app.Id -Force; $app.WaitForExit() }
}
Set-Content "$data/release-test" 'preserve'
$p = Start-Process "$install/Uninstall-SshSail.exe" -ArgumentList "/S _?=$install" -PassThru -Wait
if ($p.ExitCode -or (Test-Path $bin) -or !(Test-Path "$data/release-test")) { throw 'Uninstall or data retention failed' }
