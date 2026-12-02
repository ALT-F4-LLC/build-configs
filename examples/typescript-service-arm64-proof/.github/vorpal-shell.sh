#!/usr/bin/env bash
set -euo pipefail

exec "$(vorpal build --path typescript-service-arm64-proof-shell)/bin/activate" bash -e "$1"
