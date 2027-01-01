#!/usr/bin/env bash
# scripts/ci/net-bench.sh — the rounds of the network engines' bench, and their
# judge, which measures again when the machine is too noisy to be judged on.
#
# `rounds LOADS OUT` runs ROUNDS rounds of the loads named, as the bench's own
# alternation (`L1|L2`), and appends their output to OUT. The workflow's first
# measure and every further one go through it, so they measure alike.
#
# `judge IN SHA REPORT` holds the samples to tools/netgate's table. netgate
# exits 3 when the calibration rows ALONE fail: one engine did not match itself,
# which is the machine's doing. The loads it names are then measured again here,
# on the same machine, at most RETRIES times, each attempt into a file of its
# own beside IN (bench-2.txt, bench-3.txt) and judged on it alone. A step's row
# that fails is red at once. L3 runs on the veth pair as `up` leaves it, so GRO,
# which the Sparse load turned on, is turned off first.
#
# Usage: net-bench.sh rounds LOADS OUT
#        net-bench.sh judge IN SHA REPORT
# Environment: BENCH the bench binary, run from the package's directory
# (BENCH_DIR, default internal/service/net/server); ROUNDS (default 10); RETRIES
# (default 2); NETGATE the judge's binary, built here when unset; VETH the
# command that turns GRO off (the suite stubs the last two).
# Exit 0, 1 when a required row fails or the machine stays too noisy, netgate's
# own status on bad input, 64 on bad usage.

set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
rounds="${ROUNDS:-10}"
retries="${RETRIES:-2}"
bench_dir="${BENCH_DIR:-$root/internal/service/net/server}"

usage() {
  echo "usage: $0 rounds LOADS OUT | judge IN SHA REPORT" >&2
  exit 64
}

# measure LOADS OUT — OUT absolute: the bench runs from its package.
measure() {
  local loads="$1" out="$2" round
  : "${BENCH:?the bench binary}"
  for round in $(seq 1 "$rounds"); do
    echo "::group::$loads, round $round"
    (cd "$bench_dir" && "$BENCH" -test.run='^$' -test.bench="^BenchmarkLoad($loads)\$" \
      -test.benchtime=400000x -test.count=1 -test.timeout=10m \
      2> >(grep -v '^net/loop:' >&2)) | tee -a "$out"
    echo "::endgroup::"
  done
}

judge() {
  local in="$1" sha="$2" report="$3" attempt=1 status loads next
  local again=()
  if [ -z "${NETGATE:-}" ]; then
    # Built, not `go run`, which turns every status but 0 into 1.
    NETGATE="$(mktemp -d)/netgate"
    (cd "$root/tools/netgate" && GOWORK=off go build -o "$NETGATE" .)
  fi
  while :; do
    status=0
    "$NETGATE" -in "$in" ${again[@]+"${again[@]}"} -sha "$sha" -out "$report" || status=$?
    [ "$status" -eq 3 ] || return "$status"
    loads="$(jq -er '.noisy_loads | join("|")' "$report")"
    if [ "$attempt" -gt "$retries" ]; then
      echo "::error::the machine is too noisy: on load $loads one engine did not match itself in $attempt attempts. This says nothing about the speed of the code; run the job again."
      return 1
    fi
    attempt=$((attempt + 1))
    echo "::warning::the machine is too noisy to judge load $loads: measuring it again, attempt $attempt"
    next="${in%.txt}-$attempt.txt"
    echo "attempt $attempt, load $loads, commit $sha" >"$next"
    ${VETH:-sudo bash "$root/scripts/ci/net-veth.sh"} nogro
    measure "$loads" "$next"
    again+=(-again "$next")
  done
}

case "${1:-}" in
  rounds)
    [ $# -eq 3 ] || usage
    measure "$2" "$3"
    ;;
  judge)
    [ $# -eq 4 ] || usage
    judge "$2" "$3" "$4"
    ;;
  *) usage ;;
esac
