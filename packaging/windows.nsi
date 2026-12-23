Unicode true
Name "cmproxy"
OutFile "..\dist\cmproxy-Setup.exe"
Icon "icon.ico"
UninstallIcon "icon.ico"
RequestExecutionLevel admin
InstallDir "$PROGRAMFILES64\cmproxy"
Page instfiles
UninstPage uninstConfirm
UninstPage instfiles

Section
 SetRegView 64
 StrCpy $INSTDIR "$PROGRAMFILES64\cmproxy"
 SetOutPath "$INSTDIR"
 IfFileExists "$INSTDIR\cmproxy.exe" 0 copyFiles
 ExecWait '"$INSTDIR\cmproxy.exe" --uninstall-service' $0
 StrCmp $0 0 copyFiles
 Abort "Close cmproxy and retry."
copyFiles:
 File "..\dist\cmproxy.exe"
 ExecWait '"$INSTDIR\cmproxy.exe" --install-service' $0
 StrCmp $0 0 installed
 Abort "Could not install cmproxy Hosts."
installed:
 ReadRegStr $0 HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "CMCraft"
 StrCmp $0 '"$LOCALAPPDATA\Programs\CMCraft\cmcraft.exe"' 0 +3
 WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "cmproxy" '"$INSTDIR\cmproxy.exe"'
 DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "CMCraft"
 ReadRegStr $0 HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "cmproxy"
 StrCmp $0 '"$LOCALAPPDATA\Programs\cmproxy\cmproxy.exe"' 0 +2
 WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "cmproxy" '"$INSTDIR\cmproxy.exe"'
 WriteUninstaller "$INSTDIR\Uninstall.exe"
 CreateShortcut "$SMPROGRAMS\cmproxy.lnk" "$INSTDIR\cmproxy.exe"
 CreateShortcut "$DESKTOP\cmproxy.lnk" "$INSTDIR\cmproxy.exe"
 WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\cmproxy" "DisplayName" "cmproxy"
 WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\cmproxy" "DisplayIcon" "$INSTDIR\cmproxy.exe"
 WriteRegStr HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\cmproxy" "UninstallString" '"$INSTDIR\Uninstall.exe"'
SectionEnd
Section "Uninstall"
 SetRegView 64
 StrCpy $INSTDIR "$PROGRAMFILES64\cmproxy"
 ExecWait '"$INSTDIR\cmproxy.exe" --uninstall-service' $0
 StrCmp $0 0 +2
 Abort "Could not remove cmproxy Hosts."
 Delete "$INSTDIR\cmproxy.exe"
 Delete "$INSTDIR\Uninstall.exe"
 Delete "$SMPROGRAMS\cmproxy.lnk"
 Delete "$DESKTOP\cmproxy.lnk"
 DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "cmproxy"
 DeleteRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\cmproxy"
 RMDir "$INSTDIR"
SectionEnd
