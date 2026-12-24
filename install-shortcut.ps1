# Creates Desktop and Start Menu shortcuts for Legal Llama with its transparent app icon.
# Run once after building Legal-Llama.exe.

$ErrorActionPreference = "Stop"
$RepoDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$ExePath = Join-Path $RepoDir "Legal-Llama.exe"
$IconPath = Join-Path $RepoDir "app.ico"

if (-not (Test-Path $ExePath)) {
    Write-Error "Legal-Llama.exe not found in $RepoDir. Build it first with: go build -ldflags='-H=windowsgui -s -w' -o Legal-Llama.exe ./cmd/desktop"
}

$WshShell = New-Object -ComObject WScript.Shell
$DesktopDir = [Environment]::GetFolderPath("Desktop")
$StartMenuDir = Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs"

# Remove legacy SG Playbook Reviewer shortcuts so only Legal Llama appears
foreach ($oldLnk in @(
    (Join-Path $DesktopDir "SG Playbook Reviewer.lnk"),
    (Join-Path $StartMenuDir "SG Playbook Reviewer.lnk")
)) {
    if (Test-Path $oldLnk) {
        Remove-Item $oldLnk -Force
        Write-Host "Removed legacy shortcut: $oldLnk"
    }
}

$ShortcutTargets = @(
    (Join-Path $DesktopDir "Legal Llama.lnk"),
    (Join-Path $StartMenuDir "Legal Llama.lnk")
)

foreach ($lnkPath in $ShortcutTargets) {
    $shortcut = $WshShell.CreateShortcut($lnkPath)
    $shortcut.TargetPath = $ExePath
    $shortcut.WorkingDirectory = $RepoDir
    $shortcut.Description = "Legal Llama - Local-First Singapore Contract Playbook Reviewer"
    if (Test-Path $IconPath) {
        $shortcut.IconLocation = "$IconPath,0"
    } else {
        $shortcut.IconLocation = "$ExePath,0"
    }
    $shortcut.Save()
    Write-Host "Created shortcut: $lnkPath"
}

Write-Host ""
Write-Host "Done! You can now launch 'Legal Llama' from your Desktop or Start Menu,"
Write-Host "or right-click the shortcut and choose 'Pin to taskbar' for one-click access."
