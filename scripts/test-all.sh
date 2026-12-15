#!/usr/bin/env bash
# test-all.sh: run every test of the security fix plan (phases 0 to 5) and print
# one PASS, FAIL or SKIP line for each check.
#
#   scripts/test-all.sh [options]
#
#   --trial DIR      the folder with the throwaway CA and certificates (default ~/kernel-trial).
#                    It needs ca.crt, srv.crt, srv.key, cli.crt and cli.key. The script reads
#                    them and never changes them. It builds its own kernel binary and makes its
#                    own admin tokens in a work folder.
#   --only A,B       run only these sections: go, static, trial, docker, security
#   --skip A,B       leave these sections out
#   --fuzz           also run the fuzz tests, one minute each (phase 5)
#   --keep           keep the work folder (logs, audit log) when everything passes
#   -h, --help       show this text
#
# Sections
#   go        go vet and go test -race in every module, make isolation, and the named tests of
#             each phase (phases 1, 2, 2b, 3 and 5.4)
#   static    the file checks of phase 4: pinned actions, permissions, tools, compose, files
#   trial     a live kernel on high ports (28080 and 28443): phases 0, 1 and 2
#   docker    needs a running Docker: the MariaDB integration tests (phase 3), and a Redis
#             outage against a live kernel (phase 2). Skipped when Docker is not running.
#   security  govulncheck on every module (phase 5.1). Needs the network.
#
# Works with the bash 3.2 that macOS ships. Run it from anywhere inside the repository.
# Exit status: 0 when nothing failed (skips are not failures), 1 otherwise.

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TRIAL="$HOME/kernel-trial"
ONLY=""
SKIP=""
FUZZ=0
KEEP=0
PUB=28080   # public port of the test kernels
ADM=28443   # admin port of the test kernels

while [ $# -gt 0 ]; do
	case "$1" in
	--trial) TRIAL="$2"; shift 2 ;;
	--only) ONLY=",$2,"; shift 2 ;;
	--skip) SKIP=",$2,"; shift 2 ;;
	--fuzz) FUZZ=1; shift ;;
	--keep) KEEP=1; shift ;;
	-h | --help) sed -n '2,/^$/p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
	*) echo "unknown option: $1 (try --help)"; exit 2 ;;
	esac
done

want() { # want SECTION: is it selected?
	case "$SKIP" in *",$1,"*) return 1 ;; esac
	[ -z "$ONLY" ] && return 0
	case "$ONLY" in *",$1,"*) return 0 ;; esac
	return 1
}

WORK="$(mktemp -d "${TMPDIR:-/tmp}/kernel-test.XXXXXX")"
mkdir -p "$WORK/logs"
KERNEL="$WORK/kernel"
KPID=""
CONTAINERS=""
N_PASS=0
N_FAIL=0
N_SKIP=0
FAILED=""
STEP=0

if [ -t 1 ]; then G=$'\033[32m'; R=$'\033[31m'; Y=$'\033[33m'; B=$'\033[1m'; Z=$'\033[0m'; else G=""; R=""; Y=""; B=""; Z=""; fi

cleanup() {
	[ -n "$KPID" ] && kill "$KPID" 2>/dev/null
	for c in $CONTAINERS; do docker rm -f "$c" >/dev/null 2>&1; done
	if [ "$N_FAIL" -eq 0 ] && [ "$KEEP" -eq 0 ]; then rm -rf "$WORK"; else echo "work folder (logs): $WORK"; fi
}
trap cleanup EXIT
trap 'echo; echo "interrupted"; exit 130' INT TERM

section() { echo; echo "${B}== $1${Z}"; }
pass() { N_PASS=$((N_PASS + 1)); echo "  ${G}PASS${Z}  $1"; }
skip() { N_SKIP=$((N_SKIP + 1)); echo "  ${Y}SKIP${Z}  $1${2:+ ($2)}"; }
fail() { # fail NAME [LOGFILE]
	N_FAIL=$((N_FAIL + 1))
	FAILED="$FAILED
  - $1"
	echo "  ${R}FAIL${Z}  $1"
	if [ -n "$2" ] && [ -s "$2" ]; then tail -n 12 "$2" | sed 's/^/        | /'; fi
}

# check NAME CMD...: pass when the command exits 0.
check() {
	local name="$1"
	shift
	STEP=$((STEP + 1))
	local log="$WORK/logs/$(printf '%03d' "$STEP").log"
	if "$@" >"$log" 2>&1; then pass "$name"; else fail "$name" "$log"; fi
}

# check_in DIR NAME CMD...: like check, in a folder.
check_in() {
	local dir="$1"
	shift
	local name="$1"
	shift
	STEP=$((STEP + 1))
	local log="$WORK/logs/$(printf '%03d' "$STEP").log"
	if (cd "$dir" && "$@") >"$log" 2>&1; then pass "$name"; else fail "$name" "$log"; fi
}

# expect NAME WANT GOT: pass when the two are equal.
expect() {
	if [ "$2" = "$3" ]; then pass "$1"; else
		STEP=$((STEP + 1))
		local log="$WORK/logs/$(printf '%03d' "$STEP").log"
		printf 'wanted: %s\ngot:    %s\n' "$2" "$3" >"$log"
		fail "$1" "$log"
	fi
}

# contains NAME NEEDLE HAYSTACK
contains() {
	case "$3" in
	*"$2"*) pass "$1" ;;
	*)
		STEP=$((STEP + 1))
		local log="$WORK/logs/$(printf '%03d' "$STEP").log"
		printf 'wanted it to contain: %s\ngot: %s\n' "$2" "$3" >"$log"
		fail "$1" "$log"
		;;
	esac
}

MODULES="sdk kernel client adapters proto cmd/kernel cmd/kernelctl conformance"

# --------------------------------------------------------------------------- go
run_go() {
	section "go: vet, race tests and the named tests of each phase"
	command -v go >/dev/null || { fail "go is not installed"; return; }
	for m in $MODULES; do
		check_in "$ROOT/$m" "vet $m" go vet ./...
	done
	for m in $MODULES; do
		check_in "$ROOT/$m" "test -race $m" go test -race -count=1 ./...
	done
	check_in "$ROOT" "make isolation (sdk and kernel import only what they may)" make isolation

	echo "  -- named tests"
	# phase 1
	check_in "$ROOT/cmd/kernel" "1: production mode refuses each unsafe setting" go test -race -count=1 -run 'Production|UnknownEnvironment|OutsideProduction' .
	check_in "$ROOT/cmd/kernel" "1: admin token length" go test -race -count=1 -run 'AdminTokenLength' .
	check_in "$ROOT/cmd/kernel" "1: the socket is made with mode 0600 from the start" go test -race -count=1 -run 'ListenPrivate' .
	check_in "$ROOT/cmd/kernel" "1: hello cannot take a running feature without the secret" go test -race -count=1 -run 'HelloWithoutTheSecret|AnotherRunningProcess|SessionsKeep|SocketSecretIsRequiredInHello' .
	# phase 2
	check_in "$ROOT/kernel" "2: failed sign-in delay has a cap, lockout, rate backend failure" go test -race -count=1 -run 'FailedSignInDelay|Lock|Blocked|RateBackend' .
	check_in "$ROOT/cmd/kernel" "2: production limit defaults and off" go test -race -count=1 -run 'ProductionDefaults|RateLimitOff' .
	# phase 2b
	check_in "$ROOT/sdk" "2b: signed URL guard and Op.Callback rules" go test -race -count=1 -run 'SignedURL|SignCallbackURL|CallbackNeeds' .
	check_in "$ROOT/kernel" "2b: signed callbacks work once, fail closed, free after a failure" go test -race -count=1 -run 'SignedCallback|CallbackWithout|GuardSeesPath' .
	check_in "$ROOT/adapters/redis" "2b: shared replay store (miniredis)" go test -race -count=1 -run 'ReplayStore' .
	check_in "$ROOT/client" "2b: an older kernel is refused for signed URL guards" go test -race -count=1 -run 'SignedURLNeeds|Enforced' .
	check_in "$ROOT/cmd/kernel" "2b: signed URL over the socket, conformance cases" go test -race -count=1 -run 'SignedURLGuardCrossesTheSocket|TestConformance' .
	# phase 3
	check_in "$ROOT/sdk" "3: sdk.Once handles an event once when delivered twice" go test -race -count=1 -run 'Once' .
	check_in "$ROOT/kernel" "3: calls between features to scoped operations are counted" go test -race -count=1 -run 'FeatureCallToScopedOp' .
	check_in "$ROOT/adapters/mariadb" "3: derived passwords and user host" go test -race -count=1 -run 'DerivedPasswords|UserHost' .
	check_in "$ROOT/adapters/mariadb" "3: MariaDB integration tests compile (run them in the docker section)" go vet -tags integration .

	if [ "$FUZZ" -eq 1 ]; then
		echo "  -- fuzz tests, one minute each"
		check_in "$ROOT/sdk" "5: fuzz HMAC guard" go test -run xxx -fuzz FuzzHMACGuard -fuzztime 1m .
		check_in "$ROOT/sdk" "5: fuzz AllowIPs" go test -run xxx -fuzz FuzzAllowIPs -fuzztime 1m .
		check_in "$ROOT/kernel" "5: fuzz JWT bearer" go test -run xxx -fuzz FuzzJWTBearer -fuzztime 1m ./auth
		check_in "$ROOT/kernel" "5: fuzz keys file" go test -run xxx -fuzz FuzzKeysFile -fuzztime 1m ./auth
	else
		skip "5: fuzz tests" "add --fuzz"
	fi
}

# ------------------------------------------------------------------------ static
run_static() {
	section "static: phase 4 file checks"
	local wf="$ROOT/.github/workflows"
	local unpinned
	unpinned="$(grep -rn 'uses:' "$wf" | grep -v '@[0-9a-f]\{40\}')"
	expect "4: every action is pinned to a commit SHA" "" "$unpinned"

	local missing=""
	for f in "$wf"/*.yml; do grep -q '^permissions:' "$f" || missing="$missing $(basename "$f")"; done
	expect "4: every workflow sets permissions at the top" "" "$missing"

	local rel
	rel="$(awk '/^jobs:/{j=1} j&&/permissions:/{c++} END{print c+0}' "$wf/release.yml")"
	expect "4: release.yml asks for write access in its two jobs only" "2" "$rel"

	local latest
	latest="$(grep -n '^[[:space:]]*go install .*@latest' "$wf"/*.yml)"
	expect "4: no go install uses @latest" "" "$latest"

	local shas
	shas="$(grep -h 'uses: actions/\(checkout\|setup-go\)' "$wf"/*.yml | sed 's/.*uses: //' | sort -u | wc -l | tr -d ' ')"
	expect "4: one checkout and one setup-go version in all workflows" "2" "$shas"

	local badports
	badports="$(grep 'ports:' "$ROOT/docker-compose.yml" | grep -v '"127.0.0.1:')"
	expect "4: every dev port listens on 127.0.0.1 only" "" "$badports"

	local latestimg
	latestimg="$(grep 'image:' "$ROOT/docker-compose.yml" | grep ':latest')"
	expect "4: no dev image uses :latest" "" "$latestimg"

	check "4: SECURITY.md and dependabot.yml exist" test -s "$ROOT/SECURITY.md" -a -s "$ROOT/.github/dependabot.yml"
	if command -v ruby >/dev/null; then
		check "4: dependabot.yml and docker-compose.yml are valid YAML" ruby -ryaml -e 'ARGV.each { |f| YAML.load_file(f) }' "$ROOT/.github/dependabot.yml" "$ROOT/docker-compose.yml"
	else
		skip "4: YAML check" "ruby is not installed"
	fi
	if command -v actionlint >/dev/null; then
		check "4: actionlint finds no workflow errors (shellcheck notes left out)" actionlint -shellcheck= "$wf"/*.yml
	else
		skip "4: actionlint" "not installed"
	fi
	if docker info >/dev/null 2>&1; then
		check_in "$ROOT" "4: docker compose config is valid" docker compose config -q
	else
		skip "4: docker compose config" "Docker is not running"
	fi
	check "1: example settings and tokens file are present" test -s "$ROOT/deploy/production.env.example" -a -s "$ROOT/deploy/admin-tokens.example.json"
}

# ------------------------------------------------------------------------- trial
# start_kernel LOG [ENV=VALUE ...]: a hardened kernel on the test ports, plus the extra settings.
start_kernel() {
	local name="$1"
	shift
	env -i PATH="$PATH" \
		KERNEL_ENV=production KERNEL_ADDR=127.0.0.1:$PUB KERNEL_ADMIN_ADDR=127.0.0.1:$ADM \
		KERNEL_TLS_CERT="$TRIAL/srv.crt" KERNEL_TLS_KEY="$TRIAL/srv.key" KERNEL_TLS_CLIENT_CA="$TRIAL/ca.crt" \
		KERNEL_ADMIN_TOKENS_FILE="$WORK/tokens.json" KERNEL_AUDIT_LOG="$WORK/audit.log" KERNEL_DRAIN_DELAY=0s \
		"$@" "$KERNEL" >"$WORK/logs/kernel-$name.log" 2>&1 &
	KPID=$!
	local i=0
	while [ $i -lt 100 ]; do
		if [ "$(curl -s -o /dev/null -w '%{http_code}' --cacert "$TRIAL/ca.crt" "https://localhost:$PUB/healthz" 2>/dev/null)" = "200" ]; then return 0; fi
		kill -0 "$KPID" 2>/dev/null || break
		sleep 0.1
		i=$((i + 1))
	done
	return 1
}

stop_kernel() {
	[ -n "$KPID" ] || return 0
	kill "$KPID" 2>/dev/null
	wait "$KPID" 2>/dev/null
	KPID=""
}

# expect_refuse NAME NEEDLE [ENV=VALUE ...]: the kernel must exit at once, with NEEDLE in its message.
# It runs with the given settings and nothing else (no TLS, no admin address) unless you add them.
expect_refuse() {
	local name="$1" needle="$2"
	shift 2
	local log="$WORK/logs/refuse.log"
	env -i PATH="$PATH" KERNEL_ADDR=127.0.0.1:$PUB KERNEL_DRAIN_DELAY=0s "$@" "$KERNEL" >"$log" 2>&1 &
	local pid=$! i=0
	while [ $i -lt 40 ] && kill -0 "$pid" 2>/dev/null; do
		sleep 0.1
		i=$((i + 1))
	done
	if kill -0 "$pid" 2>/dev/null; then
		kill "$pid" 2>/dev/null
		wait "$pid" 2>/dev/null
		fail "$name (the kernel started; it should have refused)" "$log"
		return
	fi
	wait "$pid" 2>/dev/null
	local code=$?
	if [ "$code" -ne 0 ] && grep -q -- "$needle" "$log"; then pass "$name"; else fail "$name (exit $code; wanted the message to name: $needle)" "$log"; fi
}

curl_admin() { curl -s --cacert "$TRIAL/ca.crt" --cert "$TRIAL/cli.crt" --key "$TRIAL/cli.key" "$@"; }

run_trial() {
	section "trial: a live kernel (phases 0, 1 and 2)"
	local f
	for f in ca.crt srv.crt srv.key cli.crt cli.key; do
		if [ ! -s "$TRIAL/$f" ]; then
			fail "the trial folder has $f ($TRIAL; make it with the shared setup of the checklist)"
			return
		fi
	done
	for f in srv.crt cli.crt; do
		if ! openssl x509 -checkend 60 -noout -in "$TRIAL/$f" >/dev/null 2>&1; then
			fail "the certificate $f has expired: make new ones (they last 2 days)"
			return
		fi
	done
	command -v curl >/dev/null || { fail "curl is not installed"; return; }

	echo "  -- build and tokens"
	check_in "$ROOT/cmd/kernel" "build the kernel from this checkout" go build -o "$KERNEL" .
	[ -x "$KERNEL" ] || return
	local TOKEN LTOKEN
	TOKEN="$(openssl rand -hex 32)"
	LTOKEN="$(openssl rand -hex 32)"
	cat >"$WORK/tokens.json" <<EOF
[{"name":"ops","token":"$TOKEN","scopes":["read","metrics"],"expires":"2030-01-01"},
 {"name":"limiter","token":"$LTOKEN","scopes":["read","limits:write"],"expires":"2030-01-01"}]
EOF

	# ---- phase 0 and the defaults of phase 2, on one kernel
	echo "  -- phase 0: a hardened kernel"
	if ! start_kernel p0; then fail "the hardened kernel starts in production mode" "$WORK/logs/kernel-p0.log"; return; fi
	pass "the hardened kernel starts in production mode"
	local out
	out="$(curl -s -o /dev/null -w '%{http_code}' --cacert "$TRIAL/ca.crt" -H "Authorization: Bearer $TOKEN" "https://localhost:$PUB/admin/whoami")"
	expect "0: admin route on the public port is 404" "404" "$out"
	out="$(curl -s -o /dev/null -w '%{http_code}' --cacert "$TRIAL/ca.crt" "https://localhost:$PUB/metrics")"
	expect "0: /metrics on the public port is 404" "404" "$out"
	curl -s -o /dev/null --cacert "$TRIAL/ca.crt" "https://localhost:$ADM/admin/whoami" -H "Authorization: Bearer $TOKEN"
	local rc=$?
	if [ "$rc" -ne 0 ]; then pass "0: the admin port refuses a connection with no client certificate (curl exit $rc)"; else fail "0: the admin port refuses a connection with no client certificate"; fi
	out="$(curl_admin "https://localhost:$ADM/admin/whoami" -H "Authorization: Bearer $TOKEN")"
	contains "0: whoami names the scoped token" '"name":"ops"' "$out"
	contains "0: whoami shows the read scope" '"read"' "$out"
	case "$out" in *'"*"'*) fail "0: the scoped token has no all-scopes" ;; *) pass "0: the scoped token has no all-scopes" ;; esac
	out="$(curl_admin -o /dev/null -w '%{http_code}' -X PUT "https://localhost:$ADM/admin/limits" -d '{"max_in_flight":1}' -H "Authorization: Bearer $TOKEN")"
	expect "0: a token without the scope gets 403" "403" "$out"

	echo "  -- phase 2: production defaults and limits write"
	out="$(curl_admin "https://localhost:$ADM/admin/limits" -H "Authorization: Bearer $TOKEN")"
	contains "2: production mode set max_in_flight to 1000" '"max_in_flight":1000' "$out"
	contains "2: production mode set the rate limit to 100:200" '"rate_limit":{"per_second":100,"burst":200}' "$out"
	contains "2: the kernel logged the defaults it set" 'production mode: default limit set' "$(cat "$WORK/logs/kernel-p0.log")"
	out="$(curl_admin -X PUT "https://localhost:$ADM/admin/limits" -d '{"max_in_flight":500}' -H "Authorization: Bearer $LTOKEN")"
	contains "2: PUT /admin/limits with limits:write changes it" '"max_in_flight":500' "$out"
	out="$(curl_admin "https://localhost:$ADM/admin/audit?action=limits.set" -H "Authorization: Bearer $TOKEN")"
	contains "2: the change is in the audit trail with the token's name" 'limiter' "$out"
	contains "2: the audit entry shows old and new value" '500' "$out"

	echo "  -- phase 0: lockout and the audit log"
	local codes=""
	for i in 1 2 3 4 5 6; do
		codes="$codes$(curl_admin -o /dev/null -w '%{http_code}' "https://localhost:$ADM/admin/whoami" -H "Authorization: Bearer wrong-$i") "
	done
	expect "0: five wrong tokens are 401, the sixth request is 429" "401 401 401 401 401 429 " "$codes"
	out="$(curl_admin -o /dev/null -w '%{http_code}' "https://localhost:$ADM/admin/whoami" -H "Authorization: Bearer $TOKEN")"
	expect "0: while blocked, even the right token gets 429" "429" "$out"
	local denied
	denied="$(grep -c 'admin.denied' "$WORK/audit.log")"
	if [ "$denied" -ge 6 ]; then pass "0: the audit log has the denied sign-ins ($denied lines)"; else fail "0: the audit log has the denied sign-ins (found $denied, want 6 or more)"; fi
	contains "0: the audit log has the block" 'admin.block' "$(cat "$WORK/audit.log")"
	stop_kernel

	# ---- phase 1: refusals
	echo "  -- phase 1: production mode refusals"
	expect_refuse "1: production with nothing set lists TLS" "KERNEL_TLS_CERT" KERNEL_ENV=production
	expect_refuse "1: production with nothing set lists the admin address" "KERNEL_ADMIN_ADDR" KERNEL_ENV=production
	expect_refuse "1: production refuses the single admin token" "KERNEL_ADMIN_TOKENS_FILE" \
		KERNEL_ENV=production KERNEL_ADMIN_ADDR=127.0.0.1:$ADM KERNEL_TLS_CERT="$TRIAL/srv.crt" KERNEL_TLS_KEY="$TRIAL/srv.key" KERNEL_ADMIN_TOKEN=a-long-admin-token-0123456789
	expect_refuse "1: production refuses a socket with no secret" "KERNEL_SOCKET_TOKEN_FILE" \
		KERNEL_ENV=production KERNEL_ADMIN_ADDR=127.0.0.1:$ADM KERNEL_TLS_CERT="$TRIAL/srv.crt" KERNEL_TLS_KEY="$TRIAL/srv.key" KERNEL_SOCKET="$WORK/k.sock"
	expect_refuse "1: production refuses shared MariaDB SQL" "KERNEL_MARIADB_SQL" \
		KERNEL_ENV=production KERNEL_ADMIN_ADDR=127.0.0.1:$ADM KERNEL_TLS_CERT="$TRIAL/srv.crt" KERNEL_TLS_KEY="$TRIAL/srv.key" KERNEL_MARIADB_SQL=shared
	expect_refuse "1: production refuses MariaDB with no outbox" "KERNEL_MARIADB_OUTBOX" \
		KERNEL_ENV=production KERNEL_ADMIN_ADDR=127.0.0.1:$ADM KERNEL_TLS_CERT="$TRIAL/srv.crt" KERNEL_TLS_KEY="$TRIAL/srv.key" MARIADB_DSN='root:x@tcp(127.0.0.1:1)/' KERNEL_MARIADB_SECRET=0123456789012345678901234567890123
	expect_refuse "1: a typo in KERNEL_ENV is refused" "must be production or development" KERNEL_ENV=prod
	expect_refuse "1: a short KERNEL_ADMIN_TOKEN is refused" "16 characters or more" KERNEL_ADMIN_TOKEN=short
	expect_refuse "1: a bad KERNEL_RATE_LIMIT_ON_FAILURE is refused" "local or closed" \
		KERNEL_RATE_LIMIT_SCOPE=shared REDIS_URL=redis://127.0.0.1:1 KERNEL_RATE_LIMIT_ON_FAILURE=x
	expect_refuse "1: shared callback replay needs Redis" "KERNEL_CALLBACK_REPLAY=shared needs" KERNEL_CALLBACK_REPLAY=shared

	# the deprecated token still works outside production mode
	if env -i PATH="$PATH" KERNEL_ADDR=127.0.0.1:$PUB KERNEL_DRAIN_DELAY=0s KERNEL_ADMIN_TOKEN=a-long-admin-token-0123456789 "$KERNEL" >"$WORK/logs/kernel-depr.log" 2>&1 &
	then
		local dpid=$!
		sleep 1.5
		kill "$dpid" 2>/dev/null
		wait "$dpid" 2>/dev/null
		contains "1: outside production mode a long admin token starts, with a deprecation warning" 'is deprecated' "$(cat "$WORK/logs/kernel-depr.log")"
	fi

	# ---- phase 2: off, burst, flood
	echo "  -- phase 2: limits on a live kernel"
	if start_kernel off KERNEL_RATE_LIMIT=off KERNEL_MAX_IN_FLIGHT=off; then
		out="$(curl_admin "https://localhost:$ADM/admin/limits" -H "Authorization: Bearer $TOKEN")"
		contains "2: off leaves no in-flight cap" '"max_in_flight":0' "$out"
		case "$out" in *rate_limit*) fail "2: off leaves no rate limit" ;; *) pass "2: off leaves no rate limit" ;; esac
		stop_kernel
	else fail "2: a kernel with limits off starts" "$WORK/logs/kernel-off.log"; fi

	if start_kernel burst KERNEL_RATE_LIMIT=5:5; then
		local first="" n429=0 retry=""
		for i in $(seq 1 12); do
			c="$(curl -s -o /dev/null -w '%{http_code}' --cacert "$TRIAL/ca.crt" -X POST "https://localhost:$PUB/v1/x/y")"
			[ -z "$first" ] && first="$c"
			[ "$c" = "429" ] && n429=$((n429 + 1))
		done
		expect "2: the first request of a burst passes the limiter (404: no such feature)" "404" "$first"
		if [ "$n429" -ge 6 ]; then pass "2: requests above the burst get 429 ($n429 of 12)"; else fail "2: requests above the burst get 429 (got $n429 of 12, want 6 or more)"; fi
		retry="$(curl -s -D - -o /dev/null --cacert "$TRIAL/ca.crt" -X POST "https://localhost:$PUB/v1/x/y" | tr -d '\r' | tr 'A-Z' 'a-z' | grep '^retry-after:')"
		contains "2: a 429 carries Retry-After" 'retry-after:' "$retry"
		stop_kernel
	else fail "2: a kernel with KERNEL_RATE_LIMIT=5:5 starts" "$WORK/logs/kernel-burst.log"; fi

	if start_kernel flood KERNEL_ADMIN_LOCKOUT=100000:5m:15m; then
		out="$(seq 300 | xargs -P 100 -I{} curl -s -o /dev/null -w '%{http_code}\n' --cacert "$TRIAL/ca.crt" --cert "$TRIAL/cli.crt" --key "$TRIAL/cli.key" "https://localhost:$ADM/admin/whoami" -H 'Authorization: Bearer wrong' | sort | uniq -c | tr -s ' ' | sed 's/^ //')"
		expect "2: 300 wrong tokens at once are all answered 401" "300 401" "$out"
		out="$(curl_admin -o /dev/null -w '%{http_code}' "https://localhost:$ADM/admin/whoami" -H "Authorization: Bearer $TOKEN")"
		expect "2: the kernel still serves a good token after the flood" "200" "$out"
		stop_kernel
	else fail "2: a kernel with a large lockout limit starts" "$WORK/logs/kernel-flood.log"; fi
}

# ------------------------------------------------------------------------ docker
run_docker() {
	section "docker: MariaDB integration tests and a Redis outage (phases 2, 3 and 5.4)"
	if ! command -v docker >/dev/null || ! docker info >/dev/null 2>&1; then
		skip "MariaDB integration tests" "Docker is not running; start it, or set TEST_MARIADB_DSN"
		skip "Redis outage against a live kernel" "Docker is not running"
		return
	fi
	local dsn="${TEST_MARIADB_DSN:-}"
	if [ -z "$dsn" ]; then
		docker run -d --rm --name kernel-test-mariadb -p 127.0.0.1:33306:3306 -e MARIADB_ROOT_PASSWORD=dev mariadb:11 >/dev/null 2>&1 &&
			CONTAINERS="$CONTAINERS kernel-test-mariadb"
		local i=0
		until docker exec kernel-test-mariadb healthcheck.sh --connect --innodb_initialized >/dev/null 2>&1; do
			i=$((i + 1))
			[ $i -gt 60 ] && break
			sleep 2
		done
		dsn='root:dev@tcp(127.0.0.1:33306)/'
	fi
	check_in "$ROOT/adapters" "3: MariaDB integration tests (outbox, derived passwords, isolation, store contract)" \
		env TEST_MARIADB_DSN="$dsn" go test -tags integration -race -count=1 -p 1 ./mariadb

	# a Redis outage against a live kernel
	if [ -x "$KERNEL" ] || (cd "$ROOT/cmd/kernel" && go build -o "$KERNEL" .); then
		docker run -d --rm --name kernel-test-valkey -p 127.0.0.1:36379:6379 valkey/valkey:8 >/dev/null 2>&1 && CONTAINERS="$CONTAINERS kernel-test-valkey"
		sleep 2
		if [ -z "$TRIAL" ] || [ ! -s "$TRIAL/ca.crt" ]; then
			skip "2: Redis outage against a live kernel" "the trial folder is missing"
			return
		fi
		[ -s "$WORK/tokens.json" ] || {
			local t
			t="$(openssl rand -hex 32)"
			echo "[{\"name\":\"ops\",\"token\":\"$t\",\"scopes\":[\"read\",\"metrics\"]}]" >"$WORK/tokens.json"
			echo "$t" >"$WORK/ops.token"
		}
		local tok
		tok="$(grep -o '"token":"[^"]*"' "$WORK/tokens.json" | head -1 | cut -d'"' -f4)"
		if start_kernel redis VALKEY_URL=valkey://127.0.0.1:36379 KERNEL_RATE_LIMIT_SCOPE=shared KERNEL_RATE_LIMIT=50:50 KERNEL_RATE_LIMIT_ON_FAILURE=local; then
			for i in 1 2 3; do curl -s -o /dev/null --cacert "$TRIAL/ca.crt" -X POST "https://localhost:$PUB/v1/x/y"; done
			docker stop kernel-test-valkey >/dev/null 2>&1
			local c200=""
			for i in 1 2 3 4 5; do c200="$c200$(curl -s -o /dev/null -w '%{http_code}' --cacert "$TRIAL/ca.crt" -X POST "https://localhost:$PUB/v1/x/y") "; done
			expect "2: with Redis down the kernel keeps answering (local counters)" "404 404 404 404 404 " "$c200"
			local m
			m="$(curl_admin "https://localhost:$ADM/metrics" -H "Authorization: Bearer $tok" | grep '^kernel_rate_backend_failures_total')"
			case "$m" in "kernel_rate_backend_failures_total 0" | "") fail "2: the failure counter rises while Redis is down" "$WORK/logs/kernel-redis.log" ;; *) pass "2: the failure counter rises while Redis is down ($m)" ;; esac
			local lines
			lines="$(grep -c 'rate limit backend failed' "$WORK/logs/kernel-redis.log")"
			expect "2: the outage is logged once, not for each request" "1" "$lines"
			stop_kernel
		else fail "2: a kernel with shared rate limits starts" "$WORK/logs/kernel-redis.log"; fi

		if start_kernel redisclosed VALKEY_URL=valkey://127.0.0.1:36379 KERNEL_RATE_LIMIT_SCOPE=shared KERNEL_RATE_LIMIT=50:50 KERNEL_RATE_LIMIT_ON_FAILURE=closed; then
			local code body
			code="$(curl -s -o "$WORK/body" -w '%{http_code}' --cacert "$TRIAL/ca.crt" -X POST "https://localhost:$PUB/v1/x/y")"
			body="$(cat "$WORK/body")"
			expect "2: fail closed answers 503 while Redis is down" "503" "$code"
			contains "2: fail closed says rate_limit_unavailable" 'rate_limit_unavailable' "$body"
			docker start kernel-test-valkey >/dev/null 2>&1
			sleep 3
			code="$(curl -s -o /dev/null -w '%{http_code}' --cacert "$TRIAL/ca.crt" -X POST "https://localhost:$PUB/v1/x/y")"
			expect "2: the kernel serves again when Redis is back" "404" "$code"
			stop_kernel
		else fail "2: a kernel that fails closed starts" "$WORK/logs/kernel-redisclosed.log"; fi
	fi
}

# ---------------------------------------------------------------------- security
run_security() {
	section "security: govulncheck on every module (phase 5.1)"
	if ! command -v go >/dev/null; then skip "govulncheck" "go is not installed"; return; fi
	local bin="$WORK/bin"
	mkdir -p "$bin"
	STEP=$((STEP + 1))
	local log="$WORK/logs/$(printf '%03d' "$STEP").log"
	if ! GOBIN="$bin" go install golang.org/x/vuln/cmd/govulncheck@v1.11.0 >"$log" 2>&1; then
		skip "govulncheck" "could not install it (no network?)"
		return
	fi
	echo "  go version: $(go version | cut -d' ' -f3)  (findings in the Go standard library are fixed by a newer Go patch release; CI uses the newest)"
	for m in sdk kernel client adapters proto cmd/kernel cmd/kernelctl; do
		check_in "$ROOT/$m" "5.1: govulncheck $m" "$bin/govulncheck" ./...
	done
}

echo "${B}kernel test plan${Z}: $ROOT"
echo "trial folder: $TRIAL    work folder: $WORK"
want go && run_go
want static && run_static
want trial && run_trial
want docker && run_docker
want security && run_security

echo
echo "${B}== summary${Z}"
echo "  ${G}$N_PASS passed${Z}, ${R}$N_FAIL failed${Z}, ${Y}$N_SKIP skipped${Z}"
if [ "$N_FAIL" -gt 0 ]; then
	echo "  failed:$FAILED"
	exit 1
fi
exit 0
