# Opens the exact file people download, checks that its window appears, and photographs the whole screen.
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot
$shots = Join-Path $PSScriptRoot 'shots'; New-Item -ItemType Directory -Force $shots | Out-Null
$zip = Join-Path $root 'Loaded-Mile-Demo.zip'; $home1 = Join-Path $env:RUNNER_TEMP 'real app'
Expand-Archive $zip $home1 -Force
$exe = Join-Path $home1 'Loaded Mile Demo.exe'
$want = (& go run ./tools/release version).Trim() + '.0'
$have = (Get-Item $exe).VersionInfo.ProductVersion
if ($have -ne $want) { throw "Windows shows version $have but the page says $want" }
$env:LM_TEST_BROWSER_ARGS = '--remote-debugging-port=9333'   # the real app must ignore this
$p = Start-Process $exe -PassThru
$end = (Get-Date).AddSeconds(60)
do { Start-Sleep -Milliseconds 500; $p.Refresh(); if ($p.HasExited) { throw "The app closed by itself, code $($p.ExitCode)" } } until ($p.MainWindowTitle -or (Get-Date) -gt $end)
if ($p.MainWindowTitle -ne 'Loaded Mile demo') { throw "No window after 60 seconds, title '$($p.MainWindowTitle)'" }
Start-Sleep 8
$healthy = Join-Path $env:LOCALAPPDATA 'Loaded Mile Demo'
if (-not (Test-Path $healthy)) { throw 'The app did not make its data folder' }
if (-not $p.Responding) { throw 'The window is not responding' }
if (Test-NetConnection 127.0.0.1 -Port 9333 -InformationLevel Quiet -WarningAction SilentlyContinue) { throw 'The real app can be controlled from outside' }
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
$b = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
$img = New-Object System.Drawing.Bitmap $b.Width, $b.Height
[System.Drawing.Graphics]::FromImage($img).CopyFromScreen($b.Location, [System.Drawing.Point]::Empty, $b.Size)
$img.Save((Join-Path $shots '00-real-app-on-windows.png'))
$p.CloseMainWindow() | Out-Null
if (-not $p.WaitForExit(15000)) { throw 'The app did not close when asked' }
Write-Host "ok   the real app opened, version $have, and closed normally"
