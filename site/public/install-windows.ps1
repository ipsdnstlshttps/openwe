$ErrorActionPreference = 'Stop'
$esc = [string][char]27
$ansi = $false
$width = 80
try {
    $width = [Console]::WindowWidth
    $ansi = ($env:WT_SESSION -or $Host.UI.SupportsVirtualTerminal -or $env:TERM -match 'xterm|vt100|ansi') -and !$env:NO_COLOR -and
        ![Console]::IsErrorRedirected -and $width -ge 38
} catch {}
if ($ansi) { [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false) }
$barWidth = [Math]::Min(42, [Math]::Max(20, $width - 4))
$labels = @('Проверка системы', 'Подготовка установки', 'Загрузка Openwe', 'Проверка файлов', 'Установка')
$plainLabels = @('Checking system', 'Preparing installation', 'Downloading Openwe', 'Verifying files', 'Installing')
$spriteText = @'
__OW_PUFF__
'@
$sprite = $spriteText -split '\r?\n'
$phase = 1
$result = 'installing'
$rendered = 0
$bytes = 0L
$total = 0L
$rate = 0.0
$folder = $null
$child = $null
$code = 1
function Color([string]$color, [string]$value) { "$esc[38;2;${color}m$value$esc[0m" }
$yellow = '__OW_ACTIVE_DARK__'
$green = '__OW_SUCCESS_DARK__'
$gray = '__OW_IDLE_DARK__'
$red = '__OW_FAILURE_DARK__'
$track = '65;71;82'
if ($ansi) {
    $background = ($env:COLORFGBG -split ';')[-1]
    $light = $background -in @('7', '15')
    if (!$background) {
        $theme = Get-ItemProperty -LiteralPath 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize' -ErrorAction SilentlyContinue
        $light = $null -ne $theme -and $theme.AppsUseLightTheme -eq 1
    }
    if ($light) {
        $yellow = '__OW_ACTIVE_LIGHT__'
        $green = '__OW_SUCCESS_LIGHT__'
        $gray = '__OW_IDLE_LIGHT__'
        $red = '__OW_FAILURE_LIGHT__'
        $track = '184;187;198'
    }
}
function Draw {
    if (!$ansi) { return }
    $header = Color $yellow '__OW_ACTIVE_MARKER__ installing'
    $phrase = switch ($phase) {
        4 {'Проверяю пакеты..'}
        5 {'Обустраиваюсь..'}
        default {'Собираю вещи..'}
    }
    $footer = @('', '')
    if ($result -eq 'installed') {
        $header = Color $green '__OW_SUCCESS_MARKER__ installed'
        $phrase = 'Я дома!'
        $footer[0] = 'Установка завершена.'
    } elseif ($result -eq 'failed') {
        $header = Color $red '__OW_FAILURE_MARKER__ failed'
        $phrase = 'Кажется, я застрял..'
        $footer[0] = 'Установка остановлена, попробуйте еще раз.'
        if ($width -lt 47) { $footer = @('Установка остановлена,', 'попробуйте еще раз.') }
    }
    $lines = [Collections.Generic.List[string]]::new()
    for ($i=0; $i -lt 6; $i++) {
        $row = $sprite[$i].Replace('~', $esc)
        if ($i -eq 1) { $row += "  $esc[1mOpenwe$esc[0m $header" }
        if ($i -eq 2) { $row += '  ' + (Color $gray $phrase) }
        $lines.Add($row)
    }
    $lines.Add('')
    for ($i=1; $i -le 5; $i++) {
        $marker = if ($i -lt $phase -or $result -eq 'installed') { Color $green '__OW_SUCCESS_MARKER__' }
            elseif ($i -gt $phase) { Color $gray '__OW_IDLE_MARKER__' }
            elseif ($result -eq 'failed') { Color $red '__OW_FAILURE_MARKER__' }
            else { Color $yellow '__OW_ACTIVE_MARKER__' }
        $line = "$marker $($labels[$i-1])"
        if ($i -ne 3) { $lines.Add($line); continue }
        if ($phase -lt 3) {
            $lines.Add($line); $lines.Add(''); $lines.Add(''); continue
        }
        $fill = 0
        $position = 0
        $barColor = if ($result -eq 'failed') { $red } else { $yellow }
        $volume = '{0:F1} MB' -f ($bytes / 1000000)
        if ($total -gt 0) {
            $percent = [Math]::Min(100,[Math]::Floor(100.0*$bytes/$total))
            $fill = [int][Math]::Floor($barWidth*$percent/100)
            $line += (' ' * ($barWidth - 20)) + ('{0,3}%' -f $percent)
            $volume = '{0:F1} / {1:F1} MB' -f ($bytes / 1000000), ($total / 1000000)
        } else {
            $fill = [int][Math]::Floor($barWidth/4)
            $position = [int]([Math]::Floor($bytes/32768) % ($barWidth-$fill+1))
        }
        if ($phase -gt 3) { $fill = $barWidth; $position = 0; $barColor = $green }
        $bar = (Color $track ('─' * $position)) + (Color $barColor ('━' * $fill)) +
            (Color $track ('─' * ($barWidth-$position-$fill)))
        $speed = '{0:F1} MB/s' -f ($rate/1000000)
        $lines.Add($line)
        $lines.Add('  ' + $bar)
        $lines.Add('  ' + $volume + $speed.PadLeft($barWidth-$volume.Length))
    }
    $lines.Add('')
    $lines.Add($footer[0])
    $lines.Add($footer[1])
    if ($script:rendered) { [Console]::Error.Write("$esc[$($script:rendered)F$esc[J") }
    [Console]::Error.WriteLine(($lines -join "`r`n"))
    $script:rendered = $lines.Count
}
function Step([int]$number) {
    $script:phase = $number
    if ($ansi) { Draw } else { [Console]::Error.WriteLine("[$number/5] $($plainLabels[$number-1])") }
}
function ProgramPath {
    $registry = [Microsoft.Win32.RegistryKey]::OpenBaseKey([Microsoft.Win32.RegistryHive]::LocalMachine, [Microsoft.Win32.RegistryView]::Registry64)
    $current = $registry.OpenSubKey('SOFTWARE\Microsoft\Windows\CurrentVersion')
    try { Join-Path (Join-Path ($current.GetValue('ProgramFilesDir')) 'Openwe') 'openwe.exe' }
    finally { $current.Dispose(); $registry.Dispose() }
}
$originalNoStart = $env:OPENWE_INSTALL_NO_START
$originalVerifiedBundle = $env:OPENWE_VERIFIED_BUNDLE
try {
    Step 1
    if ((Get-CimInstance Win32_Processor | Select-Object -First 1).Architecture -ne 9) { throw 'Openwe requires Windows x64.' }
    Step 2
    $repo = 'https://github.com/ipsdnstlshttps/openwe'
    $latest = & curl.exe -fsSL --retry 2 --max-time 30 -o NUL -w '%{url_effective}' "$repo/releases/latest"
    if ($LASTEXITCODE -ne 0 -or -not ($latest -cmatch ('^' + [regex]::Escape("$repo/releases/tag/") + '(v[0-9]+\.[0-9]+\.[0-9]+)$'))) {
        throw 'No stable Openwe release is available.'
    }
    $base = "$repo/releases/download/$($Matches[1])"
    $folder = Join-Path ([IO.Path]::GetTempPath()) ('openwe-' + [Guid]::NewGuid().ToString('N'))
    [IO.Directory]::CreateDirectory($folder) | Out-Null
    $sums = Join-Path $folder 'SHA256SUMS'
    $bundle = Join-Path $folder 'openwe-windows.cmd'
    & curl.exe -fsSL --retry 2 --max-time 30 "$base/SHA256SUMS" -o $sums
    if ($LASTEXITCODE -ne 0) { throw 'Could not download Openwe checksums.' }

    Step 3
    $headers = Join-Path $folder 'headers'
    $diagnostics = Join-Path $folder 'curl.log'
    $child = Start-Process -FilePath (Get-Command curl.exe -CommandType Application).Source -NoNewWindow -PassThru `
        -ArgumentList "-fsSL --retry 2 --max-time 300 -D `"$headers`" `"$base/openwe-windows.cmd`" -o `"$bundle`"" `
        -RedirectStandardError $diagnostics
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $previous = 0L
    $last = 0.0
    while (!$child.WaitForExit(250)) {
        if (!$ansi) { continue }
        if ([IO.File]::Exists($bundle)) { $bytes = [IO.FileInfo]::new($bundle).Length }
        if ([IO.File]::Exists($headers)) {
            try {
                $response = ([IO.File]::ReadAllText($headers) -split '(?m)(?=^HTTP/)')[-1]
                if ($response -match '(?im)^HTTP/\S+ 200\b' -and $response -match '(?im)^content-length:\s*(\d+)') { $total = [long]$Matches[1] } else { $total = 0L }
            } catch [IO.IOException] {}
        }
        $now = $clock.Elapsed.TotalSeconds
        $rate = [Math]::Max(0, ($bytes-$previous)/($now-$last))
        $last = $now
        $previous = $bytes
        Draw
    }
    if ($child.ExitCode -ne 0) {
        $code = $child.ExitCode
        throw ('Could not download the Openwe package. ' + (Get-Content -LiteralPath $diagnostics -Raw))
    }
    $bytes = [IO.FileInfo]::new($bundle).Length
    $total = $bytes
    Step 4
    $hashes = @(Get-Content -LiteralPath $sums | Where-Object { $_ -match '^[a-f0-9]{64}\s+openwe-windows\.cmd$' })
    if ($hashes.Count -ne 1 -or (Get-FileHash -LiteralPath $bundle -Algorithm SHA256).Hash -ine ($hashes[0] -split '\s+')[0]) {
        throw 'Openwe installer checksum mismatch.'
    }
    Step 5
    $env:OPENWE_INSTALL_NO_START = '1'
    $env:OPENWE_VERIFIED_BUNDLE = $bundle
    # The bundle terminates its PowerShell process with an exit code.
    $packageCommand = @'
$ErrorActionPreference = 'Stop'
try {
    $owFile = $env:OPENWE_VERIFIED_BUNDLE
    Remove-Item Env:OPENWE_VERIFIED_BUNDLE
    $owText = [IO.File]::ReadAllText($owFile)
    $payload = [regex]::Match($owText, '(?m)^::OW_BOOTSTRAP ([A-Za-z0-9+/=]+)\r?$')
    if (!$payload.Success) { throw 'Incomplete Openwe installer.' }
    $installer = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($payload.Groups[1].Value))
    & ([ScriptBlock]::Create($installer))
} catch {
    [Console]::Error.WriteLine($_.Exception.Message)
    exit 1
}
'@
    $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($packageCommand))
    $packageLog = Join-Path $folder 'install.log'
    $packageOutput = Join-Path $folder 'install-output.log'
    $powershell = Join-Path ([Environment]::SystemDirectory) 'WindowsPowerShell\v1.0\powershell.exe'
    $install = Start-Process -FilePath $powershell -NoNewWindow -Wait -PassThru `
        -ArgumentList '-NoLogo', '-NoProfile', '-NonInteractive', '-EncodedCommand', $encoded `
        -RedirectStandardError $packageLog -RedirectStandardOutput $packageOutput
    if ($install.ExitCode -ne 0) {
        $code = $install.ExitCode
        throw ("System installation exited with code $code. " + (Get-Content -LiteralPath $packageLog -Raw))
    }
    $program = ProgramPath
    if (!(Test-Path -LiteralPath $program -PathType Leaf)) { throw 'Openwe was not found after system installation.' }
    $result = 'installed'
    if ($ansi) { Draw } else { [Console]::Error.WriteLine('Openwe installed.') }
    if ($originalNoStart -ne '1') {
        & $program --start-tray
        Start-Process -FilePath $program
    }
} catch {
    $result = 'failed'
    if ($ansi) { Draw } else { [Console]::Error.WriteLine('Openwe: installation stopped. Try again.') }
    [Console]::Error.WriteLine($_.Exception.Message)
    exit $code
} finally {
    $env:OPENWE_INSTALL_NO_START = $originalNoStart
    $env:OPENWE_VERIFIED_BUNDLE = $originalVerifiedBundle
    if ($null -ne $child) { if (!$child.HasExited) { $child.Kill(); $child.WaitForExit() }; $child.Dispose() }
    if ($null -ne $folder) { Remove-Item -LiteralPath $folder -Recurse -Force -ErrorAction SilentlyContinue }
}
