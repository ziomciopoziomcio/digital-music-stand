param(
    [switch]$SkipRaceTests
)

$ErrorActionPreference = "Continue"

$RootDir = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
Set-Location $RootDir

if (-not (Get-Command gcc -ErrorAction SilentlyContinue)) {
    if (Test-Path "C:\msys64\ucrt64\bin\gcc.exe") {
        $env:PATH = "C:\msys64\ucrt64\bin;" + $env:PATH
    }
}

$PythonBin = $null
if (Test-Path "$RootDir\.venv\Scripts\python.exe") {
    $PythonBin = "$RootDir\.venv\Scripts\python.exe"
} elseif (Get-Command python -ErrorAction SilentlyContinue) {
    $PythonBin = "python"
} else {
    throw "Python interpreter not found"
}

$ResultsDir = Join-Path $RootDir "test_results"
$ChartsDir = Join-Path $ResultsDir "charts"
New-Item -ItemType Directory -Force -Path $ResultsDir | Out-Null
New-Item -ItemType Directory -Force -Path $ChartsDir | Out-Null
$env:DMS_EXPORT_DIR = $ResultsDir

$packages = @(
    "./server/internal/auth/...",
    "./server/internal/admin/...",
    "./server/internal/services/...",
    "./client/profiles/...",
    "./client/localdb/...",
    "./client/network/...",
    "./client/remote/...",
    "./client/pdf/...",
    "./client/audio/...",
    "./client/plugins/...",
    "./client/webserver/...",
    "./client/eyetrack/...",
    "./client/ui/...",
    "./client/system/...",
    "./mobile/..."
)

$goTestExit = 0
if (-not $SkipRaceTests) {
    Write-Host "==> Running full Go test suite with -race..."
    $goTestOut = & go test -v -race @packages 2>&1
    $goTestExit = $LASTEXITCODE
    $goTestOut | Out-File -FilePath (Join-Path $ResultsDir "go_test.log") -Encoding utf8
}

Write-Host "==> Running CSV-exporting latency & DSP evaluation tests..."
$evalPackages = @(
    "./server/internal/services/...",
    "./client/remote/...",
    "./client/pdf/...",
    "./client/audio/...",
    "./client/ui/..."
)
$evalOut = & go test -v -run "TestLiveSyncLatencyScaling|TestP2PLiveSyncLatencyScaling|TestPDFRasterizationLatency|TestDetectPitch_FrequencyAccuracyAndCents|TestMetronomeAudio_TimeSignatureAndJitter|TestGazeStateMachine_ZonesDwellMidasTouchCooldownAndLock" @evalPackages 2>&1
$evalExit = $LASTEXITCODE
$evalOut | Out-File -FilePath (Join-Path $ResultsDir "eval_tests.log") -Encoding utf8

Write-Host "==> Merging livesync_cloud_latency.csv and livesync_p2p_latency.csv..."
& $PythonBin -c @"
import csv, os
res = os.environ['DMS_EXPORT_DIR']
merged = os.path.join(res, 'livesync_latency.csv')
rows, header = [], None
for fname in ('livesync_cloud_latency.csv', 'livesync_p2p_latency.csv'):
    p = os.path.join(res, fname)
    if os.path.exists(p):
        with open(p, newline='', encoding='utf-8') as f:
            r = list(csv.reader(f))
            if r:
                if header is None:
                    header = r[0]
                rows.extend(r[1:])
if header:
    with open(merged, 'w', newline='', encoding='utf-8') as f:
        w = csv.writer(f)
        w.writerow(header)
        w.writerows(rows)
"@

Write-Host "==> Running Go benchmarks (-benchmem)..."
$benchPackages = @(
    "./server/internal/services/...",
    "./client/remote/...",
    "./client/pdf/...",
    "./client/audio/..."
)
$benchOut = & go test -bench "BenchmarkLiveSyncBroadcast|BenchmarkP2PBroadcastLocal|BenchmarkPDF_|BenchmarkDetectPitch|BenchmarkMetronomeRenderFrames" -benchmem -run "^$" @benchPackages 2>&1
$benchExit = $LASTEXITCODE
$benchOut | Out-File -FilePath (Join-Path $ResultsDir "go_bench.txt") -Encoding utf8

Write-Host "==> Running Python eye-tracking tests & synthetic benchmark..."
$pyOut = & $PythonBin "$RootDir\client\eyetrack\test_tracker.py" --benchmark-synthetic --frames 100 --export-dir $ResultsDir 2>&1
$pyExit = $LASTEXITCODE
$pyOut | Out-File -FilePath (Join-Path $ResultsDir "eyetrack_py.log") -Encoding utf8

Write-Host "==> Writing summary.json..."
& $PythonBin -c @"
import csv, json, os, platform
res = os.environ['DMS_EXPORT_DIR']
def load_csv(name):
    p = os.path.join(res, name)
    if not os.path.exists(p):
        return []
    with open(p, newline='', encoding='utf-8') as f:
        return list(csv.DictReader(f))
summary = {
    'platform': {
        'system': platform.system(),
        'machine': platform.machine(),
        'python': platform.python_version(),
    },
    'go_test_exit_code': int('$goTestExit'),
    'eval_tests_exit_code': int('$evalExit'),
    'go_bench_exit_code': int('$benchExit'),
    'eyetrack_py_exit_code': int('$pyExit'),
    'livesync_latency': load_csv('livesync_latency.csv'),
    'pdf_latency_summary': load_csv('pdf_latency_summary.csv'),
    'tuner_accuracy': load_csv('tuner_accuracy.csv'),
    'metronome_timing': load_csv('metronome_timing.csv'),
    'eyetrack_fps': load_csv('eyetrack_fps.csv'),
}
with open(os.path.join(res, 'summary.json'), 'w', encoding='utf-8') as f:
    json.dump(summary, f, indent=2)
"@

Write-Host "==> Generating 300 DPI PNG/PDF charts..."
& $PythonBin "$RootDir\scripts\plot_results.py" --results-dir $ResultsDir --charts-dir $ChartsDir
$plotExit = $LASTEXITCODE

Write-Host "Completed. Results in $ResultsDir (go_test=$goTestExit eval=$evalExit bench=$benchExit py=$pyExit plot=$plotExit)"
