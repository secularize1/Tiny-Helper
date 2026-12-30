param([switch]$SmokeTest)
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
go build -buildvcs=false -trimpath '-ldflags=-s -w -H=windowsgui' -o $exe .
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
$zip = Join-Path $PSScriptRoot 'dist\Tiny-Helper-Windows-x64.zip'
Compress-Archive -Path (Join-Path $out 'TinyHelper.exe'),(Join-Path $out 'licenses'),(Join-Path $out 'README.md') -DestinationPath $zip -Force
$match = [regex]::Match((Get-Content -Raw (Join-Path $PSScriptRoot 'main.go')), '(?m)^const version = "([0-9]+\.[0-9]+\.[0-9]+)"\r?$')
if (-not $match.Success) { throw 'Invalid app version' }
Set-Content -Path (Join-Path $release 'version.txt') -Value $match.Groups[1].Value -Encoding ascii
$hash = (Get-FileHash -Algorithm SHA256 $exe).Hash.ToLowerInvariant()
Set-Content -Path (Join-Path $release 'SHA256SUMS.txt') -Value "$hash  TinyHelper.exe" -Encoding ascii
Write-Host "Built $exe and $zip"
