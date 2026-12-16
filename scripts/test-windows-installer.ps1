param([string]$Arch, [string]$Version, [string]$Package)
$ErrorActionPreference = 'Stop'
$machine = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
$expectedMachine = if ($Arch -eq 'arm64') { 'Arm64' } else { 'X64' }
if ($machine -ne $expectedMachine) { throw "Unexpected runner architecture: $machine" }
$install = Join-Path $env:RUNNER_TEMP 'SshSail test install'
$data = Join-Path $env:RUNNER_TEMP 'SshSail test data'
$desktop = [Environment]::GetFolderPath('DesktopDirectory')
$shortcut = Join-Path $desktop 'SshSail.lnk'
function Install-SshSail([string]$DesktopOption) {
    $options = "/S /DATADIR=`"$data`""
    if ($DesktopOption -ne '') { $options += " /DESKTOPSHORTCUT=$DesktopOption" }
    $setup = Start-Process $Package -ArgumentList "$options /D=$install" -Wait -PassThru
    if ($setup.ExitCode) { throw "Installer failed ($($setup.ExitCode))" }
}
Install-SshSail ''
if (Test-Path -LiteralPath $shortcut) { throw 'Fresh install created a desktop shortcut by default' }
Install-SshSail '1'
$bin = Join-Path $install 'SshSail.exe'
if (!(Test-Path -LiteralPath $shortcut)) { throw 'Selected desktop shortcut was not created' }
$shell = New-Object -ComObject WScript.Shell
if ($shell.CreateShortcut($shortcut).TargetPath -ne $bin) { throw 'Desktop shortcut points to the wrong executable' }
Install-SshSail ''
if (!(Test-Path -LiteralPath $shortcut)) { throw 'Silent update discarded the desktop shortcut preference' }
$startMenu = Join-Path ([Environment]::GetFolderPath('Programs')) 'SshSail.lnk'
foreach ($link in @($shortcut, $startMenu)) {
    if (!(Test-Path -LiteralPath $link)) { throw "Missing shortcut: $link" }
    $installedLink = $shell.CreateShortcut($link)
    $iconPath, $iconIndex = $installedLink.IconLocation -split ',\s*(?=-?\d+\s*$)', 2
    if ($installedLink.TargetPath -ne $bin -or $iconPath -ne $bin -or $iconIndex -ne '0') {
        throw "Shortcut uses the wrong executable or icon: $link"
    }
}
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
if ($p.ExitCode -or (Test-Path $bin) -or !(Test-Path "$data/release-test") -or (Test-Path -LiteralPath $shortcut)) {
    throw 'Uninstall, shortcut cleanup or data retention failed'
}
