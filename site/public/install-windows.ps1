$ErrorActionPreference = 'Stop'
if ((Get-CimInstance Win32_Processor | Select-Object -First 1).Architecture -ne 9) {
    throw 'Openwe requires Windows x64.'
}
$repo = 'https://github.com/ipsdnstlshttps/openwe'
$latest = & curl.exe -fsSL --retry 2 --max-time 30 -o NUL -w '%{url_effective}' "$repo/releases/latest"
if ($LASTEXITCODE -ne 0 -or -not ($latest -cmatch ('^' + [regex]::Escape("$repo/releases/tag/") + '(v[0-9]+\.[0-9]+\.[0-9]+)$'))) {
    throw 'No stable Openwe release is available.'
}
$tag = $Matches[1]
$folder = Join-Path ([IO.Path]::GetTempPath()) ('openwe-' + [Guid]::NewGuid().ToString('N'))
[IO.Directory]::CreateDirectory($folder) | Out-Null
try {
    $base = "$repo/releases/download/$tag"
    $sums = Join-Path $folder 'SHA256SUMS'
    $bundle = Join-Path $folder 'openwe-windows.cmd'
    & curl.exe -fsSL --retry 2 --max-time 30 "$base/SHA256SUMS" -o $sums
    if ($LASTEXITCODE -ne 0) { throw 'Could not download Openwe checksums.' }
    & curl.exe -fsSL --retry 2 --max-time 300 "$base/openwe-windows.cmd" -o $bundle
    if ($LASTEXITCODE -ne 0) { throw 'Could not download the Openwe installer.' }
    $hashes = @(Get-Content -LiteralPath $sums | Where-Object { $_ -match '^[a-f0-9]{64}\s+openwe-windows\.cmd$' })
    if ($hashes.Count -ne 1 -or (Get-FileHash -LiteralPath $bundle -Algorithm SHA256).Hash -ine ($hashes[0] -split '\s+')[0]) {
        throw 'Openwe installer checksum mismatch.'
    }
    $owFile = $bundle
    $owText = [IO.File]::ReadAllText($owFile)
    $payload = [regex]::Match($owText, '(?m)^::OW_BOOTSTRAP ([A-Za-z0-9+/=]+)\r?$')
    if (!$payload.Success) { throw 'Incomplete Openwe installer.' }
    $installer = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($payload.Groups[1].Value))
    & ([ScriptBlock]::Create($installer))
} finally {
    Remove-Item -LiteralPath $folder -Recurse -Force -ErrorAction SilentlyContinue
}
