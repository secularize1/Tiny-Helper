param([Parameter(Mandatory=$true)][string]$Setup,[Parameter(Mandatory=$true)][string]$Version)
$ErrorActionPreference = 'Stop'
# This lifecycle test must not change a developer's real installed application.
if ($env:GITHUB_ACTIONS -ne 'true') { throw 'Installation lifecycle test is for a clean GitHub Actions runner only.' }
$key = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\secularize1.TinyHelper_is1'
$prefs = 'HKCU:\Software\secularize1\TinyHelper'
$shortcut = Join-Path ([Environment]::GetFolderPath('Programs')) 'Tiny Helper.lnk'
if ((Test-Path $key) -or (Test-Path $prefs) -or (Test-Path $shortcut)) { throw 'Existing Tiny Helper installation: refusing lifecycle test.' }
$root = Join-Path ([IO.Path]::GetTempPath()) ('tiny-install-' + [guid]::NewGuid().ToString('N'))
$install = Join-Path $root 'Installed Program'
$workspace = Join-Path $root 'Default Workspace'
$data = Join-Path $root 'Local Data'
$null = New-Item -ItemType Directory -Path $root
$exe = Join-Path $install 'TinyHelper.exe'
$uninstaller = Join-Path $install 'unins000.exe'
$p = $null
try {
    $arguments = '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /SP- /DIR="' + $install + '" /WORKSPACE="' + $workspace + '" /LOG="' + (Join-Path $root 'install.log') + '"'
    $p = Start-Process -FilePath $Setup -ArgumentList $arguments -PassThru
    if (-not $p.WaitForExit(120000)) { throw 'Installer timed out' }
    if ($p.ExitCode -ne 0) { Get-Content (Join-Path $root 'install.log') -ErrorAction SilentlyContinue; throw "Installer exit $($p.ExitCode)" }
    if (-not (Test-Path $exe -PathType Leaf) -or -not (Test-Path $uninstaller -PathType Leaf)) { throw 'Installed EXE or uninstaller missing' }
    if (-not (Test-Path $shortcut -PathType Leaf)) { throw 'Start menu shortcut missing' }
    $entry = Get-ItemProperty $key
    if ($entry.DisplayName -ne 'Tiny Helper' -or $entry.DisplayVersion -ne $Version -or $entry.InstallLocation.TrimEnd([char]'\') -ine $install) { throw 'Windows uninstall registration mismatch' }
    if ($entry.UninstallString -notlike "*unins000.exe*") { throw 'Uninstall command missing' }
    if ((Get-ItemProperty $prefs).DefaultWorkspace -ine $workspace -or -not (Test-Path $workspace -PathType Container)) { throw 'Default workspace was not created and registered' }
    Set-Content -LiteralPath (Join-Path $workspace 'keep.txt') -Value 'workspace sentinel' -Encoding ascii
    # App startup also refreshes only its own uninstall DisplayVersion after
    # future in-place EXE updates. Check the path identity through actual GUI.
    Set-ItemProperty -LiteralPath $key -Name DisplayVersion -Value '0.0.0'
    $null = New-Item -ItemType Directory -Path $data
    $receipt = Join-Path $data ('.tinyhelper-ready-' + [guid]::NewGuid().ToString('N') + '0011223344556677')
    $restartArgs = '--data-dir "' + $data + '" --update-receipt "' + $receipt + '"'
    $p = Start-Process -FilePath $exe -ArgumentList $restartArgs -WorkingDirectory $install -PassThru
    $ready = $false
    for ($i=0; $i -lt 240; $i++) {
        if ((Test-Path $receipt) -and (Get-Content -Raw $receipt) -eq $Version) { $ready = $true; break }
        if ($p.HasExited) { break }
        Start-Sleep -Milliseconds 250
    }
    if (-not $ready) { throw 'Installed EXE did not initialize the native desktop UI' }
    if ((Get-ItemProperty $key).DisplayVersion -ne $Version) { throw 'Installed app did not refresh its own registered version' }
    $state = Get-Content -Raw (Join-Path $data 'state.json') | ConvertFrom-Json
    if ($state.chats[0].config.workspace -ine $workspace) { throw 'App did not adopt selected default workspace' }
    $p.Refresh()
    if (-not $p.CloseMainWindow() -or -not $p.WaitForExit(30000)) { throw 'Installed app did not close gracefully' }
    if ($p.ExitCode -ne 0) { throw "Installed app exit $($p.ExitCode)" }
    $p = Start-Process -FilePath $uninstaller -ArgumentList '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART' -PassThru
    if (-not $p.WaitForExit(120000)) { throw 'Uninstaller timed out' }
    if ($p.ExitCode -ne 0) { throw "Uninstaller exit $($p.ExitCode)" }
    for ($i=0; $i -lt 40 -and ((Test-Path $exe) -or (Test-Path $shortcut) -or (Test-Path $key)); $i++) { Start-Sleep -Milliseconds 250 }
    if ((Test-Path $exe) -or (Test-Path $shortcut) -or (Test-Path $key)) { throw 'Application, shortcut, or uninstall registration remained' }
    if ((Get-Content (Join-Path $workspace 'keep.txt')) -ne 'workspace sentinel' -or -not (Test-Path (Join-Path $data 'state.json'))) { throw 'Uninstall changed workspace/user data' }
    Write-Host 'Verified actual per-user install, Apps registration, start menu, selected workspace, native startup, version update, uninstall, and retained user data.'
} finally {
    if ($null -ne $p -and -not $p.HasExited) { & taskkill.exe /PID $p.Id /T /F | Out-Null }
    if (Test-Path $uninstaller) {
        try { Start-Process -FilePath $uninstaller -ArgumentList '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART' -Wait } catch {}
    }
    Remove-Item $root -Recurse -Force -ErrorAction SilentlyContinue
}
