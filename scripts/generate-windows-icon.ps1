$ErrorActionPreference = 'Stop'

$repo = Split-Path -Parent $PSScriptRoot
$source = Join-Path $repo 'internal/app/appicon.png'
$module = Join-Path $repo 'go.mod'
$match = Select-String -LiteralPath $module -Pattern '^\s*github\.com/wailsapp/wails/v3\s+(\S+)'
if (-not $match) {
    throw 'Could not find the Wails version in go.mod.'
}
$expectedVersion = $match.Matches[0].Groups[1].Value
$actualVersion = ((& wails3 version 2>&1) | ForEach-Object { $_.ToString() } | Out-String).Trim()
if ($LASTEXITCODE -ne 0 -or $actualVersion -ne $expectedVersion) {
    throw "Install wails3 $expectedVersion to regenerate the checked-in Windows resources. Found $actualVersion."
}

$temporary = Join-Path ([IO.Path]::GetTempPath()) ('walle-icon-' + [Guid]::NewGuid().ToString('N'))
$icon = Join-Path $temporary 'walle.ico'
$manifest = Join-Path $temporary 'walle.manifest'
$targets = @('amd64', 'arm64')
$resources = $targets | ForEach-Object { "walle_gui_windows_$_.syso" }
New-Item -ItemType Directory -Path $temporary | Out-Null

try {
    # Match Wails' PerMonitorV2 manifest so it does not have to set DPI awareness again at startup.
    Set-Content -LiteralPath $manifest -Encoding ascii -Value @'
<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">permonitorv2,permonitor</dpiAwareness>
    </windowsSettings>
  </application>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security>
      <requestedPrivileges>
        <requestedExecutionLevel level="asInvoker" uiAccess="false" />
      </requestedPrivileges>
    </security>
  </trustInfo>
</assembly>
'@

    & wails3 generate icons -input $source -windowsfilename $icon '-macfilename='
    if ($LASTEXITCODE -ne 0) {
        throw 'Wails could not generate the Windows icon.'
    }

    foreach ($arch in $targets) {
        $output = Join-Path $temporary "walle_gui_windows_$arch.syso"
        & wails3 generate syso -arch $arch -icon $icon -manifest $manifest -out $output
        if ($LASTEXITCODE -ne 0) {
            throw "Wails could not generate the Windows $arch resource."
        }
    }
    foreach ($resource in $resources) {
        Copy-Item -LiteralPath (Join-Path $temporary $resource) -Destination (Join-Path $repo $resource)
    }
} finally {
    foreach ($file in @($icon, $manifest) + ($resources | ForEach-Object { Join-Path $temporary $_ })) {
        if (Test-Path -LiteralPath $file -PathType Leaf) {
            Remove-Item -LiteralPath $file
        }
    }
    Remove-Item -LiteralPath $temporary
}
