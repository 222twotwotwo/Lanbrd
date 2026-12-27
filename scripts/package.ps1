# Run from the repository root after building dist/Lanbrd.exe.
$ErrorActionPreference = 'Stop'
$modules = go list -deps -f '{{if and .Module (not .Module.Main)}}{{.Module.Path}} {{.Module.Version}} {{.Module.Dir}}{{end}}' .
if ($LASTEXITCODE -ne 0) { throw 'Cannot list linked Go modules' }

$notices = @(
    "Go standard library"
    Get-Content -Raw -LiteralPath (Join-Path (go env GOROOT) LICENSE)
    foreach ($module in ($modules | Where-Object { $_ } | Sort-Object -Unique)) {
        $name, $version, $dir = $module -split ' ', 3
        "$name $version"
        Get-Content -Raw -LiteralPath (Join-Path $dir LICENSE)
    }
)
$notices -join "`n`n" | Set-Content -Encoding utf8 dist/THIRD_PARTY_NOTICES.txt

$zip = 'Lanbrd-windows-amd64.zip'
Compress-Archive -LiteralPath dist/Lanbrd.exe, README.md, README.zh-CN.md, LICENSE, dist/THIRD_PARTY_NOTICES.txt -DestinationPath "dist/$zip" -Force
$hash = (Get-FileHash "dist/$zip" -Algorithm SHA256).Hash.ToLowerInvariant()
"$hash  $zip" | Set-Content -Encoding ascii dist/SHA256SUMS.txt
