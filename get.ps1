# agy-byom one-liner installer (Windows PowerShell).
#
#   irm https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.ps1 | iex
#
# Downloads the latest release binary (no Go needed), installs the background
# service + Antigravity integration and the BYOM Studio plugin.
#
# Env overrides:
#   $env:AGY_BYOM_VERSION         pin a tag (default: latest)
#   $env:AGY_BYOM_SKIP_CHECKSUM=1 skip SHA-256 verification (NOT recommended)

$ErrorActionPreference = "Stop"
$Repo = "minhdevtry/agy-byom"
$BinDir = Join-Path $env:LOCALAPPDATA "agy-byom\bin"
$BinPath = Join-Path $BinDir "agy-byom.exe"

$Arch = if ([Environment]::Is64BitOperatingSystem) {
    if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { "arm64" } else { "amd64" }
} else { throw "32-bit Windows is not supported." }

if ($env:AGY_BYOM_VERSION) {
    $BaseUrl = "https://github.com/$Repo/releases/download/$($env:AGY_BYOM_VERSION)"
    $Tag = $env:AGY_BYOM_VERSION
} else {
    $BaseUrl = "https://github.com/$Repo/releases/latest/download"
    $Tag = "latest"
}
$Asset = "agy-byom-windows-$Arch.exe"

Write-Host "==> Installing agy-byom ($Tag, windows/$Arch)..."
New-Item -ItemType Directory -Force -Path $BinDir | Out-Null

# Verify SHA-256 checksum. Fail closed: a missing/unreadable SHA256SUMS.txt or
# a missing entry for this asset aborts the install, unless the user explicitly
# opts out with $env:AGY_BYOM_SKIP_CHECKSUM = "1".
$Expected = $null
$SkipDownload = $false
if ($env:AGY_BYOM_SKIP_CHECKSUM -eq "1") {
    Write-Warning "AGY_BYOM_SKIP_CHECKSUM=1 - skipping SHA-256 verification."
    Write-Warning "The downloaded binary will be installed WITHOUT integrity checks."
} else {
    try {
        $SumsResp = Invoke-WebRequest -Uri "$BaseUrl/SHA256SUMS.txt" -UseBasicParsing
    } catch {
        throw "Could not download $BaseUrl/SHA256SUMS.txt - refusing to install an unverified binary. Set `$env:AGY_BYOM_SKIP_CHECKSUM = '1' to skip verification (not recommended). Original error: $_"
    }
    # GitHub Releases serves .txt assets as application/octet-stream, so
    # Invoke-WebRequest returns Content as byte[] instead of string.
    $Sums = if ($SumsResp.Content -is [byte[]]) {
        [System.Text.Encoding]::UTF8.GetString($SumsResp.Content)
    } else {
        [string]$SumsResp.Content
    }
    $Sums = $Sums.TrimStart([char]0xFEFF)
    # Match the exact asset name in field 2 (same semantics as get.sh).
    $Line = ($Sums -split "\r?\n") |
        ForEach-Object { $_.Trim() } |
        Where-Object {
            $Fields = $_ -split "\s+", 2
            ($Fields.Count -ge 2) -and ($Fields[1].TrimStart("*").Trim() -eq $Asset)
        } | Select-Object -First 1
    if (-not $Line) {
        throw "No checksum entry for $Asset in SHA256SUMS.txt - refusing to install an unverified binary. Set `$env:AGY_BYOM_SKIP_CHECKSUM = '1' to skip verification (not recommended)."
    }
    $Expected = ($Line -split "\s+")[0].Trim().ToLower()

    if (Test-Path -LiteralPath $BinPath -PathType Leaf) {
        $Existing = (Get-FileHash -LiteralPath $BinPath -Algorithm SHA256).Hash.ToLower()
        if ($Existing -eq $Expected) {
            Write-Host "Already up to date (checksum verified): $BinPath"
            $SkipDownload = $true
        }
    }
}

if (-not $SkipDownload) {
    $Tmp = Join-Path $BinDir "agy-byom.exe.tmp"
    try {
        try {
            Invoke-WebRequest -Uri "$BaseUrl/$Asset" -OutFile $Tmp -UseBasicParsing
        } catch {
            throw "Could not download $Asset. If no release exists yet, clone the repo and run install.ps1 (requires Go 1.26+). Original error: $_"
        }
        if ($null -ne $Expected) {
            $Actual = (Get-FileHash -LiteralPath $Tmp -Algorithm SHA256).Hash.ToLower()
            if ($Actual -ne $Expected) { throw "Checksum mismatch for $Asset - aborting." }
            Write-Host "Checksum verified"
        }
        # Stop any running agy-byom Scheduled Task / process from BinPath so Windows allows replacing the binary.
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
        Write-Host "Downloaded release binary: $BinPath"
    } catch {
        Remove-Item -Force -LiteralPath $Tmp -ErrorAction SilentlyContinue
        throw
    }
}

# Add BinDir to User PATH if missing
$UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (($UserPath -split ";") -notcontains $BinDir) {
    [Environment]::SetEnvironmentVariable("Path", "$UserPath;$BinDir", "User")
    $env:Path = "$env:Path;$BinDir"
    Write-Host "Added $BinDir to user PATH (restart terminals to pick it up)"
}

Write-Host "==> Installing background service & Antigravity integration..."
& $BinPath install --sync
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "==> Installing BYOM Studio plugin..."
& $BinPath install-plugin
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
Write-Host "  2. Open Antigravity -> BYOM Studio sidecar and pick a provider preset, Detect Local, or Sign in with ChatGPT."
Write-Host "  3. Save & Apply - your models appear in the picker, Orchestrator, and Executor."