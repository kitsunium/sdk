#!/usr/bin/env bash
# scripts/ci/go-alone.sh — what Bazel does not prove on Linux: that a module
# builds without the workspace, and the tests that skip inside Bazel's sandbox.
# Run by the `go-alone` job of checks.yml.
#
# Bazel resolves every import through go.work, so a package importing a family
# its own go.mod does not require builds there and breaks for a consumer. And a
# test that needs the go command, or its module's tree, skips under Bazel: the
# suite is green and proved nothing. Before a pull request is merged, no other
# job sees either; cross-build and test-386 do, at the promotion.
#
#   build SCOPE   `go build` and `go vet` (tests type-checked) of each module of
#                 SCOPE, GOWORK=off. Every module runs; exit 1 when one failed.
#   tests SCOPE   every package whose tests Bazel does not run, as lines
#                 `scope.sh go-test` reads: module, import path, directory, tabs
#                 between. Nothing when SCOPE holds no package.
#
# `tests` is not narrowed to SCOPE: these tests walk folders — the logger's
# conformance table every package below it, the framework's literals the whole
# framework — and no import tells that a new package there reaches them. They
# take about four minutes together, beside the bazel job.
#
# SCOPE is a file `scope.sh affected` wrote, or `-` for the whole repository.
# Exit 64 on bad usage, 1 when git or a file cannot answer: a selection that
# failed is never an empty one.

set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"

usage() {
  sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//' >&2
  exit 64
}

# skipped_dirs — the package directories holding a test Bazel does not run, read
# from the sources, so there is no list to forget:
#   - a test file that skips naming Bazel, or when TEST_SRCDIR is set, or that
#     looks for the go command, which the sandbox does not hold;
#   - a package with a target tagged `manual`, which `//...` leaves out, unless
#     it is tagged `benchmark` too: that one is run by hand;
#   - the e2e module, in .bazelignore, but e2e/integration: its Docker suites
#     run nowhere, and the bazel job runs the others by name.
#
# Run in a command substitution, where bash drops `set -e`: each search is
# checked by itself, or one that failed would shorten the list in silence. Exit 1
# of `git grep` is "no match", an answer.
skipped_dirs() {
  local skips builds manual e2e rc=0
  cd "$root" || return 1
  skips="$(git grep -lE 'Skipf?\(.*[Bb]azel|Getenv\("TEST_SRCDIR"\) != "" \{$|LookPath\("go"\)' -- '*_test.go' ':!e2e')" || rc=$?
  [ "$rc" -le 1 ] || return 1
  builds="$(git ls-files -- '*BUILD.bazel')" || return 1
  manual="$(while IFS= read -r f; do
    [ -n "$f" ] || continue
    # The `tags` of each rule, on one line or several.
    awk '
      /^    tags = \[/ { on = 1; tags = "" }
      on { tags = tags $0 }
      on && /\]/ { on = 0; if (tags ~ /"manual"/ && tags !~ /"benchmark"/) { print FILENAME; exit } }
    ' "$f" || exit 1
  done <<<"$builds")" || return 1
  e2e="$(git ls-files -- 'e2e/*_test.go' ':!e2e/integration')" || return 1
  printf '%s\n' "$skips" "$manual" "$e2e" | sed -e '/^$/d' -e 's#/[^/]*$##' | LC_ALL=C sort -u
}

# whole — every package of skipped_dirs, with its module and its import path.
whole() {
  local dirs="$1" modules="" mod modpath dir best
  modules="$(bash "$root/scripts/ci/go-modules.sh")"
  while IFS= read -r dir; do
    [ -n "$dir" ] || continue
    best=.
    while IFS= read -r mod; do
      [ "$mod" = . ] && continue
      case "$dir/" in
        "$mod"/*) if [ "$best" = . ] || [ "${#mod}" -gt "${#best}" ]; then best="$mod"; fi ;;
      esac
    done <<<"$modules"
    modpath="$(awk '!done && $1 == "module" { print $2; done = 1 }' "$root/$best/go.mod")"
    if [ "$best" = . ]; then
      printf '%s\t%s\t%s\n' "$best" "$modpath/$dir" "$dir"
    elif [ "$best" = "$dir" ]; then
      printf '%s\t%s\t%s\n' "$best" "$modpath" "$dir"
    else
      printf '%s\t%s\t%s\n' "$best" "$modpath/${dir#"$best"/}" "$dir"
    fi
  done <<<"$dirs"
}

tests() {
  local dirs
  if ! dirs="$(skipped_dirs)"; then
    echo "go-alone: the search for the tests Bazel skips failed" >&2
    return 1
  fi
  if [ -z "$dirs" ]; then
    echo "go-alone: no package found whose tests Bazel skips: the search is broken" >&2
    return 1
  fi
  if [ "$1" = - ] || [ -s "$1" ]; then
    whole "$dirs"
  fi
}

build() {
  local modules="" mod fail=0
  if [ "$1" = - ]; then
    modules="$(bash "$root/scripts/ci/go-modules.sh")"
  else
    modules="$(cut -f1 "$1" | LC_ALL=C sort -u)"
  fi
  if [ -z "$modules" ]; then
    echo "go-alone: no module in scope"
    return 0
  fi
  while IFS= read -r mod; do
    echo "::group::$mod"
    if (cd "$root/$mod" && GOWORK=off go build ./... && GOWORK=off go vet ./...); then
      echo "ok"
    else
      echo "::error::$mod fails to build without the workspace, or its tests to compile: does its go.mod require what it imports?"
      fail=1
    fi
    echo "::endgroup::"
  done <<<"$modules"
  return "$fail"
}

[ "$#" -eq 2 ] || usage
if [ "$2" != - ] && { [ ! -r "$2" ] || [ -d "$2" ]; }; then
  echo "go-alone: cannot read the scope file '$2'" >&2
  exit 1
fi
case "$1" in
  build) build "$2" ;;
  tests) tests "$2" ;;
  *) usage ;;
esac
