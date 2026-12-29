#!/usr/bin/env bash
# scripts/ci/proved-tree.sh — whether a promotion already ran everything on the
# tree a push to main lands (ADR 0287). Run by the `proved` job of bazel-ci.yml,
# whose push run then tests nothing and ends green, which is what the release
# waits for.
#
# `proved=true` when all three hold, `proved=false` otherwise:
#   - the event is a push, and the commit a merge of two parents;
#   - its tree is its second parent's, the promoted commit: main held nothing
#     develop lacked, so what the promotion tested is what landed;
#   - that commit has a green run of bazel-ci.yml, started by a pull request from
#     a `promote/` branch of this repository.
#
# Fail-safe: whatever cannot be read answers false, and everything runs. Never an
# error, which would hold the release for a question instead of a test.
#
# Usage: proved-tree.sh EVENT SHA — one `proved=` line on stdout for
# $GITHUB_OUTPUT, the reason on stderr. Reads GitHub with gh, GH_TOKEN and
# GITHUB_REPOSITORY. Exit 0 with an answer, 64 on bad usage.

set -euo pipefail

if [ "$#" -ne 2 ] || [ -z "$1" ] || [ -z "$2" ]; then
  echo "usage: $0 EVENT SHA" >&2
  exit 64
fi
event="$1" sha="$2"
root="$(git rev-parse --show-toplevel)"

answer() {
  echo "proved-tree: $2" >&2
  echo "proved=$1"
  exit 0
}

[ "$event" = push ] || answer false "a run of '$event' tests everything"

parents="$(git -C "$root" rev-list --parents -n 1 "$sha" 2>/dev/null)" || answer false "git cannot read $sha"
read -r _ first second rest <<<"$parents" || true
if [ -z "${first:-}" ] || [ -z "${second:-}" ] || [ -n "${rest:-}" ]; then
  answer false "$sha is no merge of two parents, so no promotion brought it"
fi

landed="$(git -C "$root" rev-parse --verify --quiet "$sha^{tree}")" || answer false "git cannot read the tree of $sha"
promoted="$(git -C "$root" rev-parse --verify --quiet "$second^{tree}")" || answer false "git cannot read the tree of $second"
if [ "$landed" != "$promoted" ]; then
  answer false "the tree of $sha is not the one of $second: main held something develop lacked"
fi

green="$("${PROVED_GH:-gh}" api \
  "repos/${GITHUB_REPOSITORY:-}/actions/workflows/bazel-ci.yml/runs?head_sha=$second&event=pull_request&status=success&per_page=100" \
  --jq '[.workflow_runs[] | select(.head_sha == "'"$second"'" and .conclusion == "success" and (.head_branch | startswith("promote/")) and .head_repository.full_name == .repository.full_name)] | length')" ||
  answer false "GitHub did not say whether $second was promoted"
case "$green" in
  "" | 0 | *[!0-9]*) answer false "no green promotion run on $second" ;;
esac
answer true "a promotion ran everything on $second, and main holds that very tree"
