#!/usr/bin/env bash
# Builds NuvuVR-PC-Helper.exe (Windows, 64-bit) from Linux/macOS/Windows with Go 1.22+.
set -euo pipefail
cd "$(dirname "$0")"
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-H windowsgui -s -w" -o NuvuVR-PC-Helper.exe .
