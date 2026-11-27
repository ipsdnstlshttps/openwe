$ErrorActionPreference = 'Stop'
# Import built-in modules exclusively from the Windows PowerShell directory.
$env:PSModulePath = [IO.Path]::Combine($PSHOME, 'Modules')
$stage = $null
$directory = $null
$installed = $false
$registered = $false
$backup = $null
$resumeOld = $false
$registry = $null
$current = $null
$lock = $null
$locked = $false
function Test-Xray($path) {
    return (Test-Path -LiteralPath $path -PathType Leaf) -and
        (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -ieq '__OW_XRAY_SHA256__'
}
try {
    $who = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
    if (!$who.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw 'Для системной службы Openwe нужны права администратора.'
    }
    $owner = [Security.Principal.SecurityIdentifier]::new($owOwner).Value
    $lock = [Threading.Mutex]::new($false, 'Global\Openwe.Installation')
    try { $locked = $lock.WaitOne(0) }
    catch [Threading.AbandonedMutexException] { $locked = $true }
    if (!$locked) { throw 'Установка или удаление Openwe уже выполняется.' }
    $native = (Get-CimInstance -ClassName Win32_Processor | Select-Object -First 1).Architecture
    if ($native -ne __OW_CPU__) { throw 'Архитектура комплекта не совпадает с Windows.' }
    $source = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($owInput))
    $text = [IO.File]::ReadAllText($source)
    $payload = [regex]::Match($text, '(?m)^::OW_PAYLOAD\r?\n')
    if (!$payload.Success) { throw 'В установщике отсутствует архив Openwe.' }
    $data = [Convert]::FromBase64String($text.Substring($payload.Index + $payload.Length))
    $algorithm = [Security.Cryptography.SHA256]::Create()
    try { $digest = [BitConverter]::ToString($algorithm.ComputeHash($data)).Replace('-', '').ToLowerInvariant() }
    finally { $algorithm.Dispose() }
    if ($digest -cne '__OW_SHA256__') { throw 'Контрольная сумма архива Openwe не совпала.' }

    $registry = [Microsoft.Win32.RegistryKey]::OpenBaseKey([Microsoft.Win32.RegistryHive]::LocalMachine, [Microsoft.Win32.RegistryView]::Registry64)
    $current = $registry.OpenSubKey('SOFTWARE\Microsoft\Windows\CurrentVersion')
    $programs = $current.GetValue('ProgramFilesDir')
    $directory = Join-Path $programs 'Openwe'
    $executable = Join-Path $directory 'openwe.exe'
    $xrayPath = Join-Path $directory 'xray.exe'
    $serviceCommand = '"' + $executable + '" --windows-service ' + $owner
    if (Get-Service -Name Openwater -ErrorAction SilentlyContinue) {
        throw 'Сначала удалите прежнюю установку командой openwater --uninstall. Профили и настройки сохранятся.'
    }
    $existing = Get-CimInstance -ClassName Win32_Service -Filter "Name='Openwe'"
    if ($existing -or (Test-Path -LiteralPath $directory)) {
        if (!$existing -or $existing.PathName -cne $serviceCommand -or !(Test-Path -LiteralPath $directory -PathType Container)) {
            throw 'Каталог или служба Openwe уже заняты другой установкой.'
        }
        $marker = Join-Path $directory 'bundle.sha256'
        if ((Get-Item -LiteralPath $directory -Force).Attributes -band [IO.FileAttributes]::ReparsePoint -or
            !(Test-Path -LiteralPath $marker -PathType Leaf) -or [IO.File]::ReadAllText($marker) -cnotmatch '\A[0-9a-f]{64}\z') {
            throw 'Не удалось подтвердить существующую установку Openwe.'
        }
        if ([IO.File]::ReadAllText($marker) -ceq $digest) {
            if (Test-Xray $xrayPath) {
                if ($existing.State -ne 'Running') { Start-Service -Name Openwe }
                exit 0
            }
            Write-Host 'Восстанавливаю Xray из проверенного комплекта Openwe.'
        }
    }

    # Write only into a protected directory created after elevation;
    # the verified archive contents stay in memory up to this point.
    $stage = Join-Path $programs ('Openwe.install-' + [Guid]::NewGuid().ToString('N'))
    [IO.Directory]::CreateDirectory((Join-Path $stage 'login')) | Out-Null
    Add-Type -AssemblyName System.IO.Compression
    $stream = [IO.MemoryStream]::new($data, $false)
    try {
        $archive = [IO.Compression.ZipArchive]::new($stream, [IO.Compression.ZipArchiveMode]::Read)
        try {
            $files = @('Openwe.exe', 'login/Openwe.exe', 'xray.exe', 'wintun.dll', 'LICENSE-Xray.txt', 'LICENSE-Wintun.txt')
            if ($archive.Entries.Count -ne $files.Count) { throw 'Состав архива Openwe повреждён.' }
            foreach ($name in $files) {
                $entry = $archive.GetEntry($name)
                if ($null -eq $entry) { throw 'В комплекте отсутствует ' + $name }
                $inputStream = $entry.Open()
                try {
                    $output = [IO.File]::Open((Join-Path $stage $name), [IO.FileMode]::CreateNew)
                    try { $inputStream.CopyTo($output) }
                    finally { $output.Dispose() }
                } finally { $inputStream.Dispose() }
            }
        } finally { $archive.Dispose() }
    } finally { $stream.Dispose() }
    $signature = Get-AuthenticodeSignature -LiteralPath (Join-Path $stage 'wintun.dll')
    if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.GetNameInfo([Security.Cryptography.X509Certificates.X509NameType]::SimpleName, $false) -ne 'WireGuard LLC') {
        throw 'Windows не подтвердила подпись драйвера Wintun.'
    }
    New-Item -ItemType HardLink -Path (Join-Path $stage 'ow.exe') -Target (Join-Path $stage 'Openwe.exe') | Out-Null
    [IO.File]::WriteAllText((Join-Path $stage 'bundle.sha256'), $digest)
    if ($existing) {
        foreach ($trayProcess in Get-CimInstance -ClassName Win32_Process -Filter "Name='openwe.exe'") {
            if ($trayProcess.ExecutablePath -ieq $executable -and $trayProcess.CommandLine -match '[ ]--tray\s*$') {
                Stop-Process -Id $trayProcess.ProcessId -ErrorAction SilentlyContinue
            }
        }
        $old = Get-Service -Name Openwe
        try {
            $resumeOld = $old.Status -ne 'Stopped'
            if ($resumeOld) { Stop-Service -Name Openwe }
            $old.WaitForStatus([ServiceProcess.ServiceControllerStatus]::Stopped, [TimeSpan]::FromSeconds(35))
        } finally { $old.Dispose() }
        $saved = $stage + '.previous'
        try { [IO.Directory]::Move($directory, $saved) }
        catch { throw 'Закройте все окна Openwe и повторите установку.' }
        $backup = $saved
    }
    [IO.Directory]::Move($stage, $directory)
    $installed = $true
    if (!(Test-Xray $xrayPath)) { throw 'Windows не подтвердила целостность установленного Xray.' }
    if (!$existing) {
        New-Service -Name Openwe -DisplayName Openwe -BinaryPathName $serviceCommand -StartupType Automatic | Out-Null
        $registered = $true
    }
    $sc = Join-Path ([Environment]::SystemDirectory) 'sc.exe'
    & $sc failure Openwe 'reset=' '86400' 'actions=' 'restart/2000/restart/10000/restart/60000' | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Не удалось настроить восстановление службы Openwe.' }
    & $sc failureflag Openwe 1 | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Не удалось настроить восстановление после ошибки службы Openwe.' }
    Start-Service -Name Openwe
    $service = Get-Service -Name Openwe
    try { $service.WaitForStatus([ServiceProcess.ServiceControllerStatus]::Running, [TimeSpan]::FromSeconds(10)) }
    finally { $service.Dispose() }
    if ($backup) { Remove-Item -LiteralPath $backup -Recurse -Force -ErrorAction SilentlyContinue }
    exit 0
} catch {
    [Console]::Error.WriteLine($_.Exception.Message)
    if ($existing -and ($backup -or $resumeOld)) {
        try {
            if ($backup) {
                if ($installed) {
                    $service = Get-Service -Name Openwe
                    try {
                        if ($service.Status -ne 'Stopped') { Stop-Service -Name Openwe }
                        $service.WaitForStatus([ServiceProcess.ServiceControllerStatus]::Stopped, [TimeSpan]::FromSeconds(35))
                    } finally { $service.Dispose() }
                    Remove-Item -LiteralPath $directory -Recurse -Force
                    $installed = $false
                }
                [IO.Directory]::Move($backup, $directory)
            }
            if ($resumeOld) { Start-Service -Name Openwe }
        } catch { [Console]::Error.WriteLine($_.Exception.Message) }
        exit 1
    }
    if ($registered) {
        try {
            $service = Get-Service -Name Openwe
            try {
                if ($service.Status -ne 'Stopped') { Stop-Service -Name Openwe }
                $service.WaitForStatus([ServiceProcess.ServiceControllerStatus]::Stopped, [TimeSpan]::FromSeconds(35))
            } finally { $service.Dispose() }
            & (Join-Path ([Environment]::SystemDirectory) 'sc.exe') delete Openwe | Out-Null
            if ($LASTEXITCODE -eq 0) { $registered = $false }
        } catch { [Console]::Error.WriteLine($_.Exception.Message) }
    }
    if ($installed -and !$registered) {
        Remove-Item -LiteralPath $directory -Recurse -Force -ErrorAction SilentlyContinue
    }
    exit 1
} finally {
    if ($stage -and (Test-Path -LiteralPath $stage)) {
        Remove-Item -LiteralPath $stage -Recurse -Force -ErrorAction SilentlyContinue
    }
    if ($current) { $current.Dispose() }
    if ($registry) { $registry.Dispose() }
    if ($locked) { $lock.ReleaseMutex() }
    if ($lock) { $lock.Dispose() }
}
