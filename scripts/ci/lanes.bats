#!/usr/bin/env bats
# The two lanes (ADR 0287): quick.yml runs, on a pull request to develop, what the
# change reaches of checks.yml; bazel-ci.yml runs everything, once, on a
# promotion. What one file says and another repeats is compared here, with what
# decides that a job is left out: .github/select, scripts/ci/go-alone.sh,
# scripts/ci/proved-tree.sh.
#
# Run on EVERY pull request, by its own step of shell-gates: a table that misses
# a file could otherwise skip the test that says so.

setup() {
  CI_DIR="$BATS_TEST_DIRNAME"
  REPO_ROOT="$(cd "$CI_DIR/../.." && pwd)"
  WF="$REPO_ROOT/.github/workflows"
  WORK="$BATS_TEST_TMPDIR/work"
  mkdir -p "$WORK"
}

g() { git -c core.hooksPath=/dev/null -c user.name=ci -c user.email=ci@example.invalid "$@"; }

# jobs_of FILE — the ids of its jobs, sorted.
jobs_of() { sed -n '/^jobs:/,$s/^  \([a-z][a-z0-9-]*\):$/\1/p' "$1" | sort; }

# job JOB FILE — the lines of one job.
job() { awk -v j="  $1:" '/^  [a-z][a-z0-9-]*:$/ { on = ($0 == j) } on' "$2"; }

# needs_of JOB FILE — the jobs it waits for, sorted.
needs_of() { job "$1" "$2" | sed -n 's/^    needs: \[\(.*\)\]$/\1/p' | tr -d ' ' | tr ',' '\n' | sort; }

# judge FILE JOB NEEDS — the last command of a summary, on these needs.
judge() {
  job "$2" "$1" | awk '/^        run: / { on = 1; sub(/^        run: \|?/, "") } on { sub(/^          /, ""); print }' >"$WORK/judge.sh"
  [ -s "$WORK/judge.sh" ]
  NEEDS="$3" run bash "$WORK/judge.sh"
}

# ── the two files ───────────────────────────────────────────────────────────

@test "the policy names the two lanes, and both call checks.yml, the promotion whole" {
  [ "$(jq -r '.quick, .full, .promotion_checks[]' "$REPO_ROOT/.github/flow-policy.json" | tr '\n' ' ')" = \
    ".github/workflows/quick.yml .github/workflows/bazel-ci.yml ci-main " ]
  job checks "$WF/quick.yml" | grep -qxF '    uses: ./.github/workflows/checks.yml'
  job checks "$WF/bazel-ci.yml" | grep -qxF '    uses: ./.github/workflows/checks.yml'
  job checks "$WF/bazel-ci.yml" | grep -qxF '      full: true'
  run grep -c '^      full:' <(job checks "$WF/quick.yml")
  [ "$output" = 0 ]
}

@test "the verdict of checks.yml waits for every other job, and reads each" {
  [ "$(needs_of verdict "$WF/checks.yml")" = "$(jobs_of "$WF/checks.yml" | grep -vx verdict)" ]
  while read -r j; do
    job verdict "$WF/checks.yml" | grep -qF "needs.$j.result" || { echo "$j is not judged"; return 1; }
  done < <(needs_of verdict "$WF/checks.yml")
}

@test "the summary of each lane waits for every other job" {
  [ "$(needs_of ci-develop "$WF/quick.yml")" = "$(jobs_of "$WF/quick.yml" | grep -vx ci-develop)" ]
  [ "$(needs_of ci-main "$WF/bazel-ci.yml")" = "$(jobs_of "$WF/bazel-ci.yml" | grep -vx ci-main)" ]
}

@test "ci-develop is red on a skipped, failed or cancelled job, a draft included" {
  judge "$WF/quick.yml" ci-develop '{"checks":{"result":"success"},"bazel":{"result":"success"}}'
  [ "$status" -eq 0 ]
  for r in skipped failure cancelled; do
    judge "$WF/quick.yml" ci-develop '{"checks":{"result":"'$r'"},"bazel":{"result":"success"}}'
    [ "$status" -ne 0 ] || { echo "$r passed"; return 1; }
  done
}

@test "ci-main takes a skipped job on a proved tree alone, and never a red one" {
  needs() { # proved, result of checks, result of the guard
    printf '{"promotion":{"result":"%s","outputs":{}},"proved":{"result":"success","outputs":{"proved":"%s"}},"checks":{"result":"%s","outputs":{}},"net":{"result":"%s","outputs":{}}}' \
      "${3:-success}" "$1" "$2" "$2"
  }
  judge "$WF/bazel-ci.yml" ci-main "$(needs false success)"
  [ "$status" -eq 0 ]
  judge "$WF/bazel-ci.yml" ci-main "$(needs true skipped)"
  [ "$status" -eq 0 ]
  for args in "false skipped" "'' skipped" "false failure" "true failure" "true cancelled" "true skipped failure" "true skipped skipped"; do
    eval "set -- $args"
    judge "$WF/bazel-ci.yml" ci-main "$(needs "$@")"
    [ "$status" -ne 0 ] || { echo "$args passed"; return 1; }
  done
  # The guard failed: the job that says proved was skipped, and gives no output.
  judge "$WF/bazel-ci.yml" ci-main '{"promotion":{"result":"failure","outputs":{}},"proved":{"result":"skipped","outputs":{}},"checks":{"result":"skipped","outputs":{}}}'
  [ "$status" -ne 0 ]
}

@test "every job of the promotion but its first two and its summary is skipped on a proved tree" {
  while read -r j; do
    case "$j" in promotion | proved | ci-main) continue ;; esac
    job "$j" "$WF/bazel-ci.yml" | grep -qxF "    if: \${{ needs.proved.outputs.proved != 'true' }}" || { echo "$j"; return 1; }
    job "$j" "$WF/bazel-ci.yml" | grep -qxF '    needs: [promotion, proved]' || { echo "$j"; return 1; }
  done < <(jobs_of "$WF/bazel-ci.yml")
}

@test "every red blocks, in both lanes and in what they call" {
  run grep -n '^ *continue-on-error:' "$WF"/{quick,checks,bazel-ci,e2e-cross,net-kernel-gate}.yml
  [ "$status" -eq 1 ] || { echo "$output"; return 1; }
}

# The promotion command reads the quick run of develop's last pull request, and a
# release the run of the promotion: purged, neither can be found again.
@test "no workflow can delete a run" {
  run grep -nE '^ +actions: write|permissions: write-all' "$WF"/*.yml
  [ "$status" -eq 1 ] || { echo "$output"; return 1; }
}

@test "cache-warm.yml writes the cache checks.yml reads, and a pull request writes none" {
  key="$(grep -h '^          disk-cache: ' "$WF/checks.yml")"
  [ -n "$key" ]
  [ "$key" = "$(grep -h '^          disk-cache: ' "$WF/cache-warm.yml")" ]
  grep -qxF "          cache-save: \${{ github.event_name != 'pull_request' }}" "$WF/checks.yml"
}

# ── .github/select ──────────────────────────────────────────────────────────

# reaches GATE PATH — whether the table's line of GATE names PATH. The two shapes
# this table uses: `dir/**`, and a name without a slash, at any depth.
reaches() {
  local p
  while read -r p; do
    case "$p" in
      */'**') [[ "$2" == "${p%'**'}"* ]] && return 0 ;;
      */*) [ "$2" = "$p" ] && return 0 ;;
      *) [ "${2##*/}" = "$p" ] && return 0 ;;
    esac
  done < <(sed 's/#.*//' "$REPO_ROOT/.github/select" | awk -v g="$1" '$1 == g { for (i = 2; i <= NF; i++) print $i }')
  return 1
}

@test "select: the table holds the gates the scope job reads, and names no file that is gone" {
  [ "$(sed 's/#.*//' "$REPO_ROOT/.github/select" | awk 'NF { print $1 }' | sort -u | tr '\n' ' ')" = "docs go shell " ]
  job scope "$WF/checks.yml" | grep -qxF '          for gate in shell docs; do'
  while read -r p; do
    [ -e "$REPO_ROOT/$p" ] || { echo "$p"; return 1; }
  done < <(sed 's/#.*//' "$REPO_ROOT/.github/select" | awk '{ for (i = 2; i <= NF; i++) print $i }' | sed 's#/\*\*.*##' | grep -v '[*]')
}

# A suite names a file of this repository from its root, or from its own folder.
@test "select: changing a file a BATS suite reads starts the suites" {
  cd "$REPO_ROOT"
  n=0
  while read -r p; do
    [ -e "$p" ] || continue
    reaches shell "$p" || { echo "a suite reads $p"; return 1; }
    n=$((n + 1))
  done < <(git grep -hoE '\$\{?(REPO_ROOT|root)\}?"?/[A-Za-z0-9_./-]+' -- 'scripts/**.bats' 'scripts/**.bash' | sed 's#^[^/]*/##' | sort -u)
  [ "$n" -ge 10 ]
  # And what the scripts they run read: the census of BUILD files and labels.
  reaches shell internal/kernel/errs/BUILD.bazel
  reaches shell scripts/release/lib/release-size.sh
  ! reaches shell internal/kernel/errs/errs.go
}

# The verdict refuses a skipped lane on any plan but a scoped one.
@test "gates: only a scoped plan leaves one out, and never one the table names" {
  job scope "$WF/checks.yml" | awk '
    /^      - name: gates — run or skip$/ { step = 1; next }
    step && /^      - / { exit }
    step && /^        run: \|$/ { on = 1; next }
    on { sub(/^          /, ""); print }' >"$WORK/gates.sh"
  [ -s "$WORK/gates.sh" ]
  gates() { GITHUB_OUTPUT="$WORK/out" MODE="$1" JOBS="$2" run bash "$WORK/gates.sh"; }
  for mode in full fallback ""; do
    gates "$mode" '["shell","go"]'
    [ "$output" = $'shell=run\ndocs=run' ] || { echo "'$mode': $output"; return 1; }
  done
  gates scoped '["shell","go"]'
  [ "$output" = $'shell=run\ndocs=skip' ]
  gates scoped '["docs"]'
  [ "$output" = $'shell=skip\ndocs=run' ]
  # The step reads the plan, so it comes after it.
  job scope "$WF/checks.yml" | grep -qxF '          MODE: ${{ steps.plan.outputs.mode }}'
  [ "$(job scope "$WF/checks.yml" | grep -E '^        id: (plan|gates)$' | tr -d ' \n')" = "id:planid:gates" ]
}

# ── go-alone.sh ─────────────────────────────────────────────────────────────

@test "go-alone: what Bazel leaves out is found in the sources" {
  run bash "$CI_DIR/go-alone.sh" tests -
  [ "$status" -eq 0 ]
  for d in framework/app framework/internal/app internal/service/observe/logger pkg/v1/data/codec/json tools/genindex e2e/checks e2e; do
    awk -F'\t' -v d="$d" '$3 == d { f = 1 } END { exit !f }' <<<"$output" || { echo "$d is missing"; return 1; }
  done
  # Its Docker suites run nowhere, and the bazel job names the others.
  [[ "$output" != *"e2e/integration"* ]]
  grep -qF './integration/config/... ./integration/consensus/transform' <(job bazel "$WF/checks.yml")
  # A benchmark tagged manual is no test.
  [[ "$output" != *$'\tinternal/service/app/consensus'* ]]
  # Every line names a package of the module it is run in.
  while IFS=$'\t' read -r mod path dir; do
    [ -f "$REPO_ROOT/$mod/go.mod" ] && [ -d "$REPO_ROOT/$dir" ] || { echo "$dir"; return 1; }
    [ "$path" = "github.com/kitsunium/sdk/$dir" ] || { echo "$path is not $dir"; return 1; }
  done <<<"$output"
}

# alone_fixture — two modules, one test that skips under Bazel, one that does not.
alone_fixture() {
  mkdir -p "$WORK/repo/scripts/ci" "$WORK/repo/fam/skips" "$WORK/repo/fam/runs" "$WORK/repo/made" "$WORK/bin"
  cd "$WORK/repo"
  cp "$CI_DIR/go-alone.sh" "$CI_DIR/go-modules.sh" scripts/ci/
  printf 'module example.com/sdk\n' >go.mod
  printf 'module example.com/sdk/fam\n' >fam/go.mod
  printf 'package skips\n\nfunc TestX(t *testing.T) { t.Skip("under Bazel: no tree") }\n' >fam/skips/x_test.go
  printf 'package runs\n' >fam/runs/x_test.go
  printf 'go_test(\n    name = "made_test",\n    tags = ["manual"],  # keep\n)\n' >made/BUILD.bazel
  g init -q
  g add -A
  g commit -q -m "chore: the layout"
}

@test "go-alone: a test that starts to skip under Bazel is found, and all run for one package reached" {
  alone_fixture
  run bash scripts/ci/go-alone.sh tests -
  [ "$status" -eq 0 ]
  [ "$output" = $'fam\texample.com/sdk/fam/skips\tfam/skips\n.\texample.com/sdk/made\tmade' ]
  printf 'fam\texample.com/sdk/fam/runs\tfam/runs\nfam\texample.com/sdk/fam/skips\tfam/skips\n' >"$WORK/affected"
  run bash scripts/ci/go-alone.sh tests "$WORK/affected"
  [ "$output" = $'fam\texample.com/sdk/fam/skips\tfam/skips\n.\texample.com/sdk/made\tmade' ]
  # Such a test may walk a folder: a package it does not import starts it too.
  printf 'fam\texample.com/sdk/fam/runs\tfam/runs\n' >"$WORK/affected"
  run bash scripts/ci/go-alone.sh tests "$WORK/affected"
  [ "${#lines[@]}" -eq 2 ]
  : >"$WORK/none"
  run bash scripts/ci/go-alone.sh tests "$WORK/none"
  [ "$status" -eq 0 ]
  [ -z "$output" ]
}

@test "go-alone: an unreadable scope, an empty search and a bad usage are failures, never an empty answer" {
  alone_fixture
  run bash scripts/ci/go-alone.sh tests "$WORK/absent"
  [ "$status" -eq 1 ]
  run bash scripts/ci/go-alone.sh build "$WORK/absent"
  [ "$status" -eq 1 ]
  run bash scripts/ci/go-alone.sh tests
  [ "$status" -eq 64 ]
  # One search fails and the others answer: a shorter list is no answer.
  real="$(command -v git)"
  for broken in grep ls-files; do
    printf '#!/usr/bin/env bash\n[ "$1" != %s ] || exit 128\nexec "%s" "$@"\n' "$broken" "$real" >"$WORK/bin/git"
    chmod +x "$WORK/bin/git"
    PATH="$WORK/bin:$PATH" run bash scripts/ci/go-alone.sh tests -
    [ "$status" -eq 1 ] || { echo "$broken: $output"; return 1; }
  done
  g rm -rq fam/skips made
  run bash scripts/ci/go-alone.sh tests -
  [ "$status" -eq 1 ]
}

@test "go-alone: every module reached is built and vetted without the workspace, and one failure is enough" {
  alone_fixture
  printf '#!/usr/bin/env bash\necho "$GOWORK $(basename "$PWD") $*" >>"%s/go.log"\n[ "$(basename "$PWD")" != "${BREAKS:-}" ]\n' "$WORK" >"$WORK/bin/go"
  chmod +x "$WORK/bin/go"
  export PATH="$WORK/bin:$PATH"
  run bash scripts/ci/go-alone.sh build -
  [ "$status" -eq 0 ]
  [ "$(cat "$WORK/go.log")" = "off repo build ./...
off repo vet ./...
off fam build ./...
off fam vet ./..." ]
  BREAKS=repo run bash scripts/ci/go-alone.sh build -
  [ "$status" -eq 1 ]
  [[ "$output" == *"::error::. fails to build without the workspace"* ]]
  # The other module was built all the same.
  [ "$(grep -c 'fam vet' "$WORK/go.log")" = 2 ]
}

# What such a test reads outside its package must bring it into scope: either a
# change of the file runs everything, or scope.sh's table names the reader.
@test "go-alone: a file one of these tests reads outside its package brings it into scope" {
  cd "$REPO_ROOT"
  bash "$CI_DIR/go-alone.sh" tests - | cut -f3 >"$WORK/dirs"
  bash "$CI_DIR/scope.sh" rules >"$WORK/rules"
  run python3 -I - "$WORK/dirs" "$WORK/rules" <<'PY'
import os, re, subprocess, sys
dirs = open(sys.argv[1]).read().split("\n")[:-1]
rules, section = {}, ""
for line in open(sys.argv[2]).read().splitlines():
    if line.startswith("# "):
        section = line[2:]
    elif line:
        rules.setdefault(section, []).append(line.split("\t"))
seen, wrong = 0, []
for d in dirs:
    for name in sorted(os.listdir(d)):
        if not name.endswith("_test.go"):
            continue
        for line in open(os.path.join(d, name), encoding="utf-8"):
            if line.lstrip().startswith("//"):
                continue
            for text in re.findall(r'"((?:\.\./)+[^"]*)"', line):
                path = os.path.normpath(os.path.join(d, text))
                if not os.path.isfile(path) or path.startswith(d + "/"):
                    continue
                seen += 1
                if any(re.search(r[0], path) for r in rules["fallback"]):
                    continue
                if not any(re.search(r[0], path) and d in r[1].split() for r in rules["readers"]):
                    wrong.append(f"{d}/{name} reads {path}")
print("\n".join(wrong) or f"{seen} read(s) covered")
sys.exit(bool(wrong) or seen < 3)
PY
  [ "$status" -eq 0 ] || { echo "$output"; return 1; }
}

# ── proved-tree.sh ──────────────────────────────────────────────────────────

# promoted — main and develop, and a promotion of develop's tip merged into main.
# HEAD is the merge; $TIP the promoted commit. GitHub answers $WORK/runs.
promoted() {
  mkdir -p "$WORK/repo"
  cd "$WORK/repo"
  g init -q -b main
  echo a >a
  g add a
  g commit -q -m "feat: a"
  g checkout -q -b develop
  echo b >b
  g add b
  g commit -q -m "feat: b"
  TIP="$(g rev-parse HEAD)"
  g checkout -q main
  g merge -q --no-ff -m "Merge pull request #1" develop
  cat >"$WORK/gh" <<SH
#!/usr/bin/env bash
echo "\$2" >>"$WORK/asked"
[ -f "$WORK/runs" ] || exit 1
while [ "\$1" != --jq ]; do shift; done
jq -r "\$2" "$WORK/runs"
SH
  chmod +x "$WORK/gh"
  export PROVED_GH="$WORK/gh" GITHUB_REPOSITORY=o/r
}

# ran CONCLUSION BRANCH [HEAD_REPO] [SHA] — one run of the promotion's workflow.
ran() {
  jq -n --arg c "$1" --arg b "$2" --arg r "${3:-o/r}" --arg s "${4:-$TIP}" \
    '{workflow_runs: [{conclusion: $c, head_branch: $b, head_sha: $s, head_repository: {full_name: $r}, repository: {full_name: "o/r"}}]}' >"$WORK/runs"
}

proved() { run --separate-stderr bash "$CI_DIR/proved-tree.sh" "${1:-push}" "$(g rev-parse HEAD)"; }

@test "proved: a promotion that was green, landed as it was tested" {
  bats_require_minimum_version 1.5.0
  promoted
  ran success promote/0123456789ab
  proved
  [ "$status" -eq 0 ]
  [ "$output" = proved=true ]
  grep -qF "head_sha=$TIP&event=pull_request&status=success" "$WORK/asked"
}

@test "proved: anything but a green promotion of this repository runs everything" {
  bats_require_minimum_version 1.5.0
  promoted
  for args in "failure promote/x" "success topic" "success promote/x fork/r" "success promote/x o/r 0000"; do
    # shellcheck disable=SC2086 # words
    ran $args
    proved
    [ "$status" -eq 0 ] && [ "$output" = proved=false ] || { echo "$args: $output"; return 1; }
  done
  # GitHub does not answer: a question is never an error, and never a yes.
  rm "$WORK/runs"
  proved
  [ "$status" -eq 0 ]
  [ "$output" = proved=false ]
}

@test "proved: a tree main changed, a commit that is no merge, and another event run everything" {
  bats_require_minimum_version 1.5.0
  promoted
  ran success promote/x
  for event in schedule workflow_dispatch pull_request; do
    proved "$event"
    [ "$output" = proved=false ]
  done
  # main holds something develop lacks: the merge is a tree nobody tested.
  g reset -q --hard HEAD^1
  echo c >c
  g add c
  g commit -q -m "fix: c"
  proved
  [ "$output" = proved=false ]
  g merge -q --no-ff -m "Merge pull request #2" develop
  proved
  [ "$output" = proved=false ]
  [ ! -f "$WORK/asked" ]
  run bash "$CI_DIR/proved-tree.sh" push
  [ "$status" -eq 64 ]
}
