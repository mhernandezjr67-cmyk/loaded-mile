#!/usr/bin/env bash
# Downloads the public NEMSIS files at one exact version and checks that they
# are the files this app was built against. They are not copied into this repo.
set -euo pipefail
cd "$(dirname "$0")"
TAG=3.5.1.251001CP2
COMMIT=07359345ee018fc18226117c56b281c3aaab9f48
DEST=${1:-nemsis-files}
if [ ! -d "$DEST/.git" ]; then
  git clone --quiet --depth 1 --branch "$TAG" https://git.nemsis.org/scm/nep/nemsis_public.git "$DEST"
fi
GOT=$(git -C "$DEST" rev-parse HEAD)
if [ "$GOT" != "$COMMIT" ]; then
  echo "NEMSIS files are at $GOT, expected $COMMIT. Nothing was checked." >&2
  exit 1
fi
if [ -n "$(git -C "$DEST" status --porcelain)" ]; then
  echo "The NEMSIS files in $DEST were edited. Delete the folder and run this again." >&2
  exit 1
fi
echo "NEMSIS $TAG ready in $DEST"
