#!/usr/bin/env bash
# Looks for known vulnerabilities in the Go code, its libraries and Go itself that this code can reach.
# A finding in the standard library means the local golang:1.27 image is old: `docker pull golang:1.27`.
# The version of govulncheck is pinned; its database is always the current one.
set -uo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
source "$ROOT/scripts/_run.sh"

mkdir -p "$ROOT/.dev/gocache" "$ROOT/.dev/gomodcache"

run_logged vuln docker run --rm \
  --user "$(id -u):$(id -g)" \
  -e GOFLAGS=-buildvcs=false \
  -e GOCACHE=/cache/go-build \
  -e GOMODCACHE=/cache/gomod \
  -v "$ROOT":/src -w /src \
  -v "$ROOT/.dev/gocache":/cache/go-build \
  -v "$ROOT/.dev/gomodcache":/cache/gomod \
  golang:1.27 \
  go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
exit $?
