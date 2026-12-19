#!/usr/bin/env bash
# verify-pins.sh: check that each library module builds with the RELEASED versions
# of the other modules, which is what a user of the module gets.
#
# The local go.work file hides a wrong pin: code that uses a new function of sdk
# builds on your machine, but fails for a user when go.mod still asks for an older
# sdk. This script turns the workspace off (GOWORK=off) and runs go vet in each
# library module. CI runs the same check as the "released" job.
#
# Usage: scripts/verify-pins.sh [--test] [module...]
#   --test   run the tests too, with -race (slower)
# With no module, it checks all of them. cmd/kernel and cmd/kernelctl are not
# here: they need the newest release of the library modules, which does not
# exist until a pull request is merged (see scripts/bump-pins.sh).
set -euo pipefail
cd "$(dirname "$0")/.."

test_too=0
if [ "${1:-}" = "--test" ]; then test_too=1; shift; fi
mods=("$@")
if [ ${#mods[@]} -eq 0 ]; then mods=(sdk proto kernel adapters client conformance); fi

fail=0
for m in "${mods[@]}"; do
  echo "== $m"
  if ! (cd "$m" && GOWORK=off go vet ./...); then
    echo "!! $m does not build with the released versions of the other modules." >&2
    echo "   Raise the version of the module that it needs in $m/go.mod (go get <module>@<released version>)." >&2
    fail=1
    continue
  fi
  if [ "$test_too" = 1 ]; then
    (cd "$m" && GOWORK=off go test -race ./...) || fail=1
  fi
done
exit $fail
