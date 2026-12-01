# Creates Desktop and Start Menu shortcuts for SG Playbook Reviewer with its custom app icon.
# Run once after building SG-Playbook-Reviewer.exe.

$ErrorActionPreference = "Stop"
$RepoDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$ExePath = Join-Path $RepoDir "SG-Playbook-Reviewer.exe"
$IconPath = Join-Path $RepoDir "app.ico"

if (-not (Test-Path $ExePath)) {
    Write-Error "SG-Playbook-Reviewer.exe not found in $RepoDir. Build it first with: go build -ldflags='-H=windowsgui -s -w' -o SG-Playbook-Reviewer.exe ./cmd/desktop"
}

$WshShell = New-Object -ComObject WScript.Shell

$ShortcutTargets = @(
    (Join-Path ([Environment]::GetFolderPath("Desktop")) "SG Playbook Reviewer.lnk"),
    (Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs\SG Playbook Reviewer.lnk")
)

foreach ($lnkPath in $ShortcutTargets) {
    $shortcut = $WshShell.CreateShortcut($lnkPath)
    $shortcut.TargetPath = $ExePath
    $shortcut.WorkingDirectory = $RepoDir
    $shortcut.Description = "Singapore Playbook Contract Reviewer (Local-First)"
    if (Test-Path $IconPath) {
        $shortcut.IconLocation = "$IconPath,0"
    } else {
        $shortcut.IconLocation = "$ExePath,0"
    }
    $shortcut.Save()
    Write-Host "Created shortcut: $lnkPath"
}

Write-Host ""
Write-Host "Done! You can now launch 'SG Playbook Reviewer' from your Desktop or Start Menu,"
Write-Host "or right-click the shortcut and choose 'Pin to taskbar' for one-click access."
