param(
    [Parameter(Mandatory=$true)][string]$Python,
    [Parameter(Mandatory=$true)][string]$Config
)
$ErrorActionPreference = 'Stop'
$bridge = Join-Path $PSScriptRoot 'voice_bridge.py'
if (!(Test-Path -LiteralPath $Python) -or !(Test-Path -LiteralPath $Config)) { throw 'Python or private config unavailable' }
# Keep credential-free startup diagnostics in the already protected private directory.
$logID = [Guid]::NewGuid().ToString('N')
$logDir = Split-Path -Parent $Config
# A short lived duplicate exits at the socket lock before loading Whisper. No competing control API.
Start-Process -FilePath $Python -ArgumentList @(('"'+$bridge+'"'), '--config', ('"'+$Config+'"')) -WindowStyle Hidden -RedirectStandardOutput (Join-Path $logDir ('ptt-'+$logID+'.log')) -RedirectStandardError (Join-Path $logDir ('ptt-'+$logID+'-error.log'))
# Phase 2C-2: the cc launcher starts and stops with the PTT client (owner decision 2026-12-04).
# A second launcher exits at its own lock file, so starting it again is harmless.
$launcher = Join-Path $PSScriptRoot 'cc_launcher.py'
if (Test-Path -LiteralPath $launcher) {
    $launcherDir = Join-Path (Split-Path -Parent $logDir) 'cc-launcher'
    New-Item -ItemType Directory -Force -Path $launcherDir | Out-Null
    Start-Process -FilePath $Python -ArgumentList @(('"'+$launcher+'"'), 'watch', '--config', ('"'+(Join-Path $logDir 'cc-launcher.json')+'"')) -WindowStyle Hidden -RedirectStandardOutput (Join-Path $launcherDir 'launcher-stdout.log') -RedirectStandardError (Join-Path $launcherDir 'launcher-stderr.log')
}
