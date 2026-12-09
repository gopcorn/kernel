#!/usr/bin/env bash
# compat.sh: run a small features process against the kernel of this commit and
# an older kernel, with the client of this commit and the newest released
# client, and print a table.
#
#   OLD_KERNEL=/path/to/older/kernel scripts/compat.sh
#
# Without OLD_KERNEL, only the clients are varied. Run it in a workspace
# (make init). Combinations in scripts/compat/known.txt must fail; all others
# must pass.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"
work="$(mktemp -d)"; trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$work"' EXIT
sock="$work/s"; mkdir -p "$sock"

echo "building the kernel of this commit"
(cd cmd/kernel && go build -o "$work/kernel-new" .)

# The probe, built against the client of this commit.
mkdir -p "$work/probe-new"; cp scripts/compat/probe.go.txt "$work/probe-new/main.go"
(cd "$work/probe-new" && cat > go.mod <<EOF
module probe
go 1.24
EOF
)
# A workspace gives the probe the modules of this commit.
(cd "$work/probe-new" && go work init . "$root/sdk" "$root/client" "$root/proto" && go mod tidy >/dev/null 2>&1 || true; go build -o "$work/probe-new-bin" .)

# The probe, built against the newest released client.
ctag="$(git tag --list 'client/v*' --sort=-v:refname | head -1)"
mkdir -p "$work/probe-old"; cp scripts/compat/probe.go.txt "$work/probe-old/main.go"
(cd "$work/probe-old" && cat > go.mod <<EOF
module probe
go 1.24
EOF
GOWORK=off GOFLAGS=-mod=mod go get "github.com/gopcorn/kernel/client@${ctag#client/}" >/dev/null 2>&1
GOWORK=off GOFLAGS=-mod=mod go build -o "$work/probe-old-bin" .)

known() { grep -v '^#' scripts/compat/known.txt | grep -qx "$1"; }
port=$((20000 + RANDOM % 10000))
results=(); failed=0

# try <kernel binary> <probe binary> <label>
try() {
  local kbin="$1" pbin="$2" label="$3" ok=0
  rm -f "$sock"/*.sock
  "$kbin" -addr "127.0.0.1:$port" -socket "$sock/k.sock" >"$work/k.log" 2>&1 & local kpid=$!
  KERNEL_SOCKET="$sock/k.sock" FEATURES_SOCKET="$sock/f.sock" "$pbin" >"$work/p.log" 2>&1 & local ppid=$!
  for _ in $(seq 1 40); do
    if [ "$(curl -s -o /dev/null -w '%{http_code}' "127.0.0.1:$port/readyz" || true)" = 200 ]; then break; fi
    sleep 0.25
  done
  if [ "$(curl -s -XPOST "127.0.0.1:$port/v1/probe/roundtrip" || true)" = ok ]; then ok=1; fi
  kill "$ppid" "$kpid" 2>/dev/null || true; wait "$ppid" "$kpid" 2>/dev/null || true
  if known "$label"; then
    if [ $ok = 1 ]; then results+=("| $label | works, but is listed as broken | **fix known.txt** |"); failed=1
    else results+=("| $label | does not work | expected (known.txt) |"); fi
  else
    if [ $ok = 1 ]; then results+=("| $label | works | ok |")
    else results+=("| $label | does not work | **unexpected** |"); failed=1; fi
  fi
}

try "$work/kernel-new" "$work/probe-new-bin" "new-kernel+new-client"
try "$work/kernel-new" "$work/probe-old-bin" "new-kernel+$ctag"
if [ -n "${OLD_KERNEL:-}" ]; then
  try "$OLD_KERNEL" "$work/probe-new-bin" "$(basename "$OLD_KERNEL")+new-client"
fi

echo
echo "| Combination | Result | Verdict |"
echo "| --- | --- | --- |"
printf '%s\n' "${results[@]}"
exit $failed
