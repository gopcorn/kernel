#!/usr/bin/env bash
# bench.sh: run the speed benchmarks and check them against bench/budget.txt.
#
#   scripts/bench.sh                  # this commit against the budget
#   scripts/bench.sh origin/main      # also against another commit, on this machine
#
# Run it in a workspace (make init). Use the same machine for both commits.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"
run() { (cd "$1/cmd/kernel" && go test -run xxx -bench 'KernelProcess|FeaturesProcess' -benchtime 1s -count 5 .); }
work="$(mktemp -d)"; trap 'git worktree remove --force "$work/base" 2>/dev/null || true; rm -rf "$work"' EXIT
mkwork() {
  (cd "$1" && rm -f go.work go.work.sum && go work init && go work use -r . &&
    for m in sdk kernel proto adapters conformance client; do go work edit -replace "github.com/gopcorn/kernel/$m@v0.0.0=./$m"; done)
}
run "$root" | tee "$work/new.txt" >/dev/null
args=(-new "$work/new.txt" -budget bench/budget.txt)
if [ $# -ge 1 ]; then
  git worktree add -q --detach "$work/base" "$1"
  mkwork "$work/base"
  run "$work/base" | tee "$work/base.txt" >/dev/null || true
  if grep -q '^Benchmark' "$work/base.txt"; then args+=(-base "$work/base.txt"); else echo "the base commit has no speed benchmarks: no comparison"; fi
fi
go run ./scripts/benchcheck/main.go "${args[@]}"
