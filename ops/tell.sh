#!/usr/bin/env bash
# Runs a command. If it fails on GitHub, its last lines are shown beside the
# commit, so nobody has to open the log. Use: tell.sh "What this is" command...
title="$1"; shift
out="$(mktemp)"
"$@" 2>&1 | tee "$out"
code=${PIPESTATUS[0]}
if [ "$code" -ne 0 ] && [ -n "$GITHUB_ACTIONS" ]; then
  said="$(tail -n 40 "$out" | tr -d '\r' | sed 's/%/%25/g' | awk '{printf "%s%%0A", $0}')"
  echo "::error title=$title::$said"
fi
rm -f "$out"
exit "$code"
