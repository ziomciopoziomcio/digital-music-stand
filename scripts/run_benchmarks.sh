#!/usr/bin/env bash
set -uo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

RESULTS_DIR="$ROOT_DIR/test_results"
mkdir -p "$RESULTS_DIR" "$RESULTS_DIR/charts"
export DMS_EXPORT_DIR="$RESULTS_DIR"

PYTHON_BIN="${PYTHON_BIN:-}"
if [[ -z "$PYTHON_BIN" ]]; then
  if [[ -x "$ROOT_DIR/.venv/bin/python" ]]; then
    PYTHON_BIN="$ROOT_DIR/.venv/bin/python"
  elif command -v python3 >/dev/null 2>&1; then
    PYTHON_BIN="python3"
  else
    PYTHON_BIN="python"
  fi
fi

RACE_FLAG="-race"
ARCH="$(uname -m)"
if [[ "$ARCH" == "armv7l" || "$ARCH" == "armhf" ]]; then
  RACE_FLAG=""
fi

echo "==> Running Go unit & integration tests ($RACE_FLAG -count=1)..."
GO_TEST_LOG="$RESULTS_DIR/go_test.log"
set +e
go test -v $RACE_FLAG -count=1 \
  ./contracts/... \
  ./server/... \
  ./client/... \
  ./mobile/... | tee "$GO_TEST_LOG"
GO_TEST_EXIT=${PIPESTATUS[0]}

echo "==> Running CSV-exporting latency & DSP evaluation tests..."
go test -v -run "TestLiveSyncLatencyScaling|TestP2PLiveSyncLatencyScaling|TestPDFRasterizationLatency|TestDetectPitch_FrequencyAccuracyAndCents|TestMetronomeAudio_TimeSignatureAndJitter|TestGazeStateMachine_ZonesDwellMidasTouchCooldownAndLock" \
  ./server/internal/services/... \
  ./client/remote/... \
  ./client/pdf/... \
  ./client/audio/... \
  ./client/ui/... | tee "$RESULTS_DIR/eval_tests.log"
EVAL_EXIT=${PIPESTATUS[0]}

echo "==> Merging livesync_cloud_latency.csv + livesync_p2p_latency.csv..."
"$PYTHON_BIN" - <<'PY'
import csv, os
res = os.environ["DMS_EXPORT_DIR"]
merged = os.path.join(res, "livesync_latency.csv")
rows = []
header = None
for fname in ("livesync_cloud_latency.csv", "livesync_p2p_latency.csv"):
    p = os.path.join(res, fname)
    if os.path.exists(p):
        with open(p, newline="", encoding="utf-8") as f:
            r = list(csv.reader(f))
            if r:
                if header is None:
                    header = r[0]
                rows.extend(r[1:])
if header:
    with open(merged, "w", newline="", encoding="utf-8") as f:
        w = csv.writer(f)
        w.writerow(header)
        w.writerows(rows)
PY

echo "==> Running Go benchmarks (-benchmem)..."
go test -bench "BenchmarkLiveSyncBroadcast|BenchmarkP2PBroadcastLocal|BenchmarkPDF_|BenchmarkDetectPitch|BenchmarkMetronomeRenderFrames" \
  -benchmem -run "^$" \
  ./server/internal/services/... \
  ./client/remote/... \
  ./client/pdf/... \
  ./client/audio/... | tee "$RESULTS_DIR/go_bench.txt"
BENCH_EXIT=${PIPESTATUS[0]}

echo "==> Running Python eye-tracking verification & synthetic benchmark..."
"$PYTHON_BIN" "$ROOT_DIR/client/eyetrack/test_tracker.py" --benchmark-synthetic --frames 100 --export-dir "$RESULTS_DIR" | tee "$RESULTS_DIR/eyetrack_py.log"
PY_EXIT=${PIPESTATUS[0]}

echo "==> Generating 300 DPI PNG/PDF charts..."
"$PYTHON_BIN" "$ROOT_DIR/scripts/plot_results.py" --results-dir "$RESULTS_DIR" --charts-dir "$RESULTS_DIR/charts"
PLOT_EXIT=$?
set -e

echo "==> Building test_results/summary.json..."
GO_TEST_EXIT="$GO_TEST_EXIT" EVAL_EXIT="$EVAL_EXIT" BENCH_EXIT="$BENCH_EXIT" PY_EXIT="$PY_EXIT" PLOT_EXIT="$PLOT_EXIT" \
"$PYTHON_BIN" - <<'PY'
import csv, json, os, platform
res = os.environ["DMS_EXPORT_DIR"]

def load_csv(name):
    p = os.path.join(res, name)
    if not os.path.exists(p):
        return []
    with open(p, newline="", encoding="utf-8") as f:
        return list(csv.DictReader(f))

summary = {
    "platform": {
        "system": platform.system(),
        "machine": platform.machine(),
        "python": platform.python_version(),
    },
    "go_test_exit_code": int(os.environ["GO_TEST_EXIT"]),
    "eval_tests_exit_code": int(os.environ["EVAL_EXIT"]),
    "go_bench_exit_code": int(os.environ["BENCH_EXIT"]),
    "eyetrack_py_exit_code": int(os.environ["PY_EXIT"]),
    "plot_exit_code": int(os.environ["PLOT_EXIT"]),
    "livesync_latency": load_csv("livesync_latency.csv"),
    "pdf_latency_summary": load_csv("pdf_latency_summary.csv"),
    "tuner_accuracy": load_csv("tuner_accuracy.csv"),
    "metronome_timing": load_csv("metronome_timing.csv"),
    "eyetrack_fps": load_csv("eyetrack_fps.csv"),
}
with open(os.path.join(res, "summary.json"), "w", encoding="utf-8") as f:
    json.dump(summary, f, indent=2)
PY

echo "Done. Results saved to $RESULTS_DIR (go_test=$GO_TEST_EXIT eval=$EVAL_EXIT bench=$BENCH_EXIT py=$PY_EXIT plot=$PLOT_EXIT)"
if [[ "$GO_TEST_EXIT" -ne 0 || "$EVAL_EXIT" -ne 0 || "$BENCH_EXIT" -ne 0 || "$PY_EXIT" -ne 0 || "$PLOT_EXIT" -ne 0 ]]; then
  exit 1
fi
