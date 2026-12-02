!ifdef SETUP_TARGET
Target ${SETUP_TARGET}
!endif
Unicode true
RequestExecutionLevel user
SetCompressor /SOLID lzma
!include "MUI2.nsh"
!include "FileFunc.nsh"
!include "LogicLib.nsh"

!define APPKEY "Software\SshSail"
!define UNKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\SshSail"
Name "SshSail"
OutFile "${OUTPUT}"
InstallDir "$LOCALAPPDATA\Programs\SshSail"
InstallDirRegKey HKCU "${APPKEY}" "InstallDir"
!define MUI_ICON "assets/sshsail.ico"
!define MUI_UNICON "assets/sshsail.ico"
Var DataDir

!define MUI_DIRECTORYPAGE_TEXT_TOP "选择SshSail程序的安装位置。"
!insertmacro MUI_PAGE_DIRECTORY
!define MUI_DIRECTORYPAGE_VARIABLE $DataDir
!define MUI_PAGE_HEADER_TEXT "选择用户数据目录"
!define MUI_PAGE_HEADER_SUBTEXT "连接设置、密钥、信任记录和日志保存在此目录。"
!define MUI_DIRECTORYPAGE_TEXT_TOP "选择当前用户的数据目录。卸载后仍可保留这些数据。"
!define MUI_DIRECTORYPAGE_TEXT_DESTINATION "用户数据目录"
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "SimpChinese"

Function .onInit
  SetRegView 64
  ReadRegStr $DataDir HKCU "${APPKEY}" "DataDir"
  ${If} $DataDir == ""
    ReadEnvStr $0 USERPROFILE
    StrCpy $DataDir "$0\.sshsail"
  ${EndIf}
  ${GetParameters} $0
  ClearErrors
  ${GetOptions} "$0" "/DATADIR=" $1
  ${IfNot} ${Errors}
    StrCpy $DataDir "$1"
  ${EndIf}
FunctionEnd

Section
  InitPluginsDir
  SetOutPath "$PLUGINSDIR"
  File "/oname=SshSail.exe" "${PAYLOAD}"
  File "/oname=SshSail-notices.zip" "${NOTICES}"
  ClearErrors
  SetOutPath "$INSTDIR"
  IfErrors install_failed
  IfFileExists "$INSTDIR\SshSail.exe" 0 copy_new
    CreateDirectory "$PLUGINSDIR\previous"
    CopyFiles /SILENT "$INSTDIR\SshSail.exe" "$PLUGINSDIR\previous"
    IfErrors install_failed
  copy_new:
  CopyFiles /SILENT "$PLUGINSDIR\SshSail.exe" "$INSTDIR"
  IfErrors install_failed
  StrCpy $0 1
  ExecWait '"$INSTDIR\SshSail.exe" --set-data-dir "$DataDir\."' $0
  IfErrors data_failed
  StrCmp $0 0 register data_failed
  register:
  CopyFiles /SILENT "$PLUGINSDIR\SshSail-notices.zip" "$INSTDIR"
  IfErrors install_failed
  WriteUninstaller "$INSTDIR\Uninstall-SshSail.exe"
  IfErrors install_failed
  CreateShortcut "$SMPROGRAMS\SshSail.lnk" "$INSTDIR\SshSail.exe"
  WriteRegStr HKCU "${APPKEY}" "InstallDir" "$INSTDIR"
  WriteRegStr HKCU "${UNKEY}" "DisplayName" "SshSail"
  WriteRegStr HKCU "${UNKEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNKEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNKEY}" "DisplayIcon" "$INSTDIR\SshSail.exe"
  WriteRegStr HKCU "${UNKEY}" "UninstallString" '"$INSTDIR\Uninstall-SshSail.exe"'
  WriteRegDWORD HKCU "${UNKEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNKEY}" "NoRepair" 1
  IfErrors install_failed
  Goto done
  data_failed:
    Delete "$INSTDIR\SshSail.exe"
    IfFileExists "$PLUGINSDIR\previous\SshSail.exe" 0 +2
      CopyFiles /SILENT "$PLUGINSDIR\previous\SshSail.exe" "$INSTDIR"
    MessageBox MB_OK|MB_ICONSTOP "无法启用所选数据目录。请关闭SshSail，检查目录权限后重试。" /SD IDOK
    SetErrorLevel 1
    Abort
  install_failed:
    MessageBox MB_OK|MB_ICONSTOP "无法安装SshSail，请关闭正在运行的程序并检查安装目录权限。" /SD IDOK
    SetErrorLevel 1
    Abort
  done:
SectionEnd

Section "Uninstall"
  SetRegView 64
  ReadRegStr $0 HKCU "${APPKEY}" "InstallDir"
  ${If} $0 == $INSTDIR
    Delete "$SMPROGRAMS\SshSail.lnk"
    DeleteRegKey HKCU "${UNKEY}"
    DeleteRegValue HKCU "${APPKEY}" "InstallDir"
  ${EndIf}
  Delete "$INSTDIR\SshSail-notices.zip"
  Delete "$INSTDIR\SshSail.exe"
  Delete "$INSTDIR\Uninstall-SshSail.exe"
  RMDir "$INSTDIR"
SectionEnd
