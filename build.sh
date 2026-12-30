#!/usr/bin/env bash
# Builds "Loaded Mile Demo.exe" and its zip for 64-bit Windows. Needs Go and Python 3; works on Linux, macOS or Git Bash.
set -euo pipefail
cd "$(dirname "$0")"
go run github.com/tc-hib/go-winres@v0.3.3 make --arch amd64
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -tags desktop,production -ldflags "-s -w -H windowsgui" -o "Loaded Mile Demo.exe" .
python3 -c 'import zipfile; z=zipfile.ZipFile("Loaded-Mile-Demo.zip","w",zipfile.ZIP_DEFLATED,compresslevel=9); z.write("Loaded Mile Demo.exe"); z.close()'
ls -l "Loaded Mile Demo.exe" Loaded-Mile-Demo.zip
