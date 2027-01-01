param([Parameter(Mandatory=$true)][string]$Setup,[Parameter(Mandatory=$true)][string]$Version)
$ErrorActionPreference = 'Stop'
# This lifecycle test must not change a developer's real installed application.
if ($env:GITHUB_ACTIONS -ne 'true') { throw 'Installation lifecycle test is for a clean GitHub Actions runner only.' }
$key = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\secularize1.TinyHelper_is1'
$prefs = 'HKCU:\Software\secularize1\TinyHelper'
$shortcut = Join-Path ([Environment]::GetFolderPath('Programs')) 'Tiny Helper.lnk'
$data = Join-Path $env:LOCALAPPDATA 'TinyHelper'
if ((Test-Path $key) -or (Test-Path $prefs) -or (Test-Path $shortcut) -or (Test-Path $data)) { throw 'Existing Tiny Helper installation or app data: refusing lifecycle test.' }
$root = Join-Path ([IO.Path]::GetTempPath()) ('tiny-install-' + [guid]::NewGuid().ToString('N'))
$install = Join-Path $root 'Installed Program'
$workspace = Join-Path $root 'Default Workspace'
$emptyWorkspace = Join-Path $root 'New Empty Workspace'
$null = New-Item -ItemType Directory -Path $root
$exe = Join-Path $install 'TinyHelper.exe'
$uninstaller = Join-Path $install 'unins000.exe'
$p = $null
function InstallApp([string]$chosenWorkspace, [string]$expectedWorkspace = $chosenWorkspace) {
    $arguments = '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /SP- /DIR="' + $install + '" /LOG="' + (Join-Path $root 'install.log') + '"'
    if ($chosenWorkspace) { $arguments += ' /WORKSPACE="' + $chosenWorkspace + '"' }
    $script:p = Start-Process -FilePath $Setup -ArgumentList $arguments -PassThru
    if (-not $p.WaitForExit(120000)) { throw 'Installer timed out' }
    if ($p.ExitCode -ne 0) { Get-Content (Join-Path $root 'install.log') -ErrorAction SilentlyContinue; throw "Installer exit $($p.ExitCode)" }
    if (-not (Test-Path $exe -PathType Leaf) -or -not (Test-Path $uninstaller -PathType Leaf) -or -not (Test-Path $shortcut -PathType Leaf)) { throw 'Installed app or shortcut missing' }
    $entry = Get-ItemProperty $key
    if ($entry.DisplayName -ne 'Tiny Helper' -or $entry.DisplayVersion -ne $Version -or $entry.InstallLocation.TrimEnd([char]'\') -ine $install) { throw 'Windows uninstall registration mismatch' }
    if ($entry.UninstallString -notlike "*unins000.exe*") { throw 'Uninstall command missing' }
    if ((Get-ItemProperty $prefs).DefaultWorkspace -ine $expectedWorkspace -or -not (Test-Path $expectedWorkspace -PathType Container)) { throw 'Default workspace was not created and registered' }
}
function OpenAndClose([string]$expectedWorkspace, [string]$priorChatWorkspace = "") {
    if (-not (Test-Path $data)) { $null = New-Item -ItemType Directory -Path $data }
    $receipt = Join-Path $data ('.tinyhelper-ready-' + [guid]::NewGuid().ToString('N') + '0011223344556677')
    $restartArgs = '--update-receipt "' + $receipt + '"'
    $script:p = Start-Process -FilePath $exe -ArgumentList $restartArgs -WorkingDirectory $install -PassThru
    $ready = $false
    for ($i=0; $i -lt 240; $i++) {
        if ((Test-Path $receipt) -and (Get-Content -Raw $receipt) -eq $Version) { $ready = $true; break }
        if ($p.HasExited) { break }
        Start-Sleep -Milliseconds 250
    }
    if (-not $ready) { throw 'Installed EXE did not initialize the native desktop UI' }
    if ((Get-ItemProperty $key).DisplayVersion -ne $Version) { throw 'Installed app did not refresh its own registered version' }
    $state = Get-Content -Raw (Join-Path $data 'state.json') | ConvertFrom-Json
    $actualWorkspace = $state.chats[0].config.workspace
    $chatFolder = Split-Path -Path $actualWorkspace -Leaf
    $dateFolder = Split-Path -Path (Split-Path -Path $actualWorkspace -Parent) -Leaf
    if ($chatFolder -notmatch '^chat-[0-9a-f]{20}(-[0-9]+)?$' -or $dateFolder -notmatch '^\d{4}-\d{2}-\d{2}$') { throw "Expected a date/chat workspace, got $actualWorkspace" }
    if ($priorChatWorkspace -ne "" -and $actualWorkspace -ine $priorChatWorkspace) { throw 'Existing conversation workspace changed after reinstall' }
    # Windows TEMP may have an 8.3 alias; test actual directory identity
    # rather than comparing a short and a canonical path spelling.
    $expectedChild = Join-Path (Join-Path $expectedWorkspace $dateFolder) $chatFolder
    if (-not (Test-Path -LiteralPath $expectedChild -PathType Container)) { throw 'App did not create the conversation under the selected default root' }
    $marker = '.workspace-fixture-' + [guid]::NewGuid().ToString('N')
    $fixtureMarker = Join-Path $expectedChild $marker
    Set-Content -LiteralPath $fixtureMarker -Value $marker -Encoding ascii
    try {
        if ((Get-Content -LiteralPath (Join-Path $actualWorkspace $marker)) -ne $marker) { throw 'App workspace does not identify the expected directory' }
    } finally { Remove-Item -LiteralPath $fixtureMarker -Force }
    $p.Refresh()
    if (-not $p.CloseMainWindow() -or -not $p.WaitForExit(30000)) { throw 'Installed app did not close gracefully' }
    if ($p.ExitCode -ne 0) { throw "Installed app exit $($p.ExitCode)" }
    return $actualWorkspace
}
function AddResiduals {
    Set-Content -LiteralPath (Join-Path $data 'update.log') -Value 'update-log-fixture'
    Set-Content -LiteralPath (Join-Path $data '.tiny-helper-123456') -Value 'interrupted state write'
    Set-Content -LiteralPath (Join-Path $install '.tinyhelper-update-123456.tmp') -Value 'interrupted update'
    Set-Content -LiteralPath (Join-Path $install ('.tinyhelper-backup-' + ('ab' * 24) + '.tmp')) -Value 'old backup'
    Set-Content -LiteralPath (Join-Path $install ('.tinyhelper-backup-' + ('cd' * 24) + '.tmp.failed')) -Value 'failed backup'
}
function UninstallApp([bool]$purge) {
    $arguments = '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART'
    if ($purge) { $arguments += ' /PURGEDATA=1' }
    $script:p = Start-Process -FilePath $uninstaller -ArgumentList $arguments -PassThru
    if (-not $p.WaitForExit(120000)) { throw 'Uninstaller timed out' }
    if ($p.ExitCode -ne 0) { throw "Uninstaller exit $($p.ExitCode)" }
    for ($i=0; $i -lt 60 -and ((Test-Path $install) -or (Test-Path $shortcut) -or (Test-Path $key)); $i++) { Start-Sleep -Milliseconds 250 }
    if ((Test-Path $install) -or (Test-Path $shortcut) -or (Test-Path $key) -or (Test-Path $prefs)) { throw 'Application, updates, shortcut or registration remained' }
}
try {
    # No WORKSPACE parameter: the installer should create the normal default
    # even if the D: drive has no Documents folder yet.
    $autoWorkspace = if (Test-Path 'D:\' -PathType Container) { 'D:\Documents\Tiny Helper' } else { Join-Path ([Environment]::GetFolderPath('MyDocuments')) 'Tiny Helper' }
    $autoWasPresent = Test-Path $autoWorkspace
    InstallApp '' $autoWorkspace
    UninstallApp $true
    if (-not $autoWasPresent -and (Test-Path $autoWorkspace)) { throw 'Installer-created empty default workspace was left behind' }
    # The standard uninstaller alone owns any empty folder it created;
    # don't remove an existing real folder as part of this lifecycle test.
    Write-Host "Verified automatic default workspace: $autoWorkspace"
    InstallApp $workspace
    Set-Content -LiteralPath (Join-Path $workspace 'keep.txt') -Value 'workspace sentinel' -Encoding ascii
    # Exercise exact registered version refresh after a normal GUI start.
    Set-ItemProperty -LiteralPath $key -Name DisplayVersion -Value '0.0.0'
    $firstChatWorkspace = OpenAndClose $workspace
    AddResiduals
    $stateHash = (Get-FileHash -Algorithm SHA256 (Join-Path $data 'state.json')).Hash
    UninstallApp $false
    if ((Get-Content (Join-Path $workspace 'keep.txt')) -ne 'workspace sentinel' -or -not (Test-Path (Join-Path $data 'state.json'))) { throw 'Uninstall changed workspace/history' }
    if ((Get-FileHash -Algorithm SHA256 (Join-Path $data 'state.json')).Hash -ne $stateHash) { throw 'Keep selection changed history' }
    $remaining = @(Get-ChildItem -Force $data)
    if ($remaining.Count -ne 1 -or $remaining[0].Name -ne 'state.json') { throw "Keep selection left app cache/log/temporary files: $($remaining.Name -join ', ')" }
    Write-Host 'Verified default uninstall: keeps only history/settings and preserves workspace.'
    # Reinstall to a different chosen workspace. Existing chat selection must
    # remain unchanged. Explicit full cleanup must remove all app data and an
    # installer-created empty directory, never the user's existing project.
    InstallApp $emptyWorkspace
    $null = OpenAndClose $workspace $firstChatWorkspace
    AddResiduals
    UninstallApp $true
    if (Test-Path $data) { throw "Full uninstall left app data: $((Get-ChildItem -Force $data).Name -join ', ')" }
    if (Test-Path $emptyWorkspace) { throw 'Installer-created empty workspace was left behind' }
    if ((Get-Content (Join-Path $workspace 'keep.txt')) -ne 'workspace sentinel') { throw 'Full uninstall removed user file' }
    Write-Host 'Verified explicit full uninstall: no app-owned data/cache/program/registry/shortcut remains; existing workspace preserved; newly-created empty workspace removed.'
} finally {
    if ($null -ne $p -and -not $p.HasExited) { & taskkill.exe /PID $p.Id /T /F | Out-Null }
    if (Test-Path $uninstaller) {
        try { Start-Process -FilePath $uninstaller -ArgumentList '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /PURGEDATA=1' -Wait } catch {}
    }
    Remove-Item $root -Recurse -Force -ErrorAction SilentlyContinue
    # This directory was asserted absent before the isolated CI test.
    Remove-Item $data -Recurse -Force -ErrorAction SilentlyContinue
}
