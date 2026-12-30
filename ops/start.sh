#!/bin/sh
# Starts everything on this computer for testing. Needs Go and PostgreSQL.
cd "$(dirname "$0")" && exec go run . up "$@"
