$ErrorActionPreference = "Stop"

# One-command installer for agy-byom on Windows (PowerShell).
$RepoDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$BinDir = Join-Path $env:LOCALAPPDATA "agy-byom\bin"
$BinPath = Join-Path $BinDir "agy-byom.exe"

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    Write-Error "Go 1.26+ is required to build agy-byom from source."
    exit 1
}

Write-Host "==> Syncing embedded plugin & building agy-byom.exe..."
New-Item -ItemType Directory -Force -Path $BinDir | Out-Null
$Tmp = Join-Path $BinDir "agy-byom.exe.tmp"
Push-Location $RepoDir
try {
    $EmbeddedPluginDir = Join-Path $RepoDir "internal\plugin\dist"
    Remove-Item -Recurse -Force -LiteralPath $EmbeddedPluginDir -ErrorAction SilentlyContinue
    New-Item -ItemType Directory -Force -Path $EmbeddedPluginDir | Out-Null
    Copy-Item -Recurse -Force (Join-Path $RepoDir "plugin\*") $EmbeddedPluginDir
    Remove-Item -Recurse -Force -LiteralPath (Join-Path $EmbeddedPluginDir "sidecars\byom_studio\src") -ErrorAction SilentlyContinue

    & go build -trimpath -ldflags="-s -w" -o $Tmp .\cmd\agy-byom
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    $PrevEAP = $ErrorActionPreference; $ErrorActionPreference = "Continue"
    try { & schtasks /End /TN "agy-byom" 2>&1 | Out-Null } catch {} finally { $ErrorActionPreference = $PrevEAP }
    Get-Process -Name "agy-byom" -ErrorAction SilentlyContinue |
        Where-Object { $_.Path -eq $BinPath } |
        ForEach-Object {
            try {
                Stop-Process -Id $_.Id -Force -ErrorAction Stop
                $_.WaitForExit(5000) | Out-Null
            } catch {}
        }
    Move-Item -Force -LiteralPath $Tmp -Destination $BinPath
} catch {
    Remove-Item -Force -LiteralPath $Tmp -ErrorAction SilentlyContinue
    throw
} finally {
    Pop-Location
}
Write-Host "Installed binary: $BinPath"

# Add BinDir to User PATH if missing
$UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (-not ($UserPath -split ";" | Where-Object { $_ -eq $BinDir })) {
    $NewPath = if ([string]::IsNullOrWhiteSpace($UserPath)) { $BinDir } else { "$UserPath;$BinDir" }
    [Environment]::SetEnvironmentVariable("Path", $NewPath, "User")
    $env:Path = "$env:Path;$BinDir"
    Write-Host "Added $BinDir to User PATH."
}

Write-Host "==> Installing Startup launcher & Antigravity integration..."
& $BinPath install --sync
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "==> Installing Antigravity plugin (BYOM Studio, MCP, Hooks)..."
& $BinPath install-plugin --source (Join-Path $RepoDir "plugin")
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

# Create Desktop and Start Menu shortcuts launching Antigravity through the BYOM gateway
$Launcher = Join-Path $env:APPDATA "agy-byom\launch-antigravity.cmd"
if (Test-Path -LiteralPath $Launcher -PathType Leaf) {
    $AgyExe = @(
        (Join-Path $env:LOCALAPPDATA "Programs\Antigravity\Antigravity.exe"),
        (Join-Path $env:LOCALAPPDATA "Antigravity\Antigravity.exe"),
        (Join-Path $env:ProgramFiles "Antigravity\Antigravity.exe")
    ) | Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1

    try {
        $Wsh = New-Object -ComObject WScript.Shell
        $AgyArgs = ""
        $ExistingAgyLnk = @(
            (Join-Path ([Environment]::GetFolderPath("Desktop")) "Antigravity.lnk"),
            (Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs\Antigravity.lnk")
        ) | Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1
        if ($ExistingAgyLnk) {
            try { $AgyArgs = $Wsh.CreateShortcut($ExistingAgyLnk).Arguments } catch {}
        }
        $ShortcutPaths = @(
            (Join-Path ([Environment]::GetFolderPath("Desktop")) "Antigravity (BYOM).lnk"),
            (Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs\Antigravity (BYOM).lnk")
        )
        foreach ($ShortcutPath in $ShortcutPaths) {
            $Dir = Split-Path -Parent $ShortcutPath
            if (-not (Test-Path -LiteralPath $Dir)) { continue }
            $Sc = $Wsh.CreateShortcut($ShortcutPath)
            $Sc.TargetPath = $Launcher
            if ($AgyArgs) { $Sc.Arguments = $AgyArgs }
            $Sc.WorkingDirectory = Split-Path -Parent $Launcher
            $Sc.Description = "Launch Antigravity routed through agy-byom gateway"
            $Sc.WindowStyle = 7
            if ($AgyExe) { $Sc.IconLocation = "$AgyExe,0" }
            $Sc.Save()
        }
        Write-Host "Created Antigravity (BYOM) shortcuts (Desktop & Start Menu)"
    } catch {
        Write-Warning "Could not create Antigravity (BYOM) shortcut: $_"
    }
}

Write-Host "==> Running diagnostics..."
& $BinPath doctor

Write-Host ""
Write-Host "Ready!"
Write-Host "  1. Close and reopen Antigravity directly (no shortcut required; Windows user env vars are configured automatically)"
Write-Host "  2. Open Antigravity -> right pane -> BYOM Studio"
Write-Host "  3. Add a provider, paste your Base URL & API key, pick or fetch models, and click Save & Apply."
