param([Parameter(Mandatory)][ValidateSet('Install','Remove')][string]$Action)

$ErrorActionPreference = 'Stop'
$key = 'HKCU:\Software\Motty\ExplorerCommand'
$package = Join-Path $PSScriptRoot 'MottyExplorerCommand.msix'
try {
    if ($Action -eq 'Remove') {
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        $archive = [IO.Compression.ZipFile]::OpenRead($package)
        try {
            $reader = [IO.StreamReader]::new($archive.GetEntry('AppxManifest.xml').Open())
            try { [xml]$manifest = $reader.ReadToEnd() }
            finally { $reader.Dispose() }
        } finally { $archive.Dispose() }
        $identity = $manifest.Package.Identity
        Get-AppxPackage -Name $identity.Name | Where-Object Publisher -EQ $identity.Publisher | ForEach-Object {
            Remove-AppxPackage -Package $_.PackageFullName
        }
        if (Test-Path -LiteralPath $key) { Remove-Item -LiteralPath $key }
    } else {
        $windows = Get-ItemProperty -LiteralPath 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion'
        if ([int]$windows.CurrentBuildNumber -lt 22621) {
            throw 'The Explorer command requires Windows 11 22H2 or newer.'
        }
        $program = Join-Path $PSScriptRoot 'motty.exe'
        if (!(Test-Path -LiteralPath $program -PathType Leaf)) { throw 'Motty executable is missing.' }
        try {
            Add-AppxPackage -Path $package -ExternalLocation $PSScriptRoot
        } catch {
            if ((($_ | Out-String) -notmatch '0x80073D02') -and
                $_.Exception.HResult -ne -2147009278) { throw }
            # The packaged COM surrogate may stay alive after Explorer closes
            # the menu. Release only Motty's surrogate before retrying.
            $surrogate = Get-CimInstance Win32_Process -Filter "Name='dllhost.exe'" |
                Where-Object CommandLine -Match '\s/Processid:\{36D890D3-D50E-4121-9265-E8CA64A27951\}\s*$'
            foreach ($process in $surrogate) {
                Stop-Process -Id $process.ProcessId -ErrorAction SilentlyContinue
            }
            Add-AppxPackage -Path $package -ExternalLocation $PSScriptRoot -ForceTargetApplicationShutdown
        }
        New-Item -Path $key -Force | Out-Null
        New-ItemProperty -LiteralPath $key -Name Program -Value $program -PropertyType String -Force | Out-Null
    }
} catch {
    [Console]::Error.WriteLine($_.Exception.Message)
    exit 1
}
