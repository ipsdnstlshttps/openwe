$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
$stream = [IO.MemoryStream]::new([Convert]::FromBase64String($env:OPENWE_TRAY_PUFF))
$bitmap = [Drawing.Bitmap]::new($stream)
$icon = [Drawing.Icon]::FromHandle($bitmap.GetHicon())
$tray = [Windows.Forms.NotifyIcon]::new()
$parent = [Diagnostics.Process]::GetProcessById([int]$env:OPENWE_TRAY_PARENT)
$lifetime = [Windows.Forms.Timer]::new()
$lifetime.Interval = 1000
$lifetime.Add_Tick({ if ($parent.HasExited) { [Windows.Forms.Application]::ExitThread() } })
try {
    $tray.Text = 'Openwe'
    $tray.Icon = $icon
    $tray.Add_MouseClick({
        param($sender, $eventArgs)
        if ($eventArgs.Button -eq [Windows.Forms.MouseButtons]::Left) {
            Start-Process -FilePath $env:OPENWE_TRAY_EXE
        }
    })
    $tray.Visible = $true
    $lifetime.Start()
    [Windows.Forms.Application]::Run()
} finally {
    $lifetime.Dispose()
    $parent.Dispose()
    $tray.Dispose()
    $icon.Dispose()
    $bitmap.Dispose()
    $stream.Dispose()
}
