# Runs accounting, artist and central together for local development on Windows.
#
# Mirrors scripts/dev.sh. Ports are fixed:
#   12000 central (and the fan app)   12001 artist   12002 accounting
[CmdletBinding()]
param(
    [switch]$SkipBuild
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

# A local .env (gitignored) wins over the defaults below.
$envFile = Join-Path $root ".env"
if (Test-Path $envFile) {
    foreach ($raw in Get-Content $envFile) {
        $line = $raw.Trim()
        if (-not $line -or $line.StartsWith("#") -or -not $line.Contains("=")) { continue }
        $i = $line.IndexOf("=")
        $name = $line.Substring(0, $i).Trim()
        $value = $line.Substring($i + 1).Trim().Trim('"').Trim("'")
        Set-Item -Path "Env:$name" -Value $value
    }
}

if (-not $env:ACCOUNTING_URL) { $env:ACCOUNTING_URL = "http://127.0.0.1:12002" }
if (-not $env:ACCOUNTING_SECRET) { $env:ACCOUNTING_SECRET = "dev-secret-artist-1" }
if (-not $env:ARTIST_PUBLIC_URL) { $env:ARTIST_PUBLIC_URL = "http://127.0.0.1:12001" }
if (-not $env:ARTIST_NODE_ID) { $env:ARTIST_NODE_ID = "artist-1" }
if (-not $env:ARTIST_NODE_NAME) { $env:ARTIST_NODE_NAME = "Artist One" }
if (-not $env:ARTIST_SYNC_URL) { $env:ARTIST_SYNC_URL = "http://127.0.0.1:12001" }
if (-not $env:SYNC_SECRET) { $env:SYNC_SECRET = "dev-sync-secret" }
if (-not $env:TOKEN_PRICE_MICROS) { $env:TOKEN_PRICE_MICROS = "30000" }
if (-not $env:ARTIST_SHARE_BPS) { $env:ARTIST_SHARE_BPS = "7000" }
# Clear both to work on an open dashboard.
if ($null -eq $env:DASHBOARD_USER) { $env:DASHBOARD_USER = "artist" }
if ($null -eq $env:DASHBOARD_PASSWORD) { $env:DASHBOARD_PASSWORD = "dev-dashboard" }

$goDirs = @("C:\Program Files\Go\bin")
if ($env:LOCALAPPDATA) { $goDirs += (Join-Path $env:LOCALAPPDATA "go\bin") }
if ($env:USERPROFILE) { $goDirs += (Join-Path $env:USERPROFILE "go\bin") }
foreach ($dir in $goDirs) {
    if ((Test-Path $dir) -and ($env:Path -notlike "*$dir*")) { $env:Path = "$dir;$env:Path" }
}
if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    Write-Host "[dev] go is not installed: https://go.dev/dl/" -ForegroundColor Red
    exit 1
}

$bin = Join-Path $root ".bin"
New-Item -ItemType Directory -Force -Path $bin, (Join-Path $root "data") | Out-Null

if (-not $SkipBuild) {
    $targets = @(
        @{ name = "accounting"; pkg = "./cmd/accounting" },
        @{ name = "artist"; pkg = "./cmd/artist" },
        @{ name = "central"; pkg = "./cmd/central" }
    )
    foreach ($t in $targets) {
        $out = Join-Path $bin ($t.name + ".exe")
        Write-Host "[dev] building $($t.name)"
        & go build -o $out $t.pkg
        if ($LASTEXITCODE -ne 0) {
            Write-Host "[dev] build failed for $($t.name)" -ForegroundColor Red
            exit 1
        }
    }
}

foreach ($app in @("web\fan", "web\dashboard")) {
    $appDir = Join-Path $root $app
    $index = Join-Path $appDir "dist\index.html"
    if (-not (Test-Path (Join-Path $appDir "node_modules"))) {
        Write-Host "[dev] $app has no node_modules: (cd $app; npm install)" -ForegroundColor Yellow
        continue
    }
    $needsBuild = -not (Test-Path $index)
    if (-not $needsBuild) {
        $built = (Get-Item $index).LastWriteTime
        $newer = Get-ChildItem (Join-Path $appDir "src") -Recurse -File |
            Where-Object { $_.LastWriteTime -gt $built } |
            Select-Object -First 1
        if ($newer) { $needsBuild = $true }
    }
    if ($needsBuild) {
        Write-Host "[dev] building $app"
        Push-Location $appDir
        & npm run build
        $code = $LASTEXITCODE
        Pop-Location
        if ($code -ne 0) { Write-Host "[dev] build failed for $app" -ForegroundColor Red }
    }
}

$ffmpeg = Join-Path $root "tools\bin\ffmpeg.exe"
if (Test-Path $ffmpeg) { $env:FFMPEG = $ffmpeg }

$procs = @()
try {
    $env:PORT = "12002"
    $env:DB_PATH = "data/accounting/ledger.db"
    $env:BOOTSTRAP_SERVER_ID = $env:ARTIST_NODE_ID
    $env:BOOTSTRAP_SERVER_SECRET = $env:ACCOUNTING_SECRET
    $procs += Start-Process -FilePath (Join-Path $bin "accounting.exe") -NoNewWindow -PassThru -WorkingDirectory $root

    $env:PORT = "12001"
    $env:DB_PATH = "data/artist/artist.db"
    $env:DATA_DIR = "data/artist"
    $env:NODE_ID = $env:ARTIST_NODE_ID
    $env:NODE_NAME = $env:ARTIST_NODE_NAME
    $env:PUBLIC_URL = $env:ARTIST_PUBLIC_URL
    $procs += Start-Process -FilePath (Join-Path $bin "artist.exe") -NoNewWindow -PassThru -WorkingDirectory $root

    $env:PORT = "12000"
    $env:DB_PATH = "data/central/central.db"
    $env:WEB_ROOT = "web/fan/dist"
    $procs += Start-Process -FilePath (Join-Path $bin "central.exe") -NoNewWindow -PassThru -WorkingDirectory $root

    Write-Host ""
    Write-Host "[dev] central  http://127.0.0.1:12000  (fan app)" -ForegroundColor Green
    Write-Host "[dev] artist   http://127.0.0.1:12001  (dashboard at /dashboard/)" -ForegroundColor Green
    Write-Host "[dev] accounting on :12002, keep it private" -ForegroundColor Green
    Write-Host "[dev] Ctrl-C stops all three." -ForegroundColor Green
    Write-Host ""

    while ($true) {
        Start-Sleep -Milliseconds 500
        $dead = @($procs | Where-Object { $_.HasExited })
        if ($dead.Count -gt 0) {
            Write-Host "[dev] a service exited, stopping the rest" -ForegroundColor Yellow
            break
        }
    }
}
finally {
    foreach ($p in $procs) {
        if (-not $p.HasExited) {
            try { Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue } catch { }
        }
    }
}
