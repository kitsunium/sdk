#!/usr/bin/env bash
# scripts/ci/lanes-verdict.sh — the verdict of a job that stands for a whole
# workflow (ADR 0283): `cross-platform` in e2e-cross.yml, the one status a rule
# on main can require of it.
#
# Each argument is one lane and the result GitHub reports for it. Every one
# must be `success`: a failed, a cancelled and a SKIPPED lane fail alike, since
# the runs this judges play everything and leave no lane to skip.
#
# Usage: lanes-verdict.sh LANE=RESULT...
# Exit 0 when every lane succeeded, 1 naming each that did not, 64 on bad usage.

set -euo pipefail

if [ "$#" -eq 0 ]; then
  echo "usage: $0 LANE=RESULT..." >&2
  exit 64
fi
fail=0
for arg in "$@"; do
  case "$arg" in
    ?*=*) ;;
    *)
      echo "lanes-verdict: '$arg' is no LANE=RESULT" >&2
      exit 64
      ;;
  esac
  lane="${arg%%=*}" result="${arg#*=}"
  if [ "$result" = success ]; then
    echo "lanes-verdict: $lane succeeded"
  else
    echo "::error::lanes-verdict: $lane ended '${result:-unknown}', not success"
    fail=1
  fi
done
exit "$fail"
