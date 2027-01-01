<!-- updated: 2026-11-15T00:00:00Z -->
# .github/workflows/

## Purpose

CI/CD automation. The SDK lanes are `quick.yml` (the gate of `develop`) and `bazel-ci.yml` (the promotion to `main`), which both call `checks.yml`, `post-commit.yml` (the other required check), `sdk-release.yml` (auto-tag after the gate) and `release-size.yml` (the size a pull request would publish, asked before it merges), beside the scans, runtime suites, docs and benchmarks below. No workflow is template-inherited any more: `release.yml` was deleted in #260 (its job ran only in the template's own repository), and the devcontainer image build was deleted with the devcontainer (ADR 0153).

## The two lanes (ADR 0287)

| | `quick.yml` | `bazel-ci.yml` |
|---|---|---|
| Starts | a pull request to `develop`, opened or marked ready | a promotion to `main`; a push to `main`; Mondays 02:17 UTC; by hand on a branch |
| Runs | `checks.yml`, what the change reaches | `checks.yml` whole, `cross-build`, `test-386`, `e2e-cross.yml` (`systems`), `net-kernel-gate.yml` (`net`) |
| Verdict | `ci-develop`, red on a draft | `ci-main` |

- **The rules they follow are the central ones** (`.github/flow-policy.json`, [kodflow/post-commit](https://github.com/kodflow/post-commit/blob/main/flow/README.md)): no `synchronize`, no `paths` on either, each verdict `if: always()` and nothing else, no `continue-on-error`, every outside action pinned to a commit.
- **A workflow that starts on a pull request without being a lane needs an exception** in that file, with its reason. Three have one: `release-size.yml`, `net-default-change.yml`, `bench-ab.yml`.
- **`SDK CI (Bazel)` is a name the release waits for** (`sdk-release.yml`, a successful push run on `main`). Never rename `bazel-ci.yml`'s `name:`, nor drop its `push`.
- **A push to `main` tests nothing on a proved tree**: `proved` (`scripts/ci/proved-tree.sh`) says so when the tree is the promoted commit's and a promotion was green on it. Any doubt runs everything.
- **The job `bazel` of `quick.yml` is temporary**: the ruleset of 2026-12-29 requires that name on `develop`. The first promotion replaces the ruleset; the job goes after it.
- `scripts/ci/lanes.bats` holds all this together, on every pull request, by its own step of `shell-gates`.

## checks.yml (what both lanes run)

Called with `full: false` by `quick.yml`, `full: true` by `bazel-ci.yml`. The jobs run side by side after `scope`, and `verdict` judges them all: a lane that had to run and did not succeed, skipped and cancelled included, is red. `scripts/ci-gates-check.sh` asserts that every gate runs in a job `verdict` needs and reads (#236).

| Job | What | On a pull request to `develop` |
|---|---|---|
| `scope` | the plan (ADR 0250): `scripts/ci/scope.sh` for the Go lanes, `.github/select` for `shell-gates`' suites and `docs-site` | always |
| `bazel` | the steps below | the targets reached |
| `go-alone` | each module without `go.work`, tests compiled; the tests that skip in Bazel's sandbox, race on (`scripts/ci/go-alone.sh`) | the modules reached; every such test once a Go package is |
| `lint-ktn` | ktn-linter, the one job holding an id-token | whole |
| `models` | the behaviour models, held to the code by the pinned kit | whole |
| `shell-gates` | `make ci-gates-check` and `lanes.bats`, then the three BATS suites | the suites when a file they read changed |
| `test-simd`, `garble-tiny` | `internal/kernel/swar` with `GOEXPERIMENT=simd`; the `garble -tiny` smoke (ADR 0215) | when reached |
| `docs-site` | the docs portal, held to `docs/api` | when a page or an input changed |

Job `bazel`, `ubuntu-latest`, 60 min, the workflow's `contents: read` only. Steps in order — those marked *scoped* build and test what the plan reaches when its mode is `scoped`, and `//...` otherwise:

1. `bazel-contrib/setup-bazel@…` — `bazelisk`, the repository cache, and the disk cache under the literal name `cache-warm.yml` saves; a pull request saves none (`cache-save`). `setup-go` reads the root module's `go.mod` and caches on every `go.sum`.
   Then **the remote cache** — `scripts/ci/bazel-remote-cache.sh`, optional (§Remote cache) — and **the scope**: `scripts/ci/scope.sh bazel`. On a scoped plan it fetches target-determinator (`TD_VERSION`, the SHA-256 of its linux/amd64 binary `TD_SHA256`, both in the step), runs it between the pull request's base and the merge commit over `//... except attr(tags, "manual", //...)` with `--config=ci`, and writes the affected targets, the tests among them and the allocation lane's tests among them under `$RUNNER_TEMP/scope`; its `mode` is `scoped`, else `full` or `fallback` — a plan that failed, a full plan, a fallback, a tool or a query that fails.
2. **Drift check** — `bazel mod tidy && bazel run //:gazelle`, then `git diff --exit-code` AND a check for untracked `BUILD.bazel`/`go.mod`/`go.sum`. Catches both modifications and new files (post-audit finding #11).
3. **README drift** — `scripts/pre-commit/check-readme-drift.sh`: every README under `pkg/` and `framework/` is what `tools/genindex -write-readmes` writes from the committed docs/api (ADR 0167, amending ADR 0008).
4. `bazel build --config=ci //...` — *scoped*: the affected targets (`--target_pattern_file`), nothing when none is.
5. `bazel test --config=ci //...` — *scoped*: the affected tests. Race on, so every `//go:build !race` file is dropped at compile time. Step 6 is their only gate on Linux/amd64.
6. **Alloc + zero-alloc gates (race off)** — `bazel test --config=alloc <targets>`, where `<targets>` is read from `tools/alloc-lane-targets.txt` (*scoped*: its tests among the affected targets). That file is the single source of truth shared with `make test-alloc`; do NOT inline the list here.
7. **Exemption invariant** — `scripts/pre-commit/check-alloc-lane-coverage.sh` fails the build if any `//go:build !race` test lives in a package the step-6 list does not cover. Without it, adding such a test to a new package silently produces a test that no lane runs (root `CLAUDE.md` rule 12).
8. **Audit-coverage invariant** — `scripts/pre-commit/check-audit-coverage.sh` fails the build when a package declaring an `errs.Define` or `errs.Code` is absent from `//:audit_sources`: it would be audited by nothing AND pass green.
9. **Domain-doc invariant** — `scripts/pre-commit/check-domain-docs.sh`: the root `CLAUDE.md`'s architecture tree names exactly the Go packages under `internal/core` (ADR 0155 §6), no domain is described twice, no two Purpose paragraphs coexist, and `docs/adr/INDEX.md` names exactly the ADRs on disk, once each.
   Then **core-symmetry invariant** — `scripts/pre-commit/check-core-symmetry.sh` (ADR 0160): no production file under `internal/service` declares an error code, every service domain has a core package at the same path, and no core package declares a code no engine at its path accounts for.
   Then **the primitives' boundaries** (`docs/migration/primitives/`) and the assembly tests of `e2e/integration` that need no Docker, by name.
   Then **package docs, BENCH.md presence and error-code drift** — `check-pkg-docs.sh`, `check-bench-md.sh` and `check-error-codes-drift.sh` (ADR 0153).
10. **Layer invariant** — `scripts/check-layer-deps.sh` asserts seven `bazel query` expressions empty (ADR 0068; the last three are the framework's, ADR 0147).
   Then **platforms invariant** — `scripts/pre-commit/check-platforms.sh`: `scripts/ci/platforms.sh` names exactly the cells of `bazel-ci.yml`'s `cross-build` matrix, in its order.
11. **Lint gate.** `make lint-check` (`gofumpt -l` + `make guard` + `make doclinks`, ADR 0138, + `make api-check`: `docs/api` regenerated from the code on every cell and compared byte for byte, the code's surface held to the markers of the pins kit writes from `design/` and every generated file to its design file's bytes — ADR 0163).
12. **Vulnerability gate** — `make vuln-install` then `make vuln-check`: `govulncheck` in source mode in every module of the census (`scripts/ci/go-modules.sh`), `GOWORK=off`, one at a time. Fails on a REACHABLE vulnerable symbol (govulncheck's exit 3) and on a scan that did not complete. On every run that is not scoped: at the promotion, and on a pull request that changes a `go.mod`; a new advisory does not hold unrelated work, and `vuln-scan.yml` runs the same scan every day (ADR 0136, #210). The scanner version is pinned once, in the Makefile.
13. `bazel coverage --combined_report=lcov //...` on the weekly run and a manual one alone — a report, not a gate → uploaded as the `coverage-${{ github.run_number }}` artifact. It runs under the default (race-on) config, so it does **not** reflect the step-6 tests.

Steps 2, 3 and 7 to 11 are never scoped: they are fast and read the whole tree.

## Test matrix (rule 12)

Which tests run where, module × package × platform. 29 modules in the census, 333 packages with tests on Linux (332 on Windows, where one package's tests are all Unix-only). The table is a full run's — a promotion, the weekly run, a manual run. A pull request to `develop` runs, in the rows of `checks.yml`, the packages its change reaches, and none of the other rows (ADR 0250, ADR 0287).

| Platform | Lane | Packages executed | Mode |
|---|---|---|---|
| linux/amd64 | `checks.yml` `bazel`: `bazel test //...` | every `go_test` of the 26 `go.work` modules and `tools/genindex`, `tools/sdkguard` (`e2e/` is `.bazelignore`d) | race on, results cached by the Bazel disk cache |
| linux/amd64 | `bazel`: alloc lane | the `//go:build !race` files of the targets in `tools/alloc-lane-targets.txt` | race off |
| linux/amd64 | `checks.yml` `go-alone` | the packages holding a test that skips in Bazel's sandbox, found by `scripts/ci/go-alone.sh` — `framework/app`, the `manual` `//framework/internal/app:app_test`, the codecs' facades, the logger, `tools/genindex` —, and the `e2e` module's own tests | `go test -race`, `GOWORK=off` |
| linux/386 | `bazel-ci.yml` `test-386` | every package of every module of the census, `e2e` included | race off |
| linux/amd64, `GOEXPERIMENT=simd` | `test-simd` | `internal/kernel/swar`: the AVX2 forms and the SWAR forms against one oracle; fails closed on a runner without AVX2 | race on, then race off (the allocation budgets) |
| linux/amd64 | `garble-tiny` | `third-party/ebpf/cgroup`'s `TestGarbleTinyBuildLinksTheBackend`: `testdata/smoke` built with the pinned `garble -tiny` and run — the backend registers at import and answers typed (ADR 0215); opt-in by `KITSUNIUM_GARBLE` elsewhere | full |
| linux/amd64 | `e2e-cross` `native` (linux) | the kernel-sensitive list (`KERNEL_PKGS` … `FRAMEWORK_PKGS`, 21 packages) + conformance | full |
| linux, root, real init | `e2e-cross` `linux-init` (7 legs: runner systemd, Debian/Fedora systemd and Alpine OpenRC containers, Debian/Fedora/Alpine kernels under KVM) | the same kernel-sensitive list + conformance, and `third-party/ebpf/cgroup`'s live suite — real cgroup BPF programs in a group it creates (ADR 0215) | full; a pass on a retry fails, as flaky |
| darwin/arm64 | `e2e-cross` `native` (macos-15, one machine for the three shards) | every package of every module | full |
| windows/amd64 | `e2e-cross` `native` (shards `internal`, `root`, `rest`) | every package of every module | full |
| freebsd 15.0, openbsd 7.9, netbsd 10.1 (amd64) | `e2e-cross` `bsd` (cross-platform-actions, KVM) | every package of every module (`test-binaries.sh`) + conformance; the consensus engine's suite in two runs, `^TestA` and the rest, each under the 5-minute cap (#701) | full; a pass on a retry fails, as flaky |
| illumos (OmniOS r151054), solaris 11.4 (amd64) | `e2e-cross` `solarish` (vmactions) | every package of every module (`test-binaries.sh`) + conformance, cut as on the BSDs | full; a pass on a retry fails, as flaky |
| dragonfly/amd64, linux/arm64, linux/arm | `cross-build` | none executed: `go build` + `go vet` (tests type-checked) | no guest in any lane |

Before this matrix the BSD and solarish guests ran the 21-package list (plus `pkg/v1/proc` on illumos/Solaris): 312 of 333 test packages had never executed on those five kernels; macOS, Windows, the BSDs and illumos/Solaris ran `-short`, which shrank the reaper's hand-off suite. Not run anywhere, by declaration: the `integration` (Docker) and `localstack` suites (`e2e/integration/CLAUDE.md`, the AWS writers' `CLAUDE.md`), `encwrite`'s `integration` socket test, `dmcrypt`, and the `manual` `codec_bench_test` benchmark target.

Durations, wall clock. Before (`e2e-cross` run 39143005853 on `main`): 505 s — macOS 494 s, Windows 380 s, the BSDs 107-154 s, illumos and Solaris 194-211 s, the 21-package list everywhere but macOS and Windows. After (run 39163747111, every package everywhere, its Go caches cold as on any branch before `main` saved them): 622 s — the guests 467-619 s, of which 170-230 s compile the 333 binaries, 30-120 s boot, 140-215 s run every suite; macOS 126-189 s and Windows 153-229 s per shard. `bazel-ci.yml` is unchanged in shape (751 s before, 827 s after, the `bazel` job 559-701 s against 634 s): its disk cache was already restored, and was being evicted by `vmactions`' images.

Caches. A run reads the caches of its own ref, of its base branch and of `main`, so `main`'s serve both lanes. `bazel` restores Bazel's disk and repository caches, saved by `cache-warm.yml` after each promotion and by no pull request, and setup-go's on every `go.sum`. `e2e-cross` keeps the Go build cache (GOCACHE + GOMODCACHE) per job and target with `actions/cache`, key `go-<native|guest>-<target>-<hash of every go.sum>-<ISO week>`, restored on every run, saved only by a run on `main` — the weekly one, or a manual one — when the week's entry is missing: the repository's 10 GB is not spent on an entry per commit. `vmactions` kept its OmniOS and Solaris images in the same 10 GB, 3.1 GB per branch: `disable-cache: true` downloads the image instead.

## Conventions

- Action references SHA-pinned with a trailing `# vX` comment (e.g. `actions/checkout@93cb6efe…  # v5`) — except `kodflow/post-commit@main`, unpinned on purpose so a rule fixed there is live here on the next run (the file's header says why).
- `permissions: contents: read` only — nothing in the SDK lane writes back. The one other grant is `id-token: write`, on the `lint-ktn` job alone, for ktn-linter's OIDC licence check: it mints a token, it writes nothing. Never on `bazel`: the grant exports `ACTIONS_ID_TOKEN_REQUEST_URL`, which the entitlement suites read.
- `checks.yml` is the one source of the gates that need no other system. CI does NOT run `golangci-lint` directly (ADR 0004), and runs `go test` directly only where Bazel cannot — other GOOS/GOARCH, and the tests that skip in its sandbox (see Do NOT). It DOES run `govulncheck` directly, per module (`make vuln-check`, ADR 0136): the vulnerability database is the one input Bazel does not carry, which is why ADR 0004's retirement of the old scans left nothing scanning the SDK (#210).
- A retry never turns a red test green. Where a lane tries a failing suite again (`run-test-binaries.sh`, the conformance loops, `linux-init`'s `run.sh`), it is only to name the failure: a suite that passed on a retry fails the job as flaky (`::error::… is flaky on …`). CI detects a flaky test, it never masks one; the flake is a defect to fix in the test or the code.
- A job that loops over modules reads `scripts/ci/go-modules.sh` (ADR 0137). Writing a module list into a workflow is how `tools/` fell out of every 32-bit lane.

## Rules from ADR 0095

Superseded by ADR 0154 (the charter); ADR 0095 stays as the incident's record, and its rules live here.

- **The Windows whole-suite step of `e2e-cross.yml` gates**: no
  `continue-on-error`; a Windows regression fails the job as a macOS one does.
- **A failure is answered on the platform's own terms**: a production bug is
  fixed in the code; a Unix premise in a test — clock resolution, file modes,
  open handles, kernel buffering — is replaced by what the platform promises.
- **A skip is allowed only where the fixture cannot exist**, its message says
  why, and it follows an assertion of the platform's documented contract
  wherever one exists.
- *Lesson*: nineteen packages failed on Windows behind `continue-on-error`, nine
  of them production bugs — a multipart filename decoded per host, a git root
  never matched, a queue that refused every directory among them.

## Do NOT

- Re-introduce a `go test` lane for a platform **Bazel already covers**. That is
  the drift ADR 0004's "single build system" decision exists to prevent: two
  lanes running the same tests on the same platform, disagreeing, with nobody
  sure which is authoritative. A lane for a platform Bazel CANNOT build for is
  the opposite case — `cross-build` and `test-386` exist precisely because
  Bazel here builds for the host, and the alternative to raw `go` there is no
  coverage at all. `go-alone` runs what skips under Bazel, and nothing else.
- Add a `synchronize` or a `paths` filter to `quick.yml` or `bazel-ci.yml`: the
  first repeats the run at each push, the second leaves a required check waiting
  for ever.
- Drop the drift check; gazelle-generated `BUILD.bazel` files must be committed.

## Reference in NOTES.md

Moved unchanged to `.github/workflows/NOTES.md`, under the same titles, and read only by a change that needs its mechanics: `Workflows`; `What a run tests (ADR 0250)`; `Remote cache (optional)`; `lint-ktn (ktn-linter, licensed by OIDC)`; `shell-gates (the gates that need no toolchain)`; `cross-build (the build bar) and test-386 (the runtime bar)`; `docs-site (the docs portal, held to the code)`; `models (the behaviour models, held to the code)`; `bench-ab.yml (the performance lot's A/B)`; `sdk-release.yml (the SDK release lane)`.
