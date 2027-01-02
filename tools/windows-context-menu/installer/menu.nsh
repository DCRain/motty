LangString MottyExplorerOption ${LANG_ENGLISH} "Windows 11 Explorer context menu"
LangString MottyExplorerOption ${LANG_SIMPCHINESE} "Windows 11 资源管理器右键菜单"
LangString MottyExplorerFailure ${LANG_ENGLISH} "Motty could not update its Windows 11 context menu. See the installer details."
LangString MottyExplorerFailure ${LANG_SIMPCHINESE} "无法更新 Motty 的 Windows 11 右键菜单，请查看安装详情。"

!macro MottyExplorerRun Action Failure
  StrCpy $0 "$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe"
  ${IfNot} ${FileExists} "$0"
    StrCpy $0 "$SYSDIR\WindowsPowerShell\v1.0\powershell.exe"
  ${EndIf}
  nsExec::ExecToStack '"$0" -NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "$INSTDIR\motty-explorer-register.ps1" -Action ${Action}'
  Pop $0
  Pop $1
  ${If} $0 != 0
    DetailPrint "$1"
    IfSilent +2
    MessageBox MB_OK|MB_ICONEXCLAMATION "$(MottyExplorerFailure)"
    ${Failure}
  ${EndIf}
!macroend

!macro MottyExplorerSections
Section /o "$(MottyExplorerOption)" SecMottyExplorer
  !insertmacro MottyExplorerRun Install "SetErrors"
SectionEnd

Section -MottyExplorerDisable
  ${IfNot} ${SectionIsSelected} ${SecMottyExplorer}
    ReadRegStr $0 HKCU "Software\Motty\ExplorerCommand" "Program"
    ${If} $0 != ""
      !insertmacro MottyExplorerRun Remove "SetErrors"
    ${EndIf}
  ${EndIf}
SectionEnd
!macroend

!macro MottyExplorerRestoreSelection
  ReadRegStr $0 HKCU "Software\Motty\ExplorerCommand" "Program"
  ${If} $0 != ""
    !insertmacro SelectSection ${SecMottyExplorer}
  ${EndIf}
!macroend
