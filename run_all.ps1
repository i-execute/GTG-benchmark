$ErrorActionPreference = 'Stop'
$base = $PSScriptRoot
$goDir = $base
$rsDir = Join-Path $base 'drivers\rust'
$pyDir = Join-Path $base 'drivers\pyenv'

$binDir = Join-Path $base 'bin'
New-Item -ItemType Directory -Force $binDir | Out-Null
$mockExe = Join-Path $binDir 'mockserver.exe'
$gtgExe  = Join-Path $binDir 'bench-mtproto.exe'
$botExe  = Join-Path $binDir 'bench-botapi.exe'
$rsExe   = Join-Path $rsDir 'target\release\rsbench.exe'
$pyExe   = Join-Path $pyDir '.venv\Scripts\python.exe'
$aioPy   = Join-Path $base 'drivers\aiogram\bench.py'
$kuriPy  = Join-Path $base 'drivers\kurigram\bench.py'

Write-Host "=== Building Go benchmarks (windows/amd64) ==="
Push-Location $goDir
$env:CGO_ENABLED = '0'; $env:GOOS = 'windows'; $env:GOARCH = 'amd64'
go build -o $mockExe ./stand/mockserver
if ($LASTEXITCODE -ne 0) { throw "go build mockserver failed" }
go build -o $binDir ./drivers/gtg/cmd/...
if ($LASTEXITCODE -ne 0) { throw "go build gtgbench failed" }
Remove-Item Env:CGO_ENABLED, Env:GOOS, Env:GOARCH -ErrorAction SilentlyContinue
Pop-Location

Write-Host "=== Building Rust benchmarks (--release) ==="
Push-Location $rsDir
cargo build --release
if ($LASTEXITCODE -ne 0) { throw "cargo build --release failed" }
Pop-Location

if (-not (Test-Path $pyExe)) {
    Write-Host "=== Preparing Python venv ==="
    if (Get-Command uv -ErrorAction SilentlyContinue) {
        uv venv (Join-Path $pyDir '.venv') --python 3.12
        uv pip install --python $pyExe -r (Join-Path $base 'drivers\pyenv\requirements.txt')
    } else {
        python -m venv (Join-Path $pyDir '.venv')
        & $pyExe -m pip install -r (Join-Path $base 'drivers\pyenv\requirements.txt')
    }
}

$cpu = (Get-CimInstance Win32_Processor | Select-Object -First 1).Name.Trim()
$ramGB = [math]::Round((Get-CimInstance Win32_ComputerSystem).TotalPhysicalMemory / 1GB, 1)
Write-Host "HOST: $cpu | RAM: $ramGB GiB"

$psi = New-Object System.Diagnostics.ProcessStartInfo
$psi.FileName = $mockExe
$psi.Arguments = '-addr 127.0.0.1:0'
$psi.UseShellExecute = $false
$psi.RedirectStandardOutput = $true
$psi.RedirectStandardError = $true
$psi.CreateNoWindow = $true
$srv = New-Object System.Diagnostics.Process
$srv.StartInfo = $psi
[void]$srv.Start()

$readyLine = $srv.StandardOutput.ReadLine()
if (-not $readyLine -or -not $readyLine.StartsWith('READY ')) {
    $srv.Kill()
    throw "mockserver failed to start: $readyLine"
}
$url = $readyLine.Substring(6).Trim()
Write-Host "MOCK SERVER: $url"

function Measure-ColdStart([string]$exe, [string[]]$argList, [int]$runs = 5) {
    $times = @()
    $inner = @()
    for ($i = 0; $i -lt $runs; $i++) {
        $sw = [System.Diagnostics.Stopwatch]::StartNew()
        $out = & $exe @argList 2>&1
        $sw.Stop()
        if ($LASTEXITCODE -ne 0) { throw "cold start failed for $exe : $out" }
        $times += $sw.Elapsed.TotalMilliseconds
        try {
            $j = ($out | Out-String) | ConvertFrom-Json
            $inner += [double]$j.cold_getme_ms
        } catch {}
    }
    $sorted = $times | Sort-Object
    $innerSorted = $inner | Sort-Object
    return @{
        process_wall_median_ms  = [math]::Round($sorted[[int]($runs/2)], 2)
        process_wall_min_ms     = [math]::Round($sorted[0], 2)
        in_proc_getme_median_ms = if ($innerSorted.Count -gt 0) { [math]::Round($innerSorted[[int]($innerSorted.Count/2)], 2) } else { 0 }
    }
}

try {
    Write-Host "`n=== COLD START (median of 5 process launches, 1x getMe) ==="
    $coldGtg = Measure-ColdStart $gtgExe @('-mode', 'cold', '-url', $url) 5
    Write-Host "GTG cold:      $($coldGtg | ConvertTo-Json -Compress)"
    $coldRs  = Measure-ColdStart $rsExe  @('--mode', 'cold', '--url', $url) 5
    Write-Host "teloxide cold: $($coldRs | ConvertTo-Json -Compress)"
    $coldAio = Measure-ColdStart $pyExe  @($aioPy, '--mode', 'cold', '--url', $url) 5
    Write-Host "aiogram cold:  $($coldAio | ConvertTo-Json -Compress)"

    Write-Host "`n=== TRACK A: BOT API (GTG) ==="
    $gtgBotRaw = (& $gtgExe -mode botapi -url $url) | Out-String
    if ($LASTEXITCODE -ne 0) { throw "GTG botapi failed" }
    Write-Host $gtgBotRaw
    $gtgTypedRaw = (& $gtgExe -mode botapi-typed -url $url) | Out-String
    if ($LASTEXITCODE -ne 0) { throw "GTG typed Bot API failed" }
    Write-Host $gtgTypedRaw

    Write-Host "`n=== TRACK A: BOT API (Rust teloxide) ==="
    $rsBotRaw = (& $rsExe --mode botapi --url $url) | Out-String
    if ($LASTEXITCODE -ne 0) { throw "Rust botapi failed" }
    Write-Host $rsBotRaw

    Write-Host "`n=== TRACK A: BOT API (Python aiogram) ==="
    $aioBotRaw = (& $pyExe $aioPy --mode botapi --url $url) | Out-String
    if ($LASTEXITCODE -ne 0) { throw "aiogram botapi failed" }
    Write-Host $aioBotRaw
} finally {
    if (-not $srv.HasExited) { $srv.Kill() }
}

Write-Host "`n=== TRACK B: MTPROTO 2.0 + TL (GTG) ==="
$gtgMtRaw = (& $gtgExe -mode mtproto) | Out-String
if ($LASTEXITCODE -ne 0) { throw "GTG mtproto failed" }
Write-Host $gtgMtRaw
$gtgReuseRaw = (& $gtgExe -mode mtproto-reuse) | Out-String
if ($LASTEXITCODE -ne 0) { throw "GTG mtproto-reuse failed" }
Write-Host $gtgReuseRaw

Write-Host "`n=== TRACK B: MTPROTO 2.0 + TL (Rust grammers) ==="
$rsMtRaw = (& $rsExe --mode mtproto) | Out-String
if ($LASTEXITCODE -ne 0) { throw "Rust mtproto failed" }
Write-Host $rsMtRaw

Write-Host "`n=== TRACK B: MTPROTO 2.0 + TL (Python kurigram + tgcrypto) ==="
$kuriMtRaw = (& $pyExe $kuriPy) | Out-String
if ($LASTEXITCODE -ne 0) { throw "kurigram mtproto failed" }
Write-Host $kuriMtRaw

$all = @{
    host = @{ cpu = $cpu; ram_gb = $ramGB }
    cold = @{ gtg = $coldGtg; teloxide = $coldRs; aiogram = $coldAio }
    botapi = @{
        gtg_typed = ($gtgTypedRaw | ConvertFrom-Json)
        gtg      = ($gtgBotRaw | ConvertFrom-Json)
        teloxide = ($rsBotRaw  | ConvertFrom-Json)
        aiogram  = ($aioBotRaw | ConvertFrom-Json)
    }
    mtproto = @{
        gtg_reuse = ($gtgReuseRaw | ConvertFrom-Json)
        gtg      = ($gtgMtRaw  | ConvertFrom-Json)
        grammers = ($rsMtRaw   | ConvertFrom-Json)
        kurigram = ($kuriMtRaw | ConvertFrom-Json)
    }
}
$all | ConvertTo-Json -Depth 10 | Set-Content (Join-Path $base 'results.json') -Encoding UTF8
Write-Host "Saved $(Join-Path $base 'results.json')"
