#!/usr/bin/env bats
# BATS tests for the network engines' merge gate (plan P8-infra): its path
# filter (net-gate-paths.sh) in throwaway repositories, its verdict
# (net-gate-verdict.sh) on every result GitHub reports, the guest boot and its
# one retry (boot-guest.sh) against stub qemu and ssh, the bench and its
# further attempts (net-bench.sh) against a stub bench and a stub judge, the
# veth pair (net-veth.sh) against a stub ip, and the workflow's shape: its two events,
# no cancel on the queue, SHA-pinned actions, a read-only token, hosted
# runners only, every leg declaring its backends and capabilities, and the
# aggregator judging every need. Run by `make ci-scripts-check`.

setup() {
  CI_DIR="$(cd "$BATS_TEST_DIRNAME" && pwd)"
  REPO_ROOT="$(cd "$CI_DIR/../.." && pwd)"
  WF="$REPO_ROOT/.github/workflows/net-kernel-gate.yml"
  WORK="$BATS_TEST_TMPDIR/work"
  mkdir -p "$WORK"
}

# refute <command>... — fails when the command succeeds. A bare `! cmd` does
# not fail a bats test unless it is the test's last line.
refute() {
  if "$@"; then
    echo "refuted, yet it held: $*"
    return 1
  fi
}

# repo_with <path>... — a repository with a base commit and a second commit
# touching each path; prints nothing, leaves BASE and HEAD_SHA set.
repo_with() {
  cd "$WORK"
  git init -q .
  git config user.email t@example.com
  git config user.name t
  echo base >README.md
  git add README.md
  git commit -qm base
  BASE="$(git rev-parse HEAD)"
  for p in "$@"; do
    mkdir -p "$(dirname "$p")"
    echo change >>"$p"
    git add "$p"
  done
  git commit -qm change
  HEAD_SHA="$(git rev-parse HEAD)"
}

# ── net-gate-paths.sh ───────────────────────────────────────────────────────

@test "paths: a change to the loop engine is relevant" {
  repo_with internal/service/net/loop/core.go
  run bash "$CI_DIR/net-gate-paths.sh" "$BASE" "$HEAD_SHA"
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = "relevant=true" ]
}

@test "paths: the core, the kernel layer, the design, the facade, the tool and the gate's own files are relevant" {
  for p in internal/core/net/state.go internal/kernel/errs/e.go design/net.yaml pkg/v1/net/server/f.go \
    tools/netgate/gates.go go.mod internal/go.mod .github/workflows/net-kernel-gate.yml scripts/ci/boot-guest.sh scripts/ci/net-bench.sh; do
    rm -rf "$WORK" && mkdir -p "$WORK"
    repo_with "$p"
    run bash "$CI_DIR/net-gate-paths.sh" "$BASE" "$HEAD_SHA"
    [ "$status" -eq 0 ] || { echo "$p: $output"; false; }
    [ "${lines[-1]}" = "relevant=true" ] || { echo "$p: $output"; false; }
  done
}

@test "paths: a change elsewhere is not relevant" {
  repo_with docs/adr/0001.md internal/service/app/x.go design/sdk.yaml scripts/ci/go-modules.sh
  run bash "$CI_DIR/net-gate-paths.sh" "$BASE" "$HEAD_SHA"
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = "relevant=false" ]
}

# A move out of a matched path must count: rename detection would list only
# the destination, and the gate would skip.
@test "paths: a file moved out of the engines is relevant" {
  repo_with internal/service/net/loop/core.go
  BASE="$HEAD_SHA"
  mkdir -p docs
  git mv internal/service/net/loop/core.go docs/core.go
  git commit -qm move
  HEAD_SHA="$(git rev-parse HEAD)"
  run bash "$CI_DIR/net-gate-paths.sh" "$BASE" "$HEAD_SHA"
  [ "$status" -eq 0 ]
  [ "${lines[-1]}" = "relevant=true" ]
}

# Fail-closed: a base the clone does not hold must never read as "nothing
# changed", which would skip the gate and report success.
@test "paths: an unknown base fails, never answers relevant=false" {
  repo_with internal/service/net/loop/core.go
  run bash "$CI_DIR/net-gate-paths.sh" 0123456789012345678901234567890123456789 "$HEAD_SHA"
  [ "$status" -eq 1 ]
  [[ "$output" != *"relevant="* ]]
}

@test "paths: bad usage is refused" {
  run bash "$CI_DIR/net-gate-paths.sh" only-one
  [ "$status" -eq 64 ]
  run bash "$CI_DIR/net-gate-paths.sh" "" x
  [ "$status" -eq 64 ]
}

# ── net-gate-verdict.sh ─────────────────────────────────────────────────────

@test "verdict: no network path changed passes with the lanes and the bench skipped" {
  run bash "$CI_DIR/net-gate-verdict.sh" success false skipped skipped
  [ "$status" -eq 0 ]
  [[ "$output" == *"counted as success"* ]]
}

@test "verdict: relevant and both passed passes" {
  run bash "$CI_DIR/net-gate-verdict.sh" success true success success
  [ "$status" -eq 0 ]
}

@test "verdict: relevant with a lane or the bench not passed fails, whatever it ended" {
  for r in failure cancelled skipped ""; do
    run bash "$CI_DIR/net-gate-verdict.sh" success true "$r" success
    [ "$status" -eq 1 ] || { echo "lanes '$r'"; false; }
    run bash "$CI_DIR/net-gate-verdict.sh" success true success "$r"
    [ "$status" -eq 1 ] || { echo "bench '$r'"; false; }
  done
}

@test "verdict: a path filter that did not succeed fails, even with relevant=false" {
  for r in failure cancelled skipped; do
    run bash "$CI_DIR/net-gate-verdict.sh" "$r" false skipped skipped
    [ "$status" -eq 1 ]
  done
  run bash "$CI_DIR/net-gate-verdict.sh" success "" skipped skipped
  [ "$status" -eq 1 ]
}

@test "verdict: bad usage is refused" {
  run bash "$CI_DIR/net-gate-verdict.sh" success true
  [ "$status" -eq 64 ]
}

# ── boot-guest.sh ───────────────────────────────────────────────────────────

# stubs <ssh-up-on-attempt> — qemu, qemu-img, ssh-keygen, cloud-localds and ssh
# stubs in $WORK/bin. qemu counts its starts in $WORK/qemu.starts and writes a
# pid file holding a sleeping process; ssh succeeds once qemu has started the
# given number of times (0: never).
stubs() {
  mkdir -p "$WORK/bin" "$WORK/vm"
  : >"$WORK/vm/base.qcow2"
  cat >"$WORK/bin/qemu" <<EOF
#!/usr/bin/env bash
echo start >>"$WORK/qemu.starts"
sleep 5 &
while [ \$# -gt 0 ]; do [ "\$1" = -pidfile ] && echo \$! >"\$2"; shift; done
EOF
  cat >"$WORK/bin/qemu-img" <<'EOF'
#!/usr/bin/env bash
[ "$1" = create ] && : >disk.qcow2
exit 0
EOF
  cat >"$WORK/bin/ssh-keygen" <<'EOF'
#!/usr/bin/env bash
echo key >key; echo ssh-ed25519 AAAA test >key.pub
EOF
  cat >"$WORK/bin/cloud-localds" <<'EOF'
#!/usr/bin/env bash
: >"$1"
EOF
  cat >"$WORK/bin/ssh" <<EOF
#!/usr/bin/env bash
n=\$(wc -l <"$WORK/qemu.starts" 2>/dev/null || echo 0)
[ "$1" -ne 0 ] && [ "\$n" -ge "$1" ]
EOF
  chmod +x "$WORK"/bin/*
  export QEMU="$WORK/bin/qemu" QEMU_IMG="$WORK/bin/qemu-img" SSH="$WORK/bin/ssh" \
    SSH_KEYGEN="$WORK/bin/ssh-keygen" LOCALDS="$WORK/bin/cloud-localds" BOOT_POLLS=3 BOOT_POLL_SECS=0
}

starts() { wc -l <"$WORK/qemu.starts" | tr -d ' '; }

@test "boot-guest: a guest up on the first boot is booted once" {
  stubs 1
  run bash "$CI_DIR/boot-guest.sh" "$WORK/vm"
  [ "$status" -eq 0 ]
  [ "$(starts)" -eq 1 ]
  [[ "$output" == *"up (attempt 1)"* ]]
  grep -q 'ssh-ed25519 AAAA test' "$WORK/vm/user-data"
}

@test "boot-guest: a first boot that never answers is retried once, on a fresh overlay" {
  stubs 2
  run bash "$CI_DIR/boot-guest.sh" "$WORK/vm"
  [ "$status" -eq 0 ]
  [ "$(starts)" -eq 2 ]
  [[ "$output" == *"attempt 1: the guest never answered ssh"* ]]
  [[ "$output" == *"up (attempt 2)"* ]]
}

@test "boot-guest: two failed boots fail, and no third is tried" {
  stubs 0
  run bash "$CI_DIR/boot-guest.sh" "$WORK/vm"
  [ "$status" -eq 1 ]
  [ "$(starts)" -eq 2 ]
  [[ "$output" == *"did not boot in 2 attempts"* ]]
  [ ! -e "$WORK/vm/qemu.pid" ]
}

@test "boot-guest: a directory without the image is refused" {
  stubs 1
  rm "$WORK/vm/base.qcow2"
  run bash "$CI_DIR/boot-guest.sh" "$WORK/vm"
  [ "$status" -eq 64 ]
  run bash "$CI_DIR/boot-guest.sh" "$WORK/none"
  [ "$status" -eq 64 ]
}

# ── net-bench.sh ────────────────────────────────────────────────────────────

# bench_stubs <status>... — a bench, a judge and a veth command in $WORK/bin,
# each logging its arguments. The judge exits with the given statuses in turn,
# the last one repeated, and names L1 and L3 noisy in its report.
bench_stubs() {
  mkdir -p "$WORK/bin"
  printf '%s\n' "$@" >"$WORK/statuses"
  cat >"$WORK/bin/bench" <<EOF
#!/usr/bin/env bash
echo "\$*" >>"$WORK/bench.log"
echo "samples of run \$(wc -l <"$WORK/bench.log" | tr -d ' ')"
EOF
  cat >"$WORK/bin/netgate" <<EOF
#!/usr/bin/env bash
echo "\$*" >>"$WORK/netgate.log"
while [ \$# -gt 0 ]; do [ "\$1" = -out ] && echo '{"noisy_loads":["L1","L3"]}' >"\$2"; shift; done
n="\$(wc -l <"$WORK/netgate.log" | tr -d ' ')"
s="\$(sed -n "\${n}p" "$WORK/statuses")"
exit "\${s:-\$(tail -1 "$WORK/statuses")}"
EOF
  printf '#!/usr/bin/env bash\necho "$*" >>"%s/veth.log"\n' "$WORK" >"$WORK/bin/veth"
  chmod +x "$WORK"/bin/*
  echo "first samples" >"$WORK/bench.txt"
  export BENCH="$WORK/bin/bench" NETGATE="$WORK/bin/netgate" VETH="$WORK/bin/veth" BENCH_DIR="$WORK" ROUNDS=2
}

# judged — how many times the judge ran; rounds_run — how many rounds did.
judged() { wc -l <"$WORK/netgate.log" | tr -d ' '; }
rounds_run() { cat "$WORK/bench.log" 2>/dev/null | wc -l | tr -d ' '; }

@test "net-bench: rounds runs each round of the loads named and appends its samples" {
  bench_stubs 0
  run bash "$CI_DIR/net-bench.sh" rounds 'L1|L2' "$WORK/bench.txt"
  [ "$status" -eq 0 ]
  [ "$(rounds_run)" -eq 2 ]
  grep -qF -- '-test.bench=^BenchmarkLoad(L1|L2)$ -test.benchtime=400000x' "$WORK/bench.log"
  [ "$(cat "$WORK/bench.txt")" = "$(printf 'first samples\nsamples of run 1\nsamples of run 2')" ]
}

@test "net-bench: a pass, and a failing step, are judged once and never measured again" {
  for s in 0 1 2; do
    rm -rf "$WORK"
    bench_stubs "$s"
    run bash "$CI_DIR/net-bench.sh" judge "$WORK/bench.txt" abc "$WORK/report.json"
    [ "$status" -eq "$s" ] || { echo "judge $s: $status"; false; }
    [ "$(judged)" -eq 1 ]
    [ "$(rounds_run)" -eq 0 ]
    [[ "$output" != *"too noisy"* ]] || { echo "$output"; false; }
  done
}

@test "net-bench: noisy calibrations are measured again, their loads alone, into a file of their own" {
  bench_stubs 3 0
  run bash "$CI_DIR/net-bench.sh" judge "$WORK/bench.txt" abc "$WORK/report.json"
  [ "$status" -eq 0 ]
  [ "$(judged)" -eq 2 ]
  [ "$(rounds_run)" -eq 2 ]
  grep -qF -- '-test.bench=^BenchmarkLoad(L1|L3)$' "$WORK/bench.log"
  [ "$(cat "$WORK/bench.txt")" = "first samples" ]
  [ "$(grep -c '^samples of run' "$WORK/bench-2.txt")" -eq 2 ]
  [ "$(sed -n 2p "$WORK/netgate.log")" = "-in $WORK/bench.txt -again $WORK/bench-2.txt -sha abc -out $WORK/report.json" ]
  [ "$(cat "$WORK/veth.log")" = nogro ]
}

@test "net-bench: a step that fails on the second attempt is red at once" {
  bench_stubs 3 1
  run bash "$CI_DIR/net-bench.sh" judge "$WORK/bench.txt" abc "$WORK/report.json"
  [ "$status" -eq 1 ]
  [ "$(judged)" -eq 2 ]
  [[ "$output" != *"::error::the machine is too noisy"* ]] || { echo "$output"; false; }
}

@test "net-bench: a machine noisy to the end is red after two more attempts, and the message blames the machine" {
  bench_stubs 3
  run bash "$CI_DIR/net-bench.sh" judge "$WORK/bench.txt" abc "$WORK/report.json"
  [ "$status" -eq 1 ]
  [ "$(judged)" -eq 3 ]
  [ "$(rounds_run)" -eq 4 ]
  [ -f "$WORK/bench-3.txt" ]
  [[ "$output" == *"::error::the machine is too noisy"* ]] || { echo "$output"; false; }
  [[ "$output" != *"slower"* ]] || { echo "$output"; false; }
}

@test "net-bench: a bench that fails fails the attempt" {
  bench_stubs 3 0
  printf '#!/usr/bin/env bash\nexit 7\n' >"$WORK/bin/bench"
  run bash "$CI_DIR/net-bench.sh" judge "$WORK/bench.txt" abc "$WORK/report.json"
  [ "$status" -eq 7 ]
  [ "$(judged)" -eq 1 ]
}

@test "net-bench: bad usage is refused" {
  for args in "" "rounds L1" "judge a b" "sideways"; do
    # shellcheck disable=SC2086 # the words are the arguments.
    run bash "$CI_DIR/net-bench.sh" $args
    [ "$status" -eq 64 ] || { echo "'$args': $status"; false; }
  done
}

# ── net-veth.sh ─────────────────────────────────────────────────────────────

@test "veth: up builds the pair in its namespace on the benchmarking range and prints the bench's environment" {
  mkdir -p "$WORK/bin"
  printf '#!/usr/bin/env bash\necho "$*" >>"%s/ip.log"\n' "$WORK" >"$WORK/bin/ip"
  chmod +x "$WORK/bin/ip"
  IP="$WORK/bin/ip" run bash "$CI_DIR/net-veth.sh" up
  [ "$status" -eq 0 ]
  grep -qx 'netns add netgate-l3' "$WORK/ip.log"
  grep -qx 'link add ng-a type veth peer name ng-b' "$WORK/ip.log"
  grep -qx 'link set ng-b netns netgate-l3' "$WORK/ip.log"
  grep -qx -- '-n netgate-l3 addr add 198.18.0.2/30 dev ng-b' "$WORK/ip.log"
  [[ "$output" == *"KITSUNIUM_NETGATE_L3_PEER=198.18.0.2"* ]]
  [[ "$output" == *"KITSUNIUM_NETGATE_L3_LOCAL=198.18.0.1"* ]]
  [[ "$output" == *"KITSUNIUM_NETGATE_L3_EXEC=sudo $WORK/bin/ip netns exec netgate-l3"* ]]
}

@test "veth: gro switches GRO on on the far end, inside the namespace, and fails when ethtool does" {
  mkdir -p "$WORK/bin"
  printf '#!/usr/bin/env bash\necho "$*" >>"%s/ip.log"\nif [ "$1 $2" = "netns exec" ]; then shift 3; exec "$@"; fi\n' "$WORK" >"$WORK/bin/ip"
  printf '#!/usr/bin/env bash\necho "$*" >>"%s/ethtool.log"\n' "$WORK" >"$WORK/bin/ethtool"
  chmod +x "$WORK/bin/ip" "$WORK/bin/ethtool"
  IP="$WORK/bin/ip" ETHTOOL="$WORK/bin/ethtool" run bash "$CI_DIR/net-veth.sh" gro
  [ "$status" -eq 0 ]
  grep -qx "netns exec netgate-l3 $WORK/bin/ethtool -K ng-b gro on" "$WORK/ip.log"
  grep -qx -- '-K ng-b gro on' "$WORK/ethtool.log"
  IP="$WORK/bin/ip" ETHTOOL="$WORK/bin/ethtool" run bash "$CI_DIR/net-veth.sh" nogro
  [ "$status" -eq 0 ]
  [ "$(tail -1 "$WORK/ethtool.log")" = "-K ng-b gro off" ]
  printf '#!/usr/bin/env bash\nexit 3\n' >"$WORK/bin/ethtool"
  IP="$WORK/bin/ip" ETHTOOL="$WORK/bin/ethtool" run bash "$CI_DIR/net-veth.sh" gro
  [ "$status" -ne 0 ]
}

@test "veth: up fails when ip fails; down succeeds with nothing to remove; bad usage is refused" {
  mkdir -p "$WORK/bin"
  printf '#!/usr/bin/env bash\nexit 2\n' >"$WORK/bin/ip"
  chmod +x "$WORK/bin/ip"
  IP="$WORK/bin/ip" run bash "$CI_DIR/net-veth.sh" up
  [ "$status" -ne 0 ]
  IP="$WORK/bin/ip" run bash "$CI_DIR/net-veth.sh" down
  [ "$status" -eq 0 ]
  run bash "$CI_DIR/net-veth.sh" sideways
  [ "$status" -eq 64 ]
}

# ── .github/workflows/net-kernel-gate.yml ───────────────────────────────────

@test "workflow: a promotion calls it, a manual run starts it, and nothing else does" {
  events="$(awk '/^on:/ { p = 1; next } p && /^[^ #]/ { exit } p' "$WF" | sed -n 's/^  \([a-z_]*\):.*/\1/p' | tr '\n' ' ')"
  [ "$events" = "workflow_call workflow_dispatch " ]
  grep -qxF '    uses: ./.github/workflows/net-kernel-gate.yml' "$REPO_ROOT/.github/workflows/bazel-ci.yml"
  # No path filter at the trigger: the filter is a job, whose skip the verdict
  # judges.
  refute grep -qE '^    paths(-ignore)?:' "$WF"
}

@test "workflow: a run without a base is whole, one with a base is filtered" {
  body="$(awk '/^  changes:$/ { p = 1; next } p && /^  [a-z-]+:$/ { exit } p' "$WF")"
  [[ "$body" == *'if [ -z "$BASE_SHA" ]; then'* ]]
  [[ "$body" == *'echo "relevant=true" >>"$GITHUB_OUTPUT"'* ]]
}

@test "workflow: the filter compares the promotion's base with the evaluated commit" {
  grep -qF 'BASE_SHA: ${{ github.event.pull_request.base.sha }}' "$WF"
  grep -qF 'EVAL_SHA: ${{ github.sha }}' "$WF"
  grep -qF 'bash scripts/ci/net-gate-paths.sh "$BASE_SHA" "$EVAL_SHA"' "$WF"
  grep -qF 'fetch-depth: 0' "$WF"
}

@test "workflow: every action pinned by a full SHA, a read-only token, hosted runners only" {
  [ "$(grep -cE '^\s+(- )?uses: ' "$WF")" -ge 4 ]
  [ -z "$(grep -E '^\s+(- )?uses: ' "$WF" | grep -vE 'uses: [^@]+@[0-9a-f]{40} # ')" ]
  grep -qE '^permissions:$' "$WF"
  grep -A1 -E '^permissions:$' "$WF" | grep -qx '  contents: read'
  [ -z "$(sed -n '/^permissions:/,/^[a-z]/p' "$WF" | grep -E 'write')" ]
  refute grep -qE '^\s+permissions:' "$WF"
  # Hosted only, and no macOS machine: one that never comes would hold the gate.
  [ -z "$(grep -E '^\s+runs-on:' "$WF" | grep -vE 'runs-on: ubuntu-latest$')" ]
  darwin="$REPO_ROOT/.github/workflows/net-bench-darwin.yml"
  [ -z "$(grep -E '^\s+(- )?uses: ' "$darwin" | grep -vE 'uses: [^@]+@[0-9a-f]{40} # ')" ]
  [ "$(sed -n '/^permissions:/,/^$/p' "$darwin" | tr -d '\n')" = "permissions:  contents: read" ]
  [ "$(grep -E '^\s+runs-on:' "$darwin")" = "    runs-on: macos-15" ]
}

@test "workflow: every leg declares requiredBackends and requiredCaps, non-empty" {
  legs="$(grep -cE '^          - leg: ' "$WF")"
  [ "$legs" -ge 2 ]
  [ "$(grep -cE '^            requiredBackends: "[a-z,]+"$' "$WF")" -eq "$legs" ]
  [ "$(grep -cE '^            requiredCaps: "[a-z,-]+"$' "$WF")" -eq "$legs" ]
  grep -qF 'requiredBackends=$REQUIRED_BACKENDS -X=$LOOP_PKG.requiredCaps=$REQUIRED_CAPS' "$WF"
}

@test "workflow: the guest boots through boot-guest.sh, the bench is judged on the evaluated commit, every attempt published" {
  grep -qF 'run: bash scripts/ci/boot-guest.sh vm' "$WF"
  grep -qF 'bash scripts/ci/net-bench.sh judge "$RUNNER_TEMP/bench.txt" "$EVAL_SHA" "$RUNNER_TEMP/netgate-report.json"' "$WF"
  grep -qF '${{ runner.temp }}/bench*.txt' "$WF"
  grep -qF 'name: net-bench-${{ github.sha }}' "$WF"
  grep -qF 'if [ "$head" != "$EVAL_SHA" ]; then' "$WF"
  refute grep -q 'continue-on-error' "$WF"
}

@test "workflow: the aggregator needs every job, always runs, and judges through the verdict" {
  grep -qE '^  net-kernel-gate:$' "$WF"
  grep -qF 'needs: [changes, lanes, bench]' "$WF"
  grep -qF 'if: ${{ always() }}' "$WF"
  grep -qF 'run: bash scripts/ci/net-gate-verdict.sh "$CHANGES" "$RELEVANT" "$LANES" "$BENCH"' "$WF"
}

@test "workflow: every job and step fits the 45-minute budget" {
  while IFS= read -r m; do
    [ "$m" -le 45 ] || { echo "timeout-minutes $m"; false; }
  done < <(grep -oE 'timeout-minutes: [0-9]+' "$WF" | awk '{ print $2 }')
  [ "$(grep -cE '^    timeout-minutes: ' "$WF")" -eq 4 ]
}

@test "workflow: the busy-poll load runs on the veth pair with GRO on, after the other loads, outside their pattern" {
  grep -qF "net-bench.sh rounds 'L1|L1big|L1h2|L2|L3' " "$WF"
  grep -qF 'sudo bash "$GITHUB_WORKSPACE/scripts/ci/net-veth.sh" gro' "$WF"
  grep -qF -- "-test.bench='^BenchmarkLoadSparse\$'" "$WF"
}

@test "workflow: the darwin bench is judged on kqueue's rows alone and never gates the merge" {
  refute grep -qE '^  bench-darwin:$' "$WF"
  WF="$REPO_ROOT/.github/workflows/net-bench-darwin.yml"
  grep -qE '^  bench-darwin:$' "$WF"
  grep -qF -- '-only kqueue,cal-L1-kqueue' "$WF"
  grep -qF -- "-test.bench='^BenchmarkLoadL1\$'" "$WF"
  grep -qF 'name: net-bench-darwin-${{ github.sha }}' "$WF"
  # Weekly and by hand alone, and called by nothing: a called job is part of its
  # caller's verdict, and one without a macOS machine would hold it.
  [ "$(sed -n '/^on:/,/^$/s/^  \([a-z_]*\):.*/\1/p' "$WF" | tr '\n' ' ')" = "schedule workflow_dispatch " ]
  refute grep -rqF 'uses: ./.github/workflows/net-bench-darwin.yml' "$REPO_ROOT/.github/workflows"
  # Ten rounds of 8 000 connections each need the loopback's ports back.
  grep -qF 'sudo sysctl -w net.inet.tcp.msl=1000 net.inet.ip.portrange.first=16384' "$WF"
}

@test "workflow: the blackhole tests get the veth pair's addresses through sudo and fail on a skip" {
  grep -qF 'sudo env KITSUNIUM_NETGATE_L3_LOCAL="$KITSUNIUM_NETGATE_L3_LOCAL" KITSUNIUM_NETGATE_L3_PEER="$KITSUNIUM_NETGATE_L3_PEER"' "$WF"
  grep -qF -- "-test.run='^TestBlackhole_'" "$WF"
  grep -qF "grep -q -e '--- SKIP' \"\$RUNNER_TEMP/blackhole.txt\"" "$WF"
  refute grep -qF 'sudo -E "$RUNNER_TEMP/server.test"' "$WF"
}
