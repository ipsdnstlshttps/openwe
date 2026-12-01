$ErrorActionPreference = 'Stop'
$env:PSModulePath = [IO.Path]::Combine($PSHOME, 'Modules')
$lock = $null
$locked = $false
$backup = $null
$directory = $null
$restoreService = $false
$deletedService = $false

$phase = 0
$drawn = 0
$exitCode = 0
$frames = $null
function Show-Removal([int]$index) {
    if (!$script:frames) {
        $encoded = [IO.MemoryStream]::new([Convert]::FromBase64String($owFrames))
        $gzip = [IO.Compression.GZipStream]::new($encoded, [IO.Compression.CompressionMode]::Decompress)
        $reader = [IO.StreamReader]::new($gzip)
        try { $script:frames = ConvertFrom-Json -InputObject $reader.ReadToEnd() }
        finally { $reader.Dispose() }
    }
    $vt = ($env:WT_SESSION -or $Host.UI.SupportsVirtualTerminal) -and !$env:NO_COLOR -and
        ![Console]::IsOutputRedirected -and [Console]::WindowWidth -ge 60
    if ($vt) { [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false) }
    $row = if ($vt) { 0 } else { 1 }
    $frame = $script:frames[$row][$index]
    if ($vt -and $script:drawn) {
        $escape = [string][char]27
        [Console]::Write("$escape[$($script:drawn)F$escape[J")
    }
    [Console]::WriteLine($frame.Replace("`n", "`r`n"))
    $script:drawn = ($frame -split "`n").Count
}

function Read-InstallationOwnerSettings($root, $sid, $directory) {
    $run = $root.OpenSubKey($sid + '\SOFTWARE\Microsoft\Windows\CurrentVersion\Run', $true)
    if ($run) {
        try {
            $value = $run.GetValue('Openwe', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
            $system = [Environment]::SystemDirectory
            $powershell = Join-Path $system 'WindowsPowerShell\v1.0\powershell.exe'
            $program = (Join-Path $directory 'openwe.exe').Replace("'", "''")
            $legacy = '"' + $powershell + '" -NoP -NonI -W Hidden -C "& ''' + $program + ''' --login-startup"'
            $commands = @(
                ('"' + (Join-Path $directory 'login\Openwe.exe') + '"'),
                ('"' + (Join-Path $directory 'openwe-login.exe') + '"'),
                $legacy
            )
            if ($value -is [string] -and $commands -icontains $value) {
                $preferences = $root.CreateSubKey($sid + '\SOFTWARE\Openwe')
                try { $preferences.SetValue('StartupRestoreAfterUninstall', 1, [Microsoft.Win32.RegistryValueKind]::DWord) }
                finally { $preferences.Dispose() }
                $run.DeleteValue('Openwe', $false)
            }
        } finally { $run.Dispose() }
    }

    $environment = $root.OpenSubKey($sid + '\Environment', $true)
    if (!$environment) { return }
    try {
        $path = $environment.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        if ($path -is [string]) {
            $kept = @($path -split ';' | Where-Object { $_ -ine $directory }) -join ';'
            if ($kept -cne $path) {
                $environment.SetValue('Path', $kept, $environment.GetValueKind('Path'))
            }
        }
    } finally { $environment.Dispose() }
}

try {
    Show-Removal $phase
    $admin = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
    if (!$admin.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw 'Для удаления системной службы Openwe нужны права администратора.'
    }
    $owner = [Security.Principal.SecurityIdentifier]::new($owOwner).Value
    $lock = [Threading.Mutex]::new($false, 'Global\Openwe.Installation')
    try { $locked = $lock.WaitOne(0) }
    catch [Threading.AbandonedMutexException] { $locked = $true }
    if (!$locked) { throw 'Установка или удаление Openwe уже выполняется.' }
    $caller = Get-Process -Id $owCaller -ErrorAction SilentlyContinue
    if ($caller) { $caller.WaitForExit(10000) | Out-Null; $caller.Dispose() }

    $machine = [Microsoft.Win32.RegistryKey]::OpenBaseKey([Microsoft.Win32.RegistryHive]::LocalMachine, [Microsoft.Win32.RegistryView]::Registry64)
    try {
        $current = $machine.OpenSubKey('SOFTWARE\Microsoft\Windows\CurrentVersion')
        try { $programs = $current.GetValue('ProgramFilesDir') }
        finally { $current.Dispose() }
    } finally { $machine.Dispose() }
    $directory = Join-Path $programs 'Openwe'
    $executable = Join-Path $directory 'openwe.exe'
    $expected = '"' + $executable + '" --windows-service ' + $owner
    $record = Get-CimInstance -ClassName Win32_Service -Filter "Name='Openwe'"
    if (!$record -or $record.PathName -ine $expected -or !(Test-Path -LiteralPath $directory -PathType Container)) {
        throw 'Не удалось подтвердить принадлежность системной установки Openwe.'
    }
    if ((Get-Item -LiteralPath $directory -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) {
        throw 'Не удалось подтвердить системный каталог Openwe.'
    }

    $allowed = @('Openwe.exe', 'ow.exe', 'openwe-login.exe', 'login', 'recovery', 'xray.exe', 'wintun.dll',
        'LICENSE-Xray.txt', 'LICENSE-Wintun.txt', 'bundle.sha256')
    foreach ($item in Get-ChildItem -LiteralPath $directory -Force) {
        if ($allowed -inotcontains $item.Name -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
            ($item.PSIsContainer -ne (@('login', 'recovery') -icontains $item.Name))) {
            throw 'В системном каталоге Openwe есть посторонние файлы.'
        }
        if ($item.PSIsContainer) {
            foreach ($entry in Get-ChildItem -LiteralPath $item.FullName -Force) {
                $owned = if ($item.Name -ieq 'login') { $entry.Name -ieq 'Openwe.exe' } else {
                    $entry.Name -ieq 'connection-intent.json' -or $entry.Name -cmatch '\A[.]intent-[0-9]+\z'
                }
                if (!$owned -or $entry.PSIsContainer -or ($entry.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
                    throw 'В каталоге запуска при входе есть посторонние файлы.'
                }
            }
        }
    }
    $marker = Join-Path $directory 'bundle.sha256'
    if (!(Test-Path -LiteralPath $marker -PathType Leaf) -or [IO.File]::ReadAllText($marker) -cnotmatch '\A[0-9a-f]{64}\z') {
        throw 'Не удалось подтвердить существующую установку Openwe.'
    }

    $phase = 1
    Show-Removal $phase
    $service = Get-Service -Name Openwe
    try {
        $restoreService = $service.Status -ne 'Stopped'
        if ($restoreService) { Stop-Service -Name Openwe }
        $service.WaitForStatus([ServiceProcess.ServiceControllerStatus]::Stopped, [TimeSpan]::FromSeconds(35))
    } finally { $service.Dispose() }
    & $executable --windows-check-network-released
    if ($LASTEXITCODE -ne 0) { throw 'Openwe ещё удерживает сетевые настройки. Системные файлы сохранены.' }

    foreach ($trayProcess in Get-CimInstance -ClassName Win32_Process -Filter "Name='openwe.exe'") {
        if ($trayProcess.ExecutablePath -ieq $executable -and $trayProcess.CommandLine -match '[ ]--tray\s*$') {
            Stop-Process -Id $trayProcess.ProcessId -ErrorAction SilentlyContinue
        }
    }
    $candidate = Join-Path $programs ('Openwe.uninstall-' + [Guid]::NewGuid().ToString('N'))
    try { [IO.Directory]::Move($directory, $candidate) }
    catch { throw 'Закройте все окна Openwe и повторите удаление.' }
    $backup = $candidate
    & (Join-Path ([Environment]::SystemDirectory) 'sc.exe') delete Openwe | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Не удалось удалить системную службу Openwe.' }
    $deletedService = $true
    $phase = 2
    Show-Removal $phase
    Remove-Item -LiteralPath $backup -Recurse -Force

    $users = [Microsoft.Win32.RegistryKey]::OpenBaseKey([Microsoft.Win32.RegistryHive]::Users, [Microsoft.Win32.RegistryView]::Registry64)
    try { Read-InstallationOwnerSettings $users $owner $directory }
    finally { $users.Dispose() }
    Show-Removal 3
} catch {
    if (!$deletedService) {
        try {
            if ($backup) { [IO.Directory]::Move($backup, $directory) }
            if ($restoreService) { Start-Service -Name Openwe }
        } catch { [Console]::Error.WriteLine($_.Exception.Message) }
    }
    Show-Removal ($phase + 4)
    [Console]::Error.WriteLine($_.Exception.Message)
    if ($deletedService -and $backup -and (Test-Path -LiteralPath $backup)) {
        [Console]::Error.WriteLine('Оставшиеся файлы Openwe: ' + $backup)
    }
    $exitCode = 1
} finally {
    if ($locked) { $lock.ReleaseMutex() }
    if ($lock) { $lock.Dispose() }
}

if (![Console]::IsInputRedirected) { Read-Host 'Нажмите Enter, чтобы закрыть окно' | Out-Null }
exit $exitCode
