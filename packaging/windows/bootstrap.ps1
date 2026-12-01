$ErrorActionPreference = 'Stop'
$native = (Get-CimInstance -ClassName Win32_Processor | Select-Object -First 1).Architecture
if ($native -ne __OW_CPU__) {
    throw 'Для установки Openwe нужна Windows x64.'
}

# Read the SID in the original session, before the UAC prompt. An
# administrator may approve it with a different Windows account.
$owner = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$input64 = [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($owFile))
$line = [regex]::Match($owText, '(?m)^::OW_ELEVATED ([A-Za-z0-9+/=]+)\r?$')
if (!$line.Success) { throw 'Файл установщика Openwe неполный.' }
$installer = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($line.Groups[1].Value))
$configuration = '$owOwner=''' + $owner + '''; $owInput=''' + $input64 + ''';'
$command = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($configuration + $installer))
if ($command.Length -gt 30000) { throw 'Команда установки превысила допустимый размер.' }
$powershell = Join-Path ([Environment]::SystemDirectory) 'WindowsPowerShell\v1.0\powershell.exe'
$process = Start-Process -FilePath $powershell -WorkingDirectory ([Environment]::SystemDirectory) -ArgumentList '-NoLogo', '-NoProfile', '-NonInteractive', '-EncodedCommand', $command -Verb RunAs -Wait -PassThru
if ($process.ExitCode -ne 0) { throw "Системная установка Openwe завершилась с кодом $($process.ExitCode)." }

$registry = [Microsoft.Win32.RegistryKey]::OpenBaseKey([Microsoft.Win32.RegistryHive]::LocalMachine, [Microsoft.Win32.RegistryView]::Registry64)
$current = $registry.OpenSubKey('SOFTWARE\Microsoft\Windows\CurrentVersion')
try { $directory = Join-Path ($current.GetValue('ProgramFilesDir')) 'Openwe' }
finally { $current.Dispose(); $registry.Dispose() }
$program = Join-Path $directory 'openwe.exe'
& $program --windows-configure-install
if ($LASTEXITCODE -ne 0) { throw 'Не удалось завершить настройку Openwe.' }
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
$elements = @($userPath -split ';')
$present = $elements | Where-Object { [Environment]::ExpandEnvironmentVariables($_.TrimEnd('\')) -ieq $directory }
if (!$present) {
    $updatedPath = (@($elements | Where-Object { $_ }) + $directory) -join ';'
    [Environment]::SetEnvironmentVariable('Path', $updatedPath, 'User')
}
if ($env:OPENWE_INSTALL_NO_START -eq '1') {
    Write-Host 'Openwe установлен, служба проверена.'
    exit 0
}
& $program --start-tray
Start-Process -FilePath $program
exit 0
