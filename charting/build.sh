#!/usr/bin/env bash
# Builds the tablet's copy of the chart rules, then the server with the app
# inside it. Needs only Go. Works on Linux, macOS or Git Bash.
set -euo pipefail
cd "$(dirname "$0")"
GOOS=js GOARCH=wasm go build -trimpath -ldflags "-s -w" -o web/chart.wasm ./wasm
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" web/wasm_exec.js
chmod u+w web/wasm_exec.js
OUT=charting; [ "$(go env GOOS)" = windows ] && OUT=charting.exe
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$OUT" .
echo "Built $OUT. Start it with: ./$OUT -sample-charts"
