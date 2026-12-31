param([switch]$SmokeTest, [string]$InstallerCompiler = "")
$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot
if (-not $IsWindows) {
    if ($env:OS -ne 'Windows_NT') { throw 'Use Windows x64 to run this build script.' }
}
$env:CGO_ENABLED = '0'
go test -count=1 ./...
if ($LASTEXITCODE -ne 0) { throw 'Tests failed' }
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
$out = Join-Path $PSScriptRoot 'dist\Tiny-Helper-Windows-x64'
$release = Join-Path $PSScriptRoot 'dist\release'
New-Item -ItemType Directory -Force -Path $out,$release | Out-Null
$exe = Join-Path $release 'TinyHelper.exe'
go build -buildvcs=false -trimpath '-ldflags=-s -w -H=windowsgui' -o $exe ./app
if ($LASTEXITCODE -ne 0) { throw 'Build failed' }
if ($SmokeTest) {
    # Real GUI smoke test; only the EXE enters the new isolated directory.
    # The embedded WebView2 loader must initialize without a sidecar DLL.
    $temp = Join-Path ([IO.Path]::GetTempPath()) ('tiny-package-' + [guid]::NewGuid().ToString('N'))
    $isolated = Join-Path $temp 'exe-only'
    New-Item -ItemType Directory -Path $temp,$isolated | Out-Null
    $p = $null
    try {
        $isolatedExe = Join-Path $isolated 'TinyHelper.exe'
        Copy-Item $exe $isolatedExe
        if ((Get-ChildItem -Force $isolated).Count -ne 1) { throw 'Standalone test directory is not clean' }
        $stdout = Join-Path $temp 'stdout.txt'
        $stderr = Join-Path $temp 'stderr.txt'
        $p = Start-Process -FilePath $isolatedExe -ArgumentList '--smoke-window' -WorkingDirectory $isolated -PassThru -RedirectStandardOutput $stdout -RedirectStandardError $stderr
        if (-not $p.WaitForExit(60000)) { throw 'Standalone GUI smoke test timed out' }
        Get-Content $stdout,$stderr
        if ($p.ExitCode -ne 0) { throw "Standalone GUI failed: exit $($p.ExitCode)" }
        Write-Host 'Standalone EXE GUI smoke test passed with no sidecar DLL.'
        # Test the actual desktop's update readiness receipt with a second
        # fresh local data folder; this is the handshake that permits removal
        # of the previous executable after an in-place update.
        $updateData = Join-Path $temp 'update-data'
        New-Item -ItemType Directory -Path $updateData | Out-Null
        $receipt = Join-Path $updateData ('.tinyhelper-ready-' + [guid]::NewGuid().ToString('N') + '0011223344556677')
        $restartArgs = '--data-dir "' + $updateData + '" --update-receipt "' + $receipt + '"'
        $p = Start-Process -FilePath $isolatedExe -ArgumentList $restartArgs -WorkingDirectory $isolated -PassThru
        $ready = $false
        for ($i=0; $i -lt 240; $i++) {
            if ((Test-Path -LiteralPath $receipt) -and (Get-Content -Raw $receipt) -match '^[0-9]+\.[0-9]+\.[0-9]+$') {
                $ready = $true
                break
            }
            if ($p.HasExited) { break }
            Start-Sleep -Milliseconds 250
        }
        if (-not $ready) { throw 'Updated desktop readiness receipt not produced' }
        $p.Refresh()
        if (-not $p.CloseMainWindow() -or -not $p.WaitForExit(30000)) { throw 'Updated desktop did not close normally' }
        Write-Host 'Actual updated EXE confirmed local UI ready and closed normally.'

    } finally {
        if ($null -ne $p -and -not $p.HasExited) {
            & taskkill.exe /PID $p.Id /T /F | Out-Null
        }
        Remove-Item $temp -Recurse -Force -ErrorAction SilentlyContinue
    }
}
# Optional developer ZIP includes readable notices; the EXE embeds them too.
Copy-Item $exe $out -Force
Copy-Item -Recurse -Force (Join-Path $PSScriptRoot 'licenses') $out
Copy-Item (Join-Path $PSScriptRoot 'README.md') $out -Force
Copy-Item (Join-Path $PSScriptRoot 'LICENSE') $out -Force
$zip = Join-Path $PSScriptRoot 'dist\Tiny-Helper-Windows-x64.zip'
Compress-Archive -Path (Join-Path $out 'TinyHelper.exe'),(Join-Path $out 'licenses'),(Join-Path $out 'README.md'),(Join-Path $out 'LICENSE') -DestinationPath $zip -Force
$match = [regex]::Match((Get-Content -Raw (Join-Path $PSScriptRoot 'app\main.go')), '(?m)^const version = "([0-9]+\.[0-9]+\.[0-9]+)"\r?$')
if (-not $match.Success) { throw 'Invalid app version' }
$version = $match.Groups[1].Value
Set-Content -Path (Join-Path $release 'version.txt') -Value $version -Encoding ascii
$hash = (Get-FileHash -Algorithm SHA256 $exe).Hash.ToLowerInvariant()
$hashLines = @("$hash  TinyHelper.exe")
if ($InstallerCompiler) {
    if (-not (Test-Path -LiteralPath $InstallerCompiler -PathType Leaf)) { throw 'Inno Setup compiler not found' }
    # Derive the installation notice from the one maintained README section,
    # retaining the full, unmodified MIT license as a distinct source file.
    $readme = Get-Content -Raw (Join-Path $PSScriptRoot 'README.md') -Encoding utf8
    $risk = [regex]::Match($readme, '(?ms)^## 安全与免责声明\r?\n(.*?)(?=^## |\z)')
    if (-not $risk.Success) { throw 'Missing safety notice' }
    $licenseText = Get-Content -Raw (Join-Path $PSScriptRoot 'LICENSE') -Encoding utf8
    Set-Content -Path (Join-Path $PSScriptRoot 'dist\installer-notice.txt') -Value ($licenseText + "`r`n`r`n安全与免责声明 / Safety notice`r`n" + $risk.Groups[1].Value.Trim()) -Encoding utf8BOM
    & $InstallerCompiler "/DAppVersion=$version" (Join-Path $PSScriptRoot 'installer\TinyHelper.iss')
    if ($LASTEXITCODE -ne 0) { throw 'Installer build failed' }
    $setup = Join-Path $release 'TinyHelper-Setup.exe'
    if (-not (Test-Path -LiteralPath $setup -PathType Leaf)) { throw 'Installer artifact missing' }
    $hashLines += "$((Get-FileHash -Algorithm SHA256 $setup).Hash.ToLowerInvariant())  TinyHelper-Setup.exe"
    if ($SmokeTest) {
        & (Join-Path $PSScriptRoot 'installer\test-install.ps1') -Setup $setup -Version $version
        if ($LASTEXITCODE -ne 0) { throw 'Installer smoke test failed' }
    }
}
Set-Content -Path (Join-Path $release 'SHA256SUMS.txt') -Value $hashLines -Encoding ascii
Write-Host "Built $exe and $zip"
