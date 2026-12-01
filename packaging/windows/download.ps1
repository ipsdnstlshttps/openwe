$ErrorActionPreference = 'Stop'
$asset = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('__OW_RELEASE_ASSET__')) | ConvertFrom-Json
$cpu = (Get-CimInstance -ClassName Win32_Processor | Select-Object -First 1).Architecture
if ($cpu -ne 9) { throw 'Для установки Openwe нужна Windows x64.' }
$folder = Join-Path ([IO.Path]::GetTempPath()) ('openwe-' + [Guid]::NewGuid().ToString('N'))
[IO.Directory]::CreateDirectory($folder) | Out-Null
try {
    $owFile = Join-Path $folder 'bundle.cmd'
    Write-Host 'Скачиваю Openwe…'
    & curl.exe --fail --location --progress-bar --retry 2 --max-time 180 $asset.url -o $owFile
    if ($LASTEXITCODE -ne 0) { throw 'Не удалось скачать комплект Openwe.' }
    Write-Host 'Проверяю контрольную сумму…'
    $data = [IO.File]::ReadAllBytes($owFile)
    $algorithm = [Security.Cryptography.SHA256]::Create()
    try { $digest = [BitConverter]::ToString($algorithm.ComputeHash($data)).Replace('-', '').ToLowerInvariant() }
    finally { $algorithm.Dispose() }
    if ($digest -cne $asset.sha256) { throw 'Контрольная сумма комплекта Openwe не совпала.' }
    $owText = [Text.Encoding]::UTF8.GetString($data)
    $line = [regex]::Match($owText, '(?m)^::OW_BOOTSTRAP ([A-Za-z0-9+/=]+)\r?$')
    if (!$line.Success) { throw 'Комплект Openwe неполный.' }
    $installer = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($line.Groups[1].Value))
    # Execute exactly the verified bytes. The elevated stage independently
    # checks the embedded ZIP before it writes anything.
    & ([ScriptBlock]::Create($installer))
} finally {
    Remove-Item -LiteralPath $folder -Recurse -Force -ErrorAction SilentlyContinue
}
