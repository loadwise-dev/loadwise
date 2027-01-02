#!/usr/bin/env bash
# Runs the Go tests of one CI shard; arguments go to `go test`. PACKAGES names package folders under engine/, or EXCEPT
# names the ones other shards run and this one takes every other package, so a new package is always tested. RACE=true
# turns the race detector on.
set -euo pipefail
cd "$(dirname "$0")/../../../engine"
# default.pgo next to the engine's main package would compile every package it links a second time.
export GOFLAGS='-mod=readonly -pgo=off'

if [[ -n "${PACKAGES:-}" ]]; then
  packages=$(printf './%s ' $PACKAGES)
else
  others=$(printf '%s\n' $EXCEPT | sed "s|^|$(go list -m)/|")
  packages=$(go list ./... | grep -vxF "$others")
fi

# Compiled first, so a job whose tests fail can still keep a complete set of compiled packages for the next run.
# shellcheck disable=SC2086 # A list of packages, here and below.
go build ${RACE:+-race} $packages
echo 'compiled=true' >> "$GITHUB_OUTPUT"

# -count=1: restored packages can come with test results, and every run must really run its tests. go vet has its own
# job, and tests linked without debug information build in about half the time.
# shellcheck disable=SC2086
go test ${RACE:+-race} -vet=off -count=1 -ldflags=-w "$@" $packages
