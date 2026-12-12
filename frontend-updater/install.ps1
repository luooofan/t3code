# Run in Windows PowerShell or PowerShell 7 as the desktop user.
& {
    $ErrorActionPreference = "Stop"
    $ProgressPreference = "SilentlyContinue"
    $base = 'https://github.com/luooofan/t3code/releases/download/frontend-updater'
    $cpu = $env:PROCESSOR_ARCHITEW6432
    if (!$cpu) { $cpu = $env:PROCESSOR_ARCHITECTURE }
    switch ($cpu) {
        'ARM64' { $arch = 'arm64' }
        'AMD64' { $arch = 'amd64' }
        default { throw 'This installer requires Windows x64 or ARM64.' }
    }
    $name = "t3-frontend-windows-$arch.exe"
    $tmp = Join-Path $env:TEMP ("t3-installer-" + [guid]::NewGuid())
    $null = New-Item -ItemType Directory -Path $tmp
    try {
        $file = Join-Path $tmp $name
        $sums = Join-Path $tmp 'SHA256SUMS'
        Invoke-WebRequest -UseBasicParsing "$base/SHA256SUMS" -OutFile $sums
        Invoke-WebRequest -UseBasicParsing "$base/$name" -OutFile $file
        $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $file).Hash
        if ((Get-Content -LiteralPath $sums) -notcontains "$hash  $name") {
            throw 'Updater SHA-256 mismatch. Nothing installed.'
        }
        & $file install @args
        if ($LASTEXITCODE -ne 0) { throw 'Installation or initial check failed. See the message above.' }
    } finally {
        Remove-Item -LiteralPath $tmp -Recurse -Force
    }
} @args
