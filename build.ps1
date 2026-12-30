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
New-Item -ItemType Directory -Force -Path $out | Out-Null
go build -buildvcs=false -trimpath '-ldflags=-s -w -H=windowsgui' -o (Join-Path $out 'TinyHelper.exe') .
if ($LASTEXITCODE -ne 0) { throw 'Build failed' }
$moduleDir = (go list -m -f '{{.Dir}}' github.com/jchv/go-webview2).Trim()
if ($LASTEXITCODE -ne 0 -or -not $moduleDir) { throw 'WebView2 loader module unavailable' }
Copy-Item (Join-Path $moduleDir 'webviewloader\sdk\x64\WebView2Loader.dll') $out
Copy-Item -Recurse -Force (Join-Path $PSScriptRoot 'licenses') $out
Copy-Item (Join-Path $PSScriptRoot 'README.md') $out
$zip = Join-Path $PSScriptRoot 'dist\Tiny-Helper-Windows-x64.zip'
Compress-Archive -Path (Join-Path $out '*') -DestinationPath $zip -Force
Write-Host "Built $zip"
