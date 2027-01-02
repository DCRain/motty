param(
    [Parameter(Mandatory)][string]$Output,
    [Parameter(Mandatory)][string]$Version,
    [Parameter(Mandatory)][string]$SdkBin,
    [Parameter(Mandatory)][string]$VcVars64,
    [string]$CertificateThumbprint,
    [ValidateRange(3,65535)][int]$PackageEpoch = 3,
    [switch]$UnsignedPrototype
)

$ErrorActionPreference = 'Stop'
if ($UnsignedPrototype -eq [bool]$CertificateThumbprint) {
    throw 'Select a code signing certificate or explicitly request an unsigned prototype.'
}
$Output = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Output)
New-Item -ItemType Directory -Path $Output -Force | Out-Null
$stage = Join-Path $Output 'msix-layout'
New-Item -ItemType Directory -Path $stage -Force | Out-Null
[xml]$manifest = Get-Content -Raw (Join-Path $PSScriptRoot 'AppxManifest.xml')
$appVersion = [version]$Version
if ($appVersion.Build -lt 0 -or $appVersion.Revision -ge 0) {
    throw 'Use the three-part Motty release version.'
}
# Keep the sparse package major nonzero while preserving release order.
$manifest.Package.Identity.Version = "$PackageEpoch.$($appVersion.Major).$($appVersion.Minor).$($appVersion.Build)"
if ($CertificateThumbprint) {
    $certificate = Get-Item -LiteralPath "Cert:\CurrentUser\My\$CertificateThumbprint"
    $manifest.Package.Identity.Publisher = $certificate.Subject
}
$manifest.Save((Join-Path $stage 'AppxManifest.xml'))

Add-Type -AssemblyName System.Drawing
$sourceIcon = [Drawing.Image]::FromFile((Join-Path $PSScriptRoot '../../assets/icon.png'))
try {
    foreach ($size in 44,50,150) {
        $file = if ($size -eq 50) { 'Logo.png' } else { "Logo$size.png" }
        $image = [Drawing.Bitmap]::new($sourceIcon, $size, $size)
        try { $image.Save((Join-Path $stage $file), [Drawing.Imaging.ImageFormat]::Png) }
        finally { $image.Dispose() }
    }
} finally { $sourceIcon.Dispose() }

Push-Location $Output
try {
    $source = Join-Path $PSScriptRoot 'command.cpp'
    $dll = Join-Path $stage 'MottyExplorerCommand.dll'
    $nativeBuild = 'call "{0}" && cl /nologo /W4 /WX /std:c++17 /O2 /EHsc /MT /LD "{1}" /link /OUT:"{2}" /EXPORT:DllGetClassObject /EXPORT:DllCanUnloadNow ole32.lib shell32.lib shlwapi.lib advapi32.lib uuid.lib' -f $VcVars64,$source,$dll
    cmd.exe /d /c $nativeBuild
    if ($LASTEXITCODE) { throw 'Explorer command compilation failed.' }
    foreach ($name in 'MottyExplorerCommand.lib','MottyExplorerCommand.exp') {
        $file = Join-Path $stage $name
        if (Test-Path -LiteralPath $file) { Remove-Item -LiteralPath $file }
    }
    $package = Join-Path $Output 'MottyExplorerCommand.msix'
    # motty.exe is supplied by the NSIS installation at the external location.
    & (Join-Path $SdkBin 'makeappx.exe') pack /nv /o /d $stage /p $package
    if ($LASTEXITCODE) { throw 'Sparse package generation failed.' }
    if ($CertificateThumbprint) {
        & (Join-Path $SdkBin 'signtool.exe') sign /fd SHA256 /sha1 $CertificateThumbprint $package
        if ($LASTEXITCODE) { throw 'Sparse package signing failed.' }
        & (Join-Path $SdkBin 'signtool.exe') verify /pa $package
        if ($LASTEXITCODE) { throw 'Sparse package signature is not trusted on this machine.' }
    }
} finally { Pop-Location }
