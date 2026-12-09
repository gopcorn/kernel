#!/usr/bin/env bash
# apicheck.sh: compare the exported API of sdk, client and kernel with their
# newest released version, and fail on an incompatible change.
#
#   scripts/apicheck.sh                 # all three
#   scripts/apicheck.sh sdk             # one module
#   ALLOW_BREAKING=1 scripts/apicheck.sh   # print the changes, never fail (a pull request with the "breaking" label)
#
# Needs apidiff: go install golang.org/x/exp/cmd/apidiff@latest
# Run it in a workspace (make init), so that the modules build against each other.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"
modules=("$@"); [ ${#modules[@]} -gt 0 ] || modules=(sdk client kernel)
work="$(mktemp -d)"; trap 'rm -rf "$work"' EXIT
status=0
for m in "${modules[@]}"; do
  tag="$(git tag --list "$m/v*" --sort=-v:refname | head -1)"
  if [ -z "$tag" ]; then echo "$m: no released version to compare with"; continue; fi
  mkdir -p "$work/$m"
  git archive "$tag" "$m" | tar -x -C "$work/$m"
  # The old API, built on its own with the versions it requires.
  (cd "$work/$m/$m" && GOWORK=off apidiff -m -w "$work/$m.api" ./... >/dev/null)
  out="$(cd "$m" && apidiff -m "$work/$m.api" ./... 2>&1 || true)"
  if grep -q "^Incompatible changes" <<<"$out"; then
    echo "== $m: incompatible changes since $tag"
    echo "$out"
    status=1
  elif [ -n "$out" ]; then
    echo "== $m: compatible changes since $tag"
    echo "$out"
  else
    echo "== $m: no API change since $tag"
  fi
done
if [ "$status" -ne 0 ] && [ "${ALLOW_BREAKING:-}" = 1 ]; then
  echo "Incompatible changes are allowed for this run (ALLOW_BREAKING=1)."
  status=0
fi
exit "$status"
