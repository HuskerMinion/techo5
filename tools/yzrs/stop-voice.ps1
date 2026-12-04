# Stops the PTT client started from this folder. The device releases the
# microphone itself when the heartbeat stops, so a hard stop is safe.
# Phase 2C-2: also stops the cc launcher and any cc it started (process tree).
$ErrorActionPreference = 'Stop'
$bridge = Join-Path $PSScriptRoot 'voice_bridge.py'
$launcher = Join-Path $PSScriptRoot 'cc_launcher.py'
$all = @(Get-CimInstance Win32_Process -Filter "Name = 'python.exe' OR Name = 'pythonw.exe'" | Where-Object { $_.CommandLine })
$clients = @($all | Where-Object { $_.CommandLine.Contains($bridge) })
$launchers = @($all | Where-Object { $_.CommandLine.Contains($launcher) })
foreach ($l in $launchers) {
    # /T ends the cc run under it too; a request cut short stays in the inbox.
    & taskkill.exe /T /F /PID $l.ProcessId | Out-Null
}
if ($launchers.Count -gt 0) {
    Write-Output ('cc launcher stopped (' + $launchers.Count + ' processes).')
}
if ($clients.Count -eq 0) {
    Write-Output 'PTT client is not running.'
    exit 0
}
foreach ($client in $clients) {
    Stop-Process -Id $client.ProcessId -Force
}
Write-Output ('PTT client stopped (' + $clients.Count + ' processes).')
