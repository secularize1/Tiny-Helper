//go:build windows

package main

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
)

type updateHelperPlan struct {
	updatePlan
	RestartArgs  string
	RollbackArgs string
	Quiet        bool // Used by the isolated Windows integration test only.
}

func winArgs(args ...string) string {
	escaped := make([]string, len(args))
	for i, a := range args {
		escaped[i] = syscall.EscapeArg(a)
	}
	return strings.Join(escaped, " ")
}

// The updater runs as the same user, never elevates permissions, and never
// interprets a path/argument as PowerShell code. Only this fixed script runs.
const updateHelperScript = `
$ErrorActionPreference='Stop'
$swapped=$false
$parentExited=$false
$newProcess=$null
$failedBackup=$plan.Backup+".failed"
$logPath=[IO.Path]::Combine($plan.DataDir,'update.log')
function Log([string]$message) {
  try { [IO.File]::WriteAllText($logPath,$message) } catch {}
}
# Use framework APIs instead of module auto-loading. Windows PowerShell
# can inherit a PowerShell 7 module path without Get-FileHash.
function HashFile([string]$path) {
  $stream=[IO.File]::OpenRead($path)
  try {
    $sha=[Security.Cryptography.SHA256]::Create()
    try { return [BitConverter]::ToString($sha.ComputeHash($stream)).Replace('-','').ToLowerInvariant() }
    finally { $sha.Dispose() }
  } finally { $stream.Dispose() }
}
function StartApp([string]$commandLine) {
  $psi=[Diagnostics.ProcessStartInfo]::new()
  $psi.FileName=$plan.Target
  $psi.Arguments=$commandLine
  $psi.WorkingDirectory=[IO.Path]::GetDirectoryName($plan.Target)
  $psi.UseShellExecute=$false
  return [Diagnostics.Process]::Start($psi)
}
function RemoveOwned([string]$path) {
  if ([IO.File]::Exists($path)) { [IO.File]::Delete($path) }
}
try {
  $parent=$null
  try { $parent=[Diagnostics.Process]::GetProcessById([int]$plan.ParentPID) } catch { if ($_.Exception -isnot [ArgumentException] -and $_.Exception.InnerException -isnot [ArgumentException]) { throw } }
  if ($null -ne $parent -and -not $parent.WaitForExit(90000)) { throw 'The old app did not close in time.' }
  $parentExited=$true
  if ([IO.File]::Exists($plan.Backup) -or [IO.File]::Exists($failedBackup) -or [IO.File]::Exists($plan.Receipt)) { throw 'Update temporary path already exists.' }
  if ((HashFile $plan.Target) -ne $plan.Original) { throw 'Current EXE changed; refusing replacement.' }
  if ((HashFile $plan.Stage) -ne $plan.Expected) { throw 'Staged EXE failed SHA256 recheck.' }
  # Atomic replacement on supported Windows filesystems; keep the previous
  # exact binary until the new application confirms its native UI is ready.
  [IO.File]::Replace($plan.Stage,$plan.Target,$plan.Backup,$true)
  $swapped=$true
  if ((HashFile $plan.Target) -ne $plan.Expected) { throw 'Installed EXE failed SHA256 recheck.' }
  $newProcess=StartApp $plan.RestartArgs
  if ($null -eq $newProcess) { throw 'New EXE failed to start.' }
  $ready=$false
  for ($i=0; $i -lt 240; $i++) {
    if ([IO.File]::Exists($plan.Receipt) -and [IO.File]::ReadAllText($plan.Receipt) -eq $plan.Version) {
      $ready=$true
      break
    }
    if ($newProcess.HasExited) { break }
    [Threading.Thread]::Sleep(250)
  }
  if (-not $ready) { throw 'New app did not report ready.' }
  # New application opened. Cleanup failures must not roll back a live app.
  $swapped=$false
  try { RemoveOwned $plan.Receipt; RemoveOwned $plan.Backup; Log "Updated to $($plan.Version)." }
  catch { Log "Updated to $($plan.Version); temporary cleanup failed: $($_.Exception.Message)" }
  exit 0
} catch {
  $reason=$_.Exception.Message
  $restored=$false
  # ReplaceFile can report failure after creating the backup. Recover only
  # if it contains the exact old bytes and the destination is ours or missing.
  if (-not $swapped -and [IO.File]::Exists($plan.Backup)) {
    try {
      if ((HashFile $plan.Backup) -eq $plan.Original -and
          (-not [IO.File]::Exists($plan.Target) -or (HashFile $plan.Target) -eq $plan.Expected)) {
        $swapped=$true
      }
    } catch {}
  }
  if ($swapped) {
    try {
      if ($null -ne $newProcess -and -not $newProcess.HasExited) { $newProcess.Kill(); $newProcess.WaitForExit() }
      if ((HashFile $plan.Backup) -ne $plan.Original) { throw 'Backup checksum mismatch; retained for recovery.' }
      if ([IO.File]::Exists($plan.Target)) { [IO.File]::Replace($plan.Backup,$plan.Target,$failedBackup,$true) }
      else { [IO.File]::Move($plan.Backup,$plan.Target) }
      if ((HashFile $plan.Target) -ne $plan.Original) { throw 'Rollback checksum mismatch.' }
      $restored=$true
      try { RemoveOwned $failedBackup } catch {}
      StartApp $plan.RollbackArgs | Out-Null
    } catch { $reason += "; rollback: $($_.Exception.Message)" }
  } elseif ($parentExited) {
    # An aborted update before replacement can restart the unchanged old app.
    try {
      if ((HashFile $plan.Target) -eq $plan.Original) {
        StartApp $plan.RollbackArgs | Out-Null
      }
    } catch {}
  }
  try { RemoveOwned $plan.Stage; RemoveOwned $plan.Receipt } catch {}
  $message="Update failed: $reason"
  if ($restored) { $message += " Previous version restored." }
  elseif ($swapped -or [IO.File]::Exists($plan.Backup)) { $message += " Previous EXE backup: $($plan.Backup)" }
  else { $message += " Original EXE not replaced." }
  Log $message
  if (-not $plan.Quiet) {
    try { Add-Type -AssemblyName System.Windows.Forms; [Windows.Forms.MessageBox]::Show($message,'Tiny Helper') | Out-Null } catch {}
  }
  exit 1
}
`

func updaterCommand(p updateHelperPlan) (*exec.Cmd, error) {
	b, e := json.Marshal(p)
	if e != nil {
		return nil, e
	}
	script := "$plan=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + base64.StdEncoding.EncodeToString(b) + "')) | ConvertFrom-Json\n" + updateHelperScript
	u := utf16.Encode([]rune(script))
	data := make([]byte, len(u)*2)
	for i, v := range u {
		binary.LittleEndian.PutUint16(data[2*i:], v)
	}
	systemRoot := os.Getenv("SystemRoot")
	if systemRoot == "" || !filepath.IsAbs(systemRoot) {
		return nil, errors.New("找不到系统 PowerShell")
	}
	shell := filepath.Join(systemRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if f, e := os.Stat(shell); e != nil || !f.Mode().IsRegular() {
		return nil, errors.New("找不到系统 PowerShell")
	}
	cmd := exec.Command(shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(data))
	cmd.Dir = filepath.Dir(p.Target)
	configureCommand(cmd)
	return cmd, nil
}
func startNativeUpdate(p updatePlan) error {
	cmd, e := updaterCommand(updateHelperPlan{updatePlan: p, RestartArgs: winArgs("--data-dir", p.DataDir, "--update-receipt", p.Receipt), RollbackArgs: winArgs("--data-dir", p.DataDir)})
	if e != nil {
		return e
	}
	if e = cmd.Start(); e != nil {
		return e
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
