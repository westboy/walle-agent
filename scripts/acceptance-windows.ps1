[CmdletBinding()]
param(
    [string]$ReportDirectory = ".cache/windows-acceptance",
    [int]$StartupTimeoutSeconds = 60
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) {
    throw "This acceptance runner only supports Windows."
}

$RepoRoot = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot ".."))
$ReportRoot = [System.IO.Path]::GetFullPath((Join-Path $RepoRoot $ReportDirectory))
$null = New-Item -ItemType Directory -Force -Path $ReportRoot
Push-Location $RepoRoot
try {
    $Go = (Get-Command go.exe -ErrorAction Stop).Source
    $Pnpm = (Get-Command pnpm.cmd -ErrorAction Stop).Source
} finally {
    Pop-Location
}

$script:Results = [System.Collections.Generic.List[object]]::new()
$script:CheckSequence = 0

function Add-Result {
    param(
        [string]$Name,
        [string]$Category,
        [bool]$Passed,
        [double]$DurationSeconds,
        [string]$LogPath,
        [string]$Detail
    )
    $script:Results.Add([pscustomobject]@{
        name = $Name
        category = $Category
        passed = $Passed
        durationSeconds = [Math]::Round($DurationSeconds, 3)
        logPath = $LogPath
        detail = $Detail
    })
}

function Invoke-NativeCheck {
    param(
        [string]$Name,
        [string]$Category,
        [string]$Executable,
        [string[]]$Arguments,
        [string]$Detail = ""
    )
    $script:CheckSequence++
    $safeName = $Name -replace "[^A-Za-z0-9._-]", "_"
    $logPath = Join-Path $ReportRoot ("{0:D2}-{1}.log" -f $script:CheckSequence, $safeName)
    $started = Get-Date
    $output = ""
    $code = 1
    $oldPreference = $ErrorActionPreference
    try {
        $ErrorActionPreference = "Continue"
        $global:LASTEXITCODE = 0
        $output = (& $Executable @Arguments 2>&1 | Out-String)
        $code = $LASTEXITCODE
    } catch {
        $output = $_.Exception.ToString()
    } finally {
        $ErrorActionPreference = $oldPreference
    }
    $duration = ((Get-Date) - $started).TotalSeconds
    [System.IO.File]::WriteAllText($logPath, $output, [System.Text.UTF8Encoding]::new($false))
    $passed = ($code -eq 0)
    Add-Result -Name $Name -Category $Category -Passed $passed -DurationSeconds $duration -LogPath $logPath -Detail $Detail
    if (-not $passed) {
        throw "Check failed: $Name (exit $code). See $logPath"
    }
}

function Invoke-ScriptCheck {
    param(
        [string]$Name,
        [string]$Category,
        [scriptblock]$Action,
        [string]$Detail = ""
    )
    $script:CheckSequence++
    $safeName = $Name -replace "[^A-Za-z0-9._-]", "_"
    $logPath = Join-Path $ReportRoot ("{0:D2}-{1}.log" -f $script:CheckSequence, $safeName)
    $started = Get-Date
    $output = ""
    $passed = $false
    try {
        $output = (& $Action 2>&1 | Out-String)
        $passed = $true
    } catch {
        $output = $_.Exception.ToString()
    }
    $duration = ((Get-Date) - $started).TotalSeconds
    [System.IO.File]::WriteAllText($logPath, $output, [System.Text.UTF8Encoding]::new($false))
    Add-Result -Name $Name -Category $Category -Passed $passed -DurationSeconds $duration -LogPath $logPath -Detail $Detail
    if (-not $passed) {
        throw "Check failed: $Name. See $logPath"
    }
}

function Read-SharedText {
    param([string]$Path)
    $stream = [System.IO.File]::Open($Path, [System.IO.FileMode]::Open, [System.IO.FileAccess]::Read, [System.IO.FileShare]::ReadWrite)
    try {
        $reader = [System.IO.StreamReader]::new($stream)
        try {
            return $reader.ReadToEnd()
        } finally {
            $reader.Dispose()
        }
    } finally {
        $stream.Dispose()
    }
}

function Stop-AcceptanceProcess {
    param([System.Diagnostics.Process]$Process)
    if ($null -eq $Process -or $Process.HasExited) {
        return
    }
    Stop-Process -Id $Process.Id -Force -ErrorAction SilentlyContinue
    $null = $Process.WaitForExit(10000)
}

function Start-AcceptanceGui {
    param(
        [string]$DataDirectory,
        [string]$WorkspaceDirectory,
        [string]$Label
    )
    $logPath = Join-Path $DataDirectory "logs/walle.log"
    $stdoutPath = Join-Path $DataDirectory "$Label.stdout.log"
    $stderrPath = Join-Path $DataDirectory "$Label.stderr.log"
    $names = @("WALLE_DATA_DIR", "WALLE_WORKSPACE", "WALLE_LOG_FORMAT", "WALLE_LOG_LEVEL", "WALLE_LOG_FILE")
    $previous = @{}
    foreach ($name in $names) {
        $previous[$name] = [Environment]::GetEnvironmentVariable($name, "Process")
    }
    $process = $null
    try {
        [Environment]::SetEnvironmentVariable("WALLE_DATA_DIR", $DataDirectory, "Process")
        [Environment]::SetEnvironmentVariable("WALLE_WORKSPACE", $WorkspaceDirectory, "Process")
        [Environment]::SetEnvironmentVariable("WALLE_LOG_FORMAT", "json", "Process")
        [Environment]::SetEnvironmentVariable("WALLE_LOG_LEVEL", "info", "Process")
        [Environment]::SetEnvironmentVariable("WALLE_LOG_FILE", "1", "Process")
        $process = Start-Process -FilePath $script:GuiExe -WorkingDirectory $RepoRoot -PassThru -WindowStyle Hidden `
            -RedirectStandardOutput $stdoutPath -RedirectStandardError $stderrPath
        $deadline = (Get-Date).AddSeconds($StartupTimeoutSeconds)
        while ((Get-Date) -lt $deadline) {
            if ($process.HasExited) {
                $stderrText = if (Test-Path $stderrPath) { Read-SharedText -Path $stderrPath } else { "" }
                throw "GUI exited before startup. exit=$($process.ExitCode) stderr=$stderrText"
            }
            if (Test-Path $logPath) {
                $logText = Read-SharedText -Path $logPath
                if ($logText -match "app\.started") {
                    if ($logText -match "app\.assets_missing") {
                        throw "GUI started without embedded frontend assets."
                    }
                    if ($logText -match "app\.start_failed") {
                        throw "GUI recorded app.start_failed."
                    }
                    return [pscustomobject]@{
                        Process = $process
                        LogPath = $logPath
                        StdoutPath = $stdoutPath
                        StderrPath = $stderrPath
                        LogText = $logText
                    }
                }
            }
            Start-Sleep -Milliseconds 500
        }
        throw "GUI did not report app.started within $StartupTimeoutSeconds seconds."
    } catch {
        Stop-AcceptanceProcess -Process $process
        throw
    } finally {
        foreach ($name in $names) {
            [Environment]::SetEnvironmentVariable($name, $previous[$name], "Process")
        }
    }
}

$runRoot = Join-Path $ReportRoot ("run-" + (Get-Date -Format "yyyyMMdd-HHmmss") + "-" + [Guid]::NewGuid().ToString("N").Substring(0, 8))
$null = New-Item -ItemType Directory -Force -Path $runRoot
$dataDirectory = Join-Path $runRoot "data"
$workspaceDirectory = Join-Path $runRoot "workspace"
$null = New-Item -ItemType Directory -Force -Path $dataDirectory
$null = New-Item -ItemType Directory -Force -Path $workspaceDirectory
$script:GuiExe = Join-Path $runRoot "walle-acceptance.exe"

$env:WALLE_INSECURE_MEM_KEYRING = "1"

Invoke-NativeCheck -Name "go-build" -Category "baseline" -Executable $Go -Arguments @("build", "./...")
Invoke-NativeCheck -Name "go-vet" -Category "baseline" -Executable $Go -Arguments @("vet", "./...")
Invoke-NativeCheck -Name "go-affected-tests" -Category "acceptance" -Executable $Go -Arguments @(
    "test", "-count=1", "./internal/agent", "./internal/services", "./internal/storage",
    "./internal/workitem", "./internal/app", "./internal/tools/..."
) -Detail "Single-run segments, retries, settlement, circuit breaker, recovery, session full access, app assembly and tools."
Invoke-NativeCheck -Name "frontend-tests" -Category "acceptance" -Executable $Pnpm -Arguments @(
    "--dir", "frontend", "test"
) -Detail "Task cards, continuation actions, full-access session store and all frontend regressions."
Invoke-NativeCheck -Name "frontend-build" -Category "baseline" -Executable $Pnpm -Arguments @(
    "--dir", "frontend", "build"
)
Invoke-NativeCheck -Name "build-root-gui" -Category "native-smoke" -Executable $Go -Arguments @(
    "build", "-o", $script:GuiExe, "."
) -Detail "Build the root GUI entry so frontend assets are embedded."

Invoke-ScriptCheck -Name "verify-gui-entry" -Category "native-smoke" -Action {
    $info = (& $Go version -m $script:GuiExe | Out-String)
    if ($info -notmatch "(?m)^\s*path\s+walle-agent\s*$") {
        throw "Expected root walle-agent GUI entry. Build info:`n$info"
    }
    if ($info -match "walle-agent/cmd/walle") {
        throw "Acceptance binary was built from the CLI entry.`n$info"
    }
    "Root GUI entry verified."
}

Invoke-ScriptCheck -Name "gui-first-start" -Category "native-smoke" -Action {
    $state = Start-AcceptanceGui -DataDirectory $dataDirectory -WorkspaceDirectory $workspaceDirectory -Label "first"
    try {
        "GUI reported app.started with embedded assets. pid=$($state.Process.Id)"
    } finally {
        Stop-AcceptanceProcess -Process $state.Process
    }
} -Detail "Isolated data directory; verifies app.started and absence of app.assets_missing."

Invoke-ScriptCheck -Name "gui-restart" -Category "native-smoke" -Action {
    $activeLog = Join-Path $dataDirectory "logs/walle.log"
    if (Test-Path $activeLog) {
        Move-Item -LiteralPath $activeLog -Destination (Join-Path $dataDirectory "logs/first-walle.log") -Force
    }
    $state = Start-AcceptanceGui -DataDirectory $dataDirectory -WorkspaceDirectory $workspaceDirectory -Label "second"
    try {
        "GUI restarted successfully against the same migrated data directory. pid=$($state.Process.Id)"
    } finally {
        Stop-AcceptanceProcess -Process $state.Process
    }
} -Detail "Archives the first log, then requires a fresh app.started from the second process on the same migrated data directory."

$failed = @($script:Results | Where-Object { -not $_.passed })
$report = [pscustomobject]@{
    generatedAt = (Get-Date).ToString("o")
    repository = $RepoRoot
    guiBinary = $script:GuiExe
    automated = $true
    allPassed = ($failed.Count -eq 0)
    coverage = @(
        "Go build/vet and affected package tests",
        "Frontend tests and production build",
        "Root GUI embedded-asset startup and restart",
        "Single-run segmentation and retry regression tests",
        "Settlement, circuit breaker, recovery and session authorization regression tests",
        "Task card and full-access store component tests"
    )
    notCovered = @(
        "Real provider calls and real model behavior",
        "Pixel-level WebView2 interaction and native confirmation dialog visuals",
        "Cross-midnight or long-duration wall-clock experiments",
        "Manual keyboard, narrow-window and right-side workspace ergonomics"
    )
    results = @($script:Results)
}
$jsonPath = Join-Path $ReportRoot "report.json"
$summaryPath = Join-Path $ReportRoot "summary.md"
[System.IO.File]::WriteAllText($jsonPath, ($report | ConvertTo-Json -Depth 8), [System.Text.UTF8Encoding]::new($false))

$lines = [System.Collections.Generic.List[string]]::new()
$lines.Add("# Windows automated acceptance")
$lines.Add("")
$lines.Add("- Generated: $($report.generatedAt)")
$lines.Add("- All automated checks passed: $($report.allPassed)")
$lines.Add("- GUI binary: $($script:GuiExe)")
$lines.Add("")
$lines.Add("## Checks")
$lines.Add("")
$lines.Add("| Result | Check | Category | Seconds | Detail |")
$lines.Add("|---|---|---|---:|---|")
foreach ($result in $script:Results) {
    $status = if ($result.passed) { "PASS" } else { "FAIL" }
    $detail = $result.detail -replace "\|", "\\|"
    $lines.Add("| $status | $($result.name) | $($result.category) | $($result.durationSeconds) | $detail |")
}
$lines.Add("")
$lines.Add("## Coverage boundary")
$lines.Add("")
$lines.Add("This runner produces repeatable backend, integration, component and binary-startup evidence. It does not claim real-provider or pixel-level native GUI acceptance.")
$lines.Add("")
$lines.Add("Not covered: $($report.notCovered -join '; ').")
[System.IO.File]::WriteAllText($summaryPath, ($lines -join [Environment]::NewLine), [System.Text.UTF8Encoding]::new($false))

Write-Host "Acceptance report: $summaryPath"
if ($failed.Count -gt 0) {
    Write-Error "$($failed.Count) acceptance check(s) failed."
    exit 1
}
Write-Host "All automated acceptance checks passed."
exit 0
