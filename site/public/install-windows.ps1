$ErrorActionPreference = 'Stop'
if ((Get-CimInstance Win32_Processor | Select-Object -First 1).Architecture -ne 9) {
    throw 'Openwe requires Windows x64.'
}
$repo = 'ipsdnstlshttps/openwe'
$release = Invoke-RestMethod -Uri "https://api.github.com/repos/$repo/releases/latest" -TimeoutSec 30
$tag = $release.tag_name
if ($release.draft -or $release.prerelease -or $tag -cnotmatch '^v[0-9]+\.[0-9]+\.[0-9]+$') {
    throw 'No stable Openwe release is available.'
}
$folder = Join-Path ([IO.Path]::GetTempPath()) ('openwe-' + [Guid]::NewGuid().ToString('N'))
[IO.Directory]::CreateDirectory($folder) | Out-Null
try {
    $base = "https://github.com/$repo/releases/download/$tag"
    $sums = Join-Path $folder 'SHA256SUMS'
    $bundle = Join-Path $folder 'openwe-windows.cmd'
    Invoke-WebRequest -Uri "$base/SHA256SUMS" -UseBasicParsing -TimeoutSec 30 -OutFile $sums
    Invoke-WebRequest -Uri "$base/openwe-windows.cmd" -UseBasicParsing -TimeoutSec 300 -OutFile $bundle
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
