#!/usr/bin/env bash
# Builds "Loaded Mile Demo.exe" and its zip for 64-bit Windows. Needs Go; works on Linux, macOS or Git Bash.
set -euo pipefail
cd "$(dirname "$0")"
version=$(go run ./tools/release version)
go run github.com/tc-hib/go-winres@v0.3.3 make --arch amd64 --file-version "$version.0" --product-version "$version.0"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -tags desktop,production -ldflags "-s -w -H windowsgui" -o "Loaded Mile Demo.exe" .
go run ./tools/release zip -exe "Loaded Mile Demo.exe" -out Loaded-Mile-Demo.zip
echo "Built version $version"
ls -l "Loaded Mile Demo.exe" Loaded-Mile-Demo.zip
