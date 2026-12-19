#!/usr/bin/env bash
# release.sh: merge the open release-please pull requests in the right order and
# wait for what each step needs. It replaces the manual steps of a release.
#
#   scripts/release.sh          dry run: show the plan, change nothing
#   scripts/release.sh --go     do it
#
# Order: sdk, proto; kernel, adapters, client, conformance; then the pin bump of
# cmd/kernel and cmd/kernelctl (its pull request comes from the bump-pins
# workflow); then cmd/kernelctl. For each pull request it
#   1. resolves a manifest conflict (scripts/release-sync.sh),
#   2. waits for the checks, and stops when one fails,
#   3. merges it, waits for the tag, and for a library module the Go proxy,
#      and for the kernel the release binary.
# Needs gh (logged in), jq and go. Set RELEASE_WAIT_MINUTES (default 20) to change
# how long each wait may take.
set -euo pipefail
cd "$(dirname "$0")/.."

go_ahead=0
[ "${1:-}" = "--go" ] && go_ahead=1
wait_min=${RELEASE_WAIT_MINUTES:-20}
order=(sdk proto kernel adapters client conformance cmd/kernelctl)
libs=" sdk proto kernel adapters client conformance "

say() { printf '%s\n' "$*"; }
die() { printf 'stop: %s\n' "$*" >&2; exit 1; }

# retry <what> <command...>: run the command every 15 s until it succeeds or the time is up
retry() {
  local what=$1; shift
  local end=$((SECONDS + wait_min * 60))
  while ! "$@" >/dev/null 2>&1; do
    [ "$SECONDS" -lt "$end" ] || die "timed out waiting for $what"
    say "  waiting for $what"; sleep 15
  done
}

pr_for() { # the number of the open release PR of a component, or empty
  gh pr list --state open --head "release-please--branches--main--components--$1" --json number -q '.[0].number // empty'
}

checks_done() { # no check is pending
  local out; out=$(gh pr checks "$1" 2>/dev/null | cut -f2 || true)
  ! grep -qE 'pending|queued|in_progress' <<<"$out"
}

checks_ok() {
  local bad
  bad=$(gh pr checks "$1" 2>/dev/null | awk -F'\t' '$2 == "fail" { print $1 }' | sort -u | tr '\n' ' ')
  [ -z "$bad" ] || die "PR $1 has failing checks: $bad"
}

proxy_has() { # module@version is on the Go proxy
  local tmp; tmp=$(mktemp -d)
  (cd "$tmp" && go mod init probe >/dev/null 2>&1 && GOFLAGS=-mod=mod GOPROXY=https://proxy.golang.org go list -m "$1")
}

merge_release() { # <component> <pr>
  local comp=$1 pr=$2 title ver tag
  title=$(gh pr view "$pr" --json title -q .title)
  ver=${title##* }
  tag="$comp/v$ver"
  say "== $comp $ver (PR $pr)"
  if [ "$go_ahead" = 0 ]; then say "  would: sync manifest, wait for checks, merge, wait for $tag"; return; fi
  scripts/release-sync.sh "$pr"
  sleep 10
  retry "checks of PR $pr" checks_done "$pr"
  checks_ok "$pr"
  gh pr merge "$pr" --merge >/dev/null
  say "  merged"
  retry "release $tag" gh release view "$tag"
  case "$libs" in
    *" $comp "*) retry "the Go proxy to serve $comp@v$ver" proxy_has "github.com/gopcorn/kernel/$comp@v$ver" ;;
  esac
  if [ "$comp" = kernel ]; then
    retry "the kernel binary on $tag" bash -c "gh release view '$tag' --json assets -q '.assets[].name' | grep -qx kernel-linux-amd64"
  fi
  say "  released $tag"
}

bump_pins() {
  say "== pin bump of cmd/kernel and cmd/kernelctl"
  git fetch -q --tags origin main
  if [ "$go_ahead" = 0 ]; then say "  would: wait for the bump-pins pull request, its checks, and merge it"; return; fi
  local pr
  retry "the bump-pins pull request (or run: gh workflow run bump-pins)" bash -c "gh pr list --state open --head chore/bump-pins --json number -q '.[0].number' | grep -q ."
  pr=$(gh pr list --state open --head chore/bump-pins --json number -q '.[0].number')
  retry "checks of PR $pr" checks_done "$pr"
  checks_ok "$pr"
  gh pr merge "$pr" --merge >/dev/null
  say "  merged PR $pr"
}

pending=()
for c in "${order[@]}"; do
  n=$(pr_for "$c")
  [ -n "$n" ] && pending+=("$c:$n")
done
if [ ${#pending[@]} -eq 0 ]; then say "no release pull request is open"; exit 0; fi
say "open release pull requests: ${pending[*]}"
[ "$go_ahead" = 1 ] || say "(dry run: add --go to do it)"

bumped=0
for entry in "${pending[@]}"; do
  comp=${entry%%:*}; pr=${entry##*:}
  if [ "$comp" = cmd/kernelctl ] && [ "$bumped" = 0 ]; then bump_pins; bumped=1; fi
  merge_release "$comp" "$pr"
done
if [ "$bumped" = 0 ]; then bump_pins; fi
say "done"
