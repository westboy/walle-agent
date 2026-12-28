param(
    [int]$DurationSeconds = 300,
    [int]$IntervalSeconds = 5,
    [string]$OutputPath = (Join-Path (Split-Path -Parent $PSScriptRoot) ".cache\webview2-memory.json"),
    [string]$Phase = "manual",
    [string[]]$ProcessNames = @("walle.exe", "walle-cli.exe", "walle")
)

$ErrorActionPreference = "Stop"
if ($DurationSeconds -lt 1 -or $IntervalSeconds -lt 1) {
    throw "DurationSeconds and IntervalSeconds must be positive."
}

$rootProcesses = @(Get-CimInstance Win32_Process | Where-Object {
    $_.Name -in $ProcessNames
})
if ($rootProcesses.Count -eq 0) {
    throw "No running walle process was found. Start walle before measuring."
}

$allProcesses = @(Get-CimInstance Win32_Process)
$related = @{}
foreach ($process in $rootProcesses) { $related[[int]$process.ProcessId] = $true }
do {
    $added = $false
    foreach ($process in $allProcesses) {
        $parentId = [int]$process.ParentProcessId
        if ($related.ContainsKey($parentId) -and -not $related.ContainsKey([int]$process.ProcessId)) {
            $related[[int]$process.ProcessId] = $true
            $added = $true
        }
    }
} while ($added)

$root = $rootProcesses | Sort-Object ProcessId | Select-Object -First 1
$metadata = [ordered]@{
    phase = $Phase
    capturedAt = (Get-Date).ToString("o")
    durationSeconds = $DurationSeconds
    intervalSeconds = $IntervalSeconds
    rootProcessId = [int]$root.ProcessId
    executable = $root.ExecutablePath
    processNames = @($ProcessNames)
    osVersion = (Get-CimInstance Win32_OperatingSystem).Version
    webView2Version = $null
}
try {
    $webView = $allProcesses | Where-Object Name -eq "msedgewebview2.exe" | Select-Object -First 1
    if ($webView) { $metadata.webView2Version = (Get-Item -LiteralPath $webView.ExecutablePath).VersionInfo.ProductVersion }
} catch {
    $metadata.webView2Version = "unavailable"
}

$samples = New-Object System.Collections.Generic.List[object]
$deadline = (Get-Date).AddSeconds($DurationSeconds)
while ((Get-Date) -lt $deadline) {
    $capturedAt = (Get-Date).ToString("o")
    foreach ($process in Get-CimInstance Win32_Process) {
        if (-not $related.ContainsKey([int]$process.ProcessId)) { continue }
        $samples.Add([pscustomobject]@{
            timestamp = $capturedAt
            processId = [int]$process.ProcessId
            parentProcessId = [int]$process.ParentProcessId
            name = $process.Name
            workingSetBytes = [int64]$process.WorkingSetSize
            privateBytes = [int64]$process.PrivatePageCount
        })
    }
    Start-Sleep -Seconds $IntervalSeconds
}

$directory = Split-Path -Parent $OutputPath
if ($directory) { New-Item -ItemType Directory -Path $directory -Force | Out-Null }
[pscustomobject]@{
    metadata = $metadata
    samples = $samples.ToArray()
} | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath $OutputPath -Encoding UTF8

Write-Output ("Saved {0} samples to {1}" -f $samples.Count, $OutputPath)
