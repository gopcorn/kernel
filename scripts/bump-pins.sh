#!/usr/bin/env bash
# bump-pins.sh: raise the pins of cmd/kernel and cmd/kernelctl to the newest
# released version of each library module, then tidy and vet them.
#
# These two programs are built from released versions only (so that
# `go install github.com/gopcorn/kernel/cmd/kernel@latest` works). A change to
# the library modules cannot be built into them until it is released, so after
# each release this script makes the one change that is left. The workflow
# .github/workflows/bump-pins.yml runs it and opens a pull request.
#
# Usage: scripts/bump-pins.sh [--check]
#   --check   change nothing; exit 1 when a pin is behind
# It reads the released versions from the git tags (run `git fetch --tags` first).
set -euo pipefail
cd "$(dirname "$0")/.."

check=0
if [ "${1:-}" = "--check" ]; then check=1; fi

base=github.com/gopcorn/kernel
libs=(sdk proto kernel adapters client conformance)
programs=(cmd/kernel cmd/kernelctl)

# newest released version of a module, from its tags, or empty
latest() {
  git tag --list "$1/v*" | sed "s#^$1/##" | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | sort -V | tail -1
}

behind=0
for p in "${programs[@]}"; do
  for m in "${libs[@]}"; do
    cur=$(grep -oE "$base/$m v[^ ]+" "$p/go.mod" | head -1 | cut -d' ' -f2 || true)
    [ -n "$cur" ] || continue
    new=$(latest "$m")
    [ -n "$new" ] || continue
    if [ "$cur" != "$new" ] && [ "$(printf '%s\n%s\n' "$cur" "$new" | sort -V | tail -1)" = "$new" ]; then
      behind=1
      echo "$p: $m $cur -> $new"
      if [ "$check" = 0 ]; then
        (cd "$p" && GOWORK=off go get "$base/$m@$new")
      fi
    fi
  done
done

if [ "$check" = 1 ]; then exit "$behind"; fi
if [ "$behind" = 0 ]; then echo "all pins are current"; exit 0; fi

for p in "${programs[@]}"; do
  (cd "$p" && GOWORK=off go mod tidy && GOWORK=off go vet ./...)
done
