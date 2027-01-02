LangString MottyNetworkOption ${LANG_ENGLISH} "System-wide Headscale network support"
LangString MottyNetworkOption ${LANG_SIMPCHINESE} "Headscale 系统级联网（含 DNS）"
LangString MottyNetworkFailure ${LANG_ENGLISH} "System-wide Headscale support could not be installed. See the installer details."
LangString MottyNetworkFailure ${LANG_SIMPCHINESE} "Headscale 系统联网组件安装失败，请查看安装详情。"

!macro MottyNetworkSection
Section "$(MottyNetworkOption)" SecMottyNetwork
  StrCpy $0 "$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe"
  ${IfNot} ${FileExists} "$0"
    StrCpy $0 "$SYSDIR\WindowsPowerShell\v1.0\powershell.exe"
  ${EndIf}
  nsExec::ExecToStack '"$0" -NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "$INSTDIR\motty-system-network-install.ps1"'
  Pop $0
  Pop $1
  DetailPrint "$1"
  ${If} $0 == 3010
    SetRebootFlag true
  ${ElseIf} $0 != 0
    DetailPrint "$(MottyNetworkFailure)"
    IfSilent +2
    MessageBox MB_OK|MB_ICONEXCLAMATION "$(MottyNetworkFailure)"
  ${EndIf}
SectionEnd
!macroend
