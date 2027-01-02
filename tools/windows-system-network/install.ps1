$ErrorActionPreference = 'Stop'
$version = '1.106.6'
$digest = '9B7BEF47BC3B6EB717118FC591413321EB0737C59B801C5347EC71DD25CAB38B'

try {
    $programFiles = if ($env:ProgramW6432) { $env:ProgramW6432 } else { $env:ProgramFiles }
    $cli = Join-Path $programFiles 'Tailscale\tailscale.exe'
    $service = Get-Service -Name Tailscale -ErrorAction SilentlyContinue
    if ($service -and (Test-Path -LiteralPath $cli -PathType Leaf)) {
        Write-Output 'Existing Windows Tailscale component retained.'
        exit 0
    }
    $temporary = Join-Path ([IO.Path]::GetTempPath()) ('motty-tailscale-' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $temporary | Out-Null
    try {
        $name = "tailscale-setup-$version-amd64.msi"
        $msi = Join-Path $temporary $name
        $ProgressPreference = 'SilentlyContinue'
        Invoke-WebRequest -Uri "https://pkgs.tailscale.com/stable/$name" -UseBasicParsing -TimeoutSec 120 -OutFile $msi
        if ((Get-FileHash -Algorithm SHA256 -LiteralPath $msi).Hash -ne $digest) {
            throw 'The Tailscale MSI does not match the expected SHA-256 digest.'
        }
        $signature = Get-AuthenticodeSignature -LiteralPath $msi
        if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Subject -notmatch '(^|,\s*)CN=Tailscale Inc\.(,|$)') {
            throw 'The Tailscale MSI does not have the expected trusted publisher.'
        }
        $arguments = '/i "{0}" /quiet /norestart TS_NOLAUNCH=1' -f $msi
        $process = Start-Process -FilePath (Join-Path $env:SystemRoot 'System32\msiexec.exe') -ArgumentList $arguments -Verb RunAs -Wait -PassThru
        switch ($process.ExitCode) {
            0 {
                if (!(Get-Service -Name Tailscale -ErrorAction SilentlyContinue) -or !(Test-Path -LiteralPath $cli -PathType Leaf)) {
                    throw 'The Windows Tailscale component could not be verified after setup.'
                }
                Write-Output 'Windows Tailscale component installed.'
            }
            3010 { exit 3010 }
            default { throw "Windows Tailscale setup returned $($process.ExitCode)." }
        }
    } finally {
        if ($msi -and (Test-Path -LiteralPath $msi)) { Remove-Item -LiteralPath $msi -ErrorAction SilentlyContinue }
        Remove-Item -LiteralPath $temporary -ErrorAction SilentlyContinue
    }
} catch {
    [Console]::Error.WriteLine($_.Exception.Message)
    exit 1
}
