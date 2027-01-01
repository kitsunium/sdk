#!/usr/bin/env bats
# BATS tests for a release cut after a passage (ADR 0283): `main` receives one
# merge of `develop`, and the size of each module comes from the pull requests
# that merge brought — not from the passage, whose commit is the only one the
# first-parent walk of `main` sees. The label of a pull request still sizes only
# the modules it touched, a pull request merged straight to `main` is read as
# before, and a contributor's own commits are never asked about.
#
# GitHub is the stub of test-helpers.bash; `develop` is built with real merges.

load test-helpers

g() { git -c core.hooksPath="$NOHOOKS" "$@"; }

need_toolchain() {
  if ! command -v go >/dev/null 2>&1 || ! command -v jq >/dev/null 2>&1; then skip "go/jq absent"; fi
}

setup() {
  NOHOOKS="$BATS_TEST_TMPDIR/nohooks"
  REPO="$BATS_TEST_TMPDIR/repo"
  mkdir -p "$NOHOOKS" "$REPO"
  cd "$REPO"
  g init -q -b main
  g config maintenance.auto false
  g config user.email "ci@example.invalid"
  g config user.name "ci"
  mkdir -p framework/app internal/kernel/x pkg/v1/data pkg/v1/net docs
  printf 'module github.com/kitsunium/sdk\n\ngo 1.27\n' >go.mod
  for m in internal pkg/v1/data pkg/v1/net; do
    printf 'module github.com/kitsunium/sdk/%s\n\ngo 1.27\n' "$m" >"$m/go.mod"
  done
  echo "package app" >framework/app/app.go
  echo "package x" >internal/kernel/x/x.go
  echo "package data" >pkg/v1/data/data.go
  echo "package net" >pkg/v1/net/net.go
  printf 'go 1.27\n\nuse (\n\t.\n\t./internal\n\t./pkg/v1/data\n\t./pkg/v1/net\n)\n' >go.work
  g add -A
  g commit -q --no-verify -m "the layout"
  CB="$BATS_TEST_DIRNAME/compute-bumps.sh"
  CT="$BATS_TEST_DIRNAME/cut-tags.sh"
  NOTES="$BATS_TEST_DIRNAME/release-notes.sh"
  install_gh_stub
  release v0.20.0 internal/v0.1.0 pkg/v1/data/v0.1.0 pkg/v1/net/v0.1.0
  g branch develop
}

# release <tag…> — a release commit made off HEAD, as cut-tags.sh makes one.
release() {
  local rel t
  rel="$(g commit-tree "HEAD^{tree}" -p "$(g rev-parse HEAD)" -m "release")"
  for t in "$@"; do g tag -a "$t" -m "$t" "$rel"; done
}

# pull <n> <head> <base> [label…] — GitHub's answer for the commit at HEAD: the
# merged pull request <n>, from <head> (`fork:<branch>` for a fork's) to <base>.
# A second call for the same commit adds to the answer, as GitHub names every
# pull request that holds a commit.
pull() {
  local n="$1" head="$2" base="$3" repo="kitsunium/sdk" file
  shift 3
  case "$head" in fork:*) repo="someone/sdk" head="${head#fork:}" ;; esac
  file="$GH_FIXTURES/commits_$(g rev-parse HEAD)_pulls.json"
  [ -f "$file" ] || echo '[]' >"$file"
  # The commit at HEAD is the pull request's own merge unless OWN=false.
  jq --argjson own "${OWN:-true}" --arg sha "$(g rev-parse HEAD)" --argjson n "$n" --arg h "$head" --arg b "$base" --arg r "$repo" \
    '. + [{number: $n, merge_commit_sha: (if $own then $sha else null end), title: "pull \($n)", body: "Override:\nKITSUNIUM_NET_ENGINE=epoll", merged_at: "2026-12-28T00:00:00Z",
       head: {ref: $h, repo: {full_name: $r}}, base: {ref: $b, repo: {full_name: "kitsunium/sdk"}},
       labels: ($ARGS.positional | map({name: .}))}]' --args "$@" <"$file" >"$file.new"
  mv "$file.new" "$file"
}

# land <n> <base> <file> [label…] — pull request <n>, one contributor commit
# touching <file>, merged into <base> with a merge commit. CONTRIB is that
# commit, which nothing may ask GitHub about.
land() {
  local n="$1" base="$2" file="$3"
  shift 3
  g checkout -q -b "topic-$n" "$base"
  echo "// $n" >>"$file"
  g add -A
  g commit -q --no-verify -m "feat: contributor work $n" -m "${BODY:-}"
  CONTRIB="$(g rev-parse HEAD)"
  g checkout -q "$base"
  g merge -q --no-ff --no-verify -m "Merge pull request #$n" "topic-$n"
  pull "$n" "topic-$n" "$base" "$@"
}

# pass <n> [label…] — the passage: `develop` merged into `main`.
pass() {
  local n="$1"
  shift
  g checkout -q main
  g merge -q --no-ff --no-verify -m "Merge pull request #$n from kitsunium/develop" -m "${BODY:-}" develop
  pull "$n" develop main "$@"
}

# promote <n> <commit> [label…] — the passage as the promotion command makes it:
# the App opens it from `promote/<12 characters of the commit>`, a branch that
# never moves, while develop goes on.
promote() {
  local n="$1" sha="$2" head
  shift 2
  head="promote/$(g rev-parse "$sha" | cut -c1-12)"
  g branch "$head" "$sha"
  g checkout -q main
  g merge -q --no-ff --no-verify -m "Merge pull request #$n from kitsunium/$head" "$head"
  pull "$n" "$head" main "$@"
}

cut_release() { run bash -c "'$CB' | '$CT' --dry-run"; }

would_tag() { awk -F'would tag: ' '/would tag: / { print $2 }' <<<"$output"; }

asked() { grep -c "$1" "$GH_FIXTURES/calls.log" || true; }

@test "passage: the label of a pull request merged into develop sizes the release" {
  need_toolchain
  land 10 develop pkg/v1/data/data.go release:minor
  contributor="$CONTRIB"
  land 11 develop pkg/v1/data/data.go
  pass 20
  cut_release
  [ "$status" -eq 0 ]
  [ "$(would_tag)" = "pkg/v1/data/v0.2.0" ]
  [[ "$output" == *"size minor for pkg/v1/data — label release:minor on #10"* ]]
  [[ "$output" == *"passage #20"* ]]
  # The walk stops at develop's own commits.
  [ "$(asked "$contributor")" = 0 ]
}

@test "passage: a label sizes only the modules its pull request touched" {
  need_toolchain
  land 10 develop pkg/v1/data/data.go release:minor
  land 11 develop pkg/v1/net/net.go release:patch
  pass 20
  cut_release
  [ "$status" -eq 0 ]
  [ "$(would_tag)" = "pkg/v1/data/v0.2.0 pkg/v1/net/v0.1.1" ]
}

@test "passage: the strongest label wins, whatever the order of the merges" {
  need_toolchain
  land 10 develop pkg/v1/data/data.go release:major
  land 11 develop pkg/v1/data/data.go release:minor
  pass 20
  cut_release
  [ "$status" -eq 0 ]
  [ "$(would_tag)" = "pkg/v1/data/v1.0.0" ]
}

@test "passage: a pull request squashed into develop is read too" {
  need_toolchain
  g checkout -q develop
  echo "// squashed" >>pkg/v1/data/data.go
  g commit -aq --no-verify -m "feat(data): squashed (#12)"
  pull 12 topic-12 develop release:minor
  pass 20
  cut_release
  [ "$(would_tag)" = "pkg/v1/data/v0.2.0" ]
}

@test "passage: what an earlier release published is not sized again" {
  need_toolchain
  land 10 develop pkg/v1/data/data.go release:minor
  pass 20
  release pkg/v1/data/v0.2.0
  # develop is not moved: main's merge commit is in none of its history.
  land 11 develop pkg/v1/data/data.go
  pass 21
  cut_release
  [ "$status" -eq 0 ]
  [ "$(would_tag)" = "pkg/v1/data/v0.2.1" ]
}

@test "passage: a pull request merged straight to main, then brought back to develop, is read once, on main" {
  need_toolchain
  land 30 main pkg/v1/net/net.go release:minor
  g checkout -q develop
  g merge -q --no-ff --no-verify -m "Merge branch 'main' into develop" main
  land 10 develop pkg/v1/data/data.go
  pass 20
  cut_release
  [ "$status" -eq 0 ]
  [ "$(would_tag)" = "pkg/v1/data/v0.1.1 pkg/v1/net/v0.2.0" ]
}

@test "passage: a request in develop with no label is refused, naming its pull request" {
  need_toolchain
  g checkout -q develop
  echo "// asks" >>pkg/v1/data/data.go
  g commit -aq --no-verify -m "feat(data): asks" -m "Release-bump: minor"
  pull 13 topic-13 develop
  pass 20
  cut_release
  [ "$status" -eq 65 ]
  [[ "$output" == *"#13 carries no release label"* ]]
  [[ "$output" != *"would tag"* ]]
}

# GitHub may name the passage beside the pull request that brought a commit of
# develop: the passage is then no second opinion on that commit's size.
@test "passage: the passage named beside a pull request of develop does not size it" {
  need_toolchain
  land 10 develop pkg/v1/data/data.go release:minor
  OWN=false pull 20 develop main
  pass 20
  cut_release
  [ "$status" -eq 0 ]
  [ "$(would_tag)" = "pkg/v1/data/v0.2.0" ]
}

# The command promotes a fixed commit of develop, not the branch. Read as an
# ordinary pull request, such a passage carries no label: every release it cut
# would be a silent patch.
@test "passage: a promotion of a fixed commit is sized by the pull requests it brings" {
  need_toolchain
  base="$(g rev-parse main)"
  land 10 develop pkg/v1/data/data.go release:minor
  contributor="$CONTRIB"
  land 11 develop pkg/v1/net/net.go
  tip="$(g rev-parse develop)"
  # Merged into develop once the promotion was open: not part of it.
  land 12 develop pkg/v1/net/net.go release:major
  promote 20 "$tip"
  cut_release
  [ "$status" -eq 0 ]
  [ "$(would_tag)" = "pkg/v1/data/v0.2.0 pkg/v1/net/v0.1.1" ]
  [[ "$output" == *"passage #20"* ]]
  [ "$(asked "$contributor")" = 0 ]
  run bash "$NOTES" pulls "$base..HEAD"
  [ "$(jq -c 'map(.number)' <<<"$output")" = "[10,11,20]" ]
}

@test "passage: what one promotion published is not sized again by the next" {
  need_toolchain
  land 10 develop pkg/v1/data/data.go release:minor
  promote 20 develop
  release pkg/v1/data/v0.2.0
  land 11 develop pkg/v1/data/data.go
  promote 21 develop
  cut_release
  [ "$status" -eq 0 ]
  [ "$(would_tag)" = "pkg/v1/data/v0.2.1" ]
}

@test "passage: a release label on a promotion is refused" {
  need_toolchain
  land 10 develop pkg/v1/data/data.go
  promote 20 develop release:minor
  cut_release
  [ "$status" -eq 65 ]
  [[ "$output" == *"passage #20"* ]]
}

# And the other way round: main brought back to develop by a pull request holds
# the passage's merge commit too. Read as that pull request's, the passage would
# not be opened and its release would be a silent patch.
@test "passage: another pull request that holds the passage's merge does not hide it" {
  need_toolchain
  base="$(g rev-parse main)"
  land 10 develop pkg/v1/data/data.go release:minor
  pass 20
  OWN=false pull 21 main develop
  cut_release
  [ "$status" -eq 0 ]
  [ "$(would_tag)" = "pkg/v1/data/v0.2.0" ]
  run bash "$NOTES" pulls "$base..HEAD"
  [ "$(jq -c 'map(.number)' <<<"$output")" = "[10,20,21]" ]
}

# A label on the passage would size every module it carries at once, or be
# dropped in silence. It is refused, and --bump stays the way to size them all.
@test "passage: a release label or a request on the passage itself is refused" {
  need_toolchain
  land 10 develop pkg/v1/data/data.go
  pass 20 release:minor
  cut_release
  [ "$status" -eq 65 ]
  [[ "$output" == *"#20"* ]]
  [[ "$output" == *"passage"* ]]
  run bash -c "echo pkg/v1/data | '$CT' --dry-run --bump=minor"
  [ "$status" -eq 0 ]
  [ "$(would_tag)" = "pkg/v1/data/v0.2.0" ]
}

@test "passage: a request in the passage's message is refused" {
  need_toolchain
  land 10 develop pkg/v1/data/data.go
  BODY="Release-bump: minor" pass 20
  cut_release
  [ "$status" -eq 65 ]
  [[ "$output" == *"passage #20"* ]]
}

@test "passage: squashed into main, it hides its pull requests and is refused" {
  need_toolchain
  land 10 develop pkg/v1/data/data.go release:minor
  g checkout -q main
  g merge -q --squash develop
  g commit -q --no-verify -m "develop (#20)"
  pull 20 develop main
  cut_release
  [ "$status" -eq 65 ]
  [[ "$output" == *"merge commit"* ]]
}

# A fork may name its branch `develop`: that pull request is a contribution, and
# its commits are the contributor's.
@test "passage: a fork's develop is a contribution, never descended into" {
  need_toolchain
  land 10 develop pkg/v1/data/data.go release:minor
  g checkout -q main
  g merge -q --no-ff --no-verify -m "Merge pull request #40" develop
  pull 40 fork:develop main
  cut_release
  [ "$status" -eq 0 ]
  [ "$(would_tag)" = "pkg/v1/data/v0.1.1" ]
  [ "$(asked "$(g rev-parse develop)")" = 0 ]
}

@test "passage: a fork's promote/ branch is a contribution too" {
  need_toolchain
  land 10 develop pkg/v1/data/data.go release:minor
  g checkout -q main
  g merge -q --no-ff --no-verify -m "Merge pull request #40" develop
  pull 40 "fork:promote/$(g rev-parse develop | cut -c1-12)" main
  cut_release
  [ "$status" -eq 0 ]
  [ "$(would_tag)" = "pkg/v1/data/v0.1.1" ]
}

@test "passage: a lookup of a develop commit that fails refuses the size" {
  need_toolchain
  land 10 develop pkg/v1/data/data.go release:minor
  : >"$GH_FIXTURES/commits_$(g rev-parse HEAD)_pulls.fail"
  pass 20
  cut_release
  [ "$status" -eq 65 ]
}

# The release notes read the same pull requests: the default a network change
# declares is on the pull request merged into develop.
@test "release-notes pulls: the pull requests a range brought to main, those of develop included" {
  base="$(g rev-parse main)"
  land 10 develop pkg/v1/net/net.go net:default-change
  contributor="$CONTRIB"
  land 11 develop docs/x.md
  pass 20
  land 30 main pkg/v1/net/net.go
  run bash "$NOTES" pulls "$base..HEAD"
  [ "$status" -eq 0 ]
  [ "$(jq -c 'map(.number)' <<<"$output")" = "[10,11,20,30]" ]
  [ "$(asked "$contributor")" = 0 ]
  printf '%s\n' "$output" >"$BATS_TEST_TMPDIR/prs.json"
  run bash "$NOTES" default-changes "$BATS_TEST_TMPDIR/prs.json"
  [[ "$output" == *"#10 pull 10"* ]]
  [[ "$output" == *"KITSUNIUM_NET_ENGINE=epoll"* ]]
  run bash "$NOTES" pulls "$base..HEAD~99"
  [ "$status" -eq 1 ]
}

@test "release-notes pulls: a lookup that fails is a failure, never fewer pull requests" {
  base="$(g rev-parse main)"
  land 10 develop pkg/v1/net/net.go net:default-change
  : >"$GH_FIXTURES/commits_$(g rev-parse HEAD)_pulls.fail"
  pass 20
  run bash "$NOTES" pulls "$base..HEAD"
  [ "$status" -eq 1 ]
}

@test "release-notes: the workflow reads the pull requests through pulls" {
  run grep -F 'bash scripts/release/release-notes.sh pulls "$base..$MAIN_SHA" >/tmp/release-prs.json' "$BATS_TEST_DIRNAME/../../.github/workflows/sdk-release.yml"
  [ "$status" -eq 0 ]
}
