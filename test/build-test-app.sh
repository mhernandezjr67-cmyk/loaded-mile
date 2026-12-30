#!/usr/bin/env bash
# Builds the test copy: the same code as the real app plus two things that must never ship.
#  1. A test may attach to the window (the real app blocks this on purpose).
#  2. Updates come from this computer, signed with a throwaway key.
# Usage: test/build-test-app.sh OUT.exe [UPDATE_URL PUBLIC_KEY [VERSION]]
set -euo pipefail
cd "$(dirname "$0")/.."
out=$1; url=${2:-}; key=${3:-}; version=${4:-}
work=.testbuild; rm -rf $work; mkdir -p $work
webview=github.com/wailsapp/go-webview2
go mod download $webview
from=$(go list -m -f '{{.Dir}}' $webview)
[[ $from == *\\* ]] && from=$(cygpath -u "$from")
cp -r "$from" $work/webview; chmod -R u+w $work/webview
file=$work/webview/pkg/edge/chromium.go
line='browserArgs := strings.Join(e.AdditionalBrowserArgs, " ")'
[ "$(grep -cF "$line" $file)" = 1 ] || { echo "The window library changed; update test/build-test-app.sh"; exit 1; }
sed -i 's|browserArgs := strings.Join(e.AdditionalBrowserArgs, " ")|browserArgs := strings.Join(append(e.AdditionalBrowserArgs, os.Getenv("LM_TEST_BROWSER_ARGS")), " ")|' $file
cp go.mod $work/test.mod; cp go.sum $work/test.sum
go mod edit -replace "$webview=./$work/webview" $work/test.mod
src=.
if [ -n "$version" ]; then # a pretend newer release, built from a copy
  src=$work/src; mkdir -p $src; cp -r *.go go.mod go.sum updates.json dist internal learning $src/
  cp $work/test.mod $src/test.mod; cp $work/test.sum $src/test.sum; mv $work/webview $src/webview
  (cd $src && go mod edit -replace "$webview=./webview" test.mod)
  sed -i "0,/{\"version\": \"/s//{\"version\": \"$version\", \"date\": \"2027-01-02\", \"notes\": [\"A pretend release for testing.\"]},\n  &/" $src/dist/index.html
  modfile=test.mod
else modfile=$work/test.mod; fi
case $out in /*|?:*) ;; *) out=$PWD/$out ;; esac
(cd $src && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -modfile=$modfile -tags desktop,production -ldflags "-H windowsgui -X main.updateURL=$url -X main.updateKey=$key" -o "$out" .)
rm -rf $work
echo "Built test copy $out"
