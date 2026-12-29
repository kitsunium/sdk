# ADR 0287 — a quick lane gates `develop`, and one promotion of a fixed commit proves `main`

- **Status**: Proposed on 2026-12-29; accepted when the pull request that brings it is merged. Implemented in `.github/workflows/quick.yml`, `checks.yml`, `bazel-ci.yml`, `e2e-cross.yml`, `net-kernel-gate.yml`, `net-bench-darwin.yml`, `cache-warm.yml`, `.github/flow-policy.json`, `.github/select`, `scripts/ci/go-alone.sh`, `scripts/ci/proved-tree.sh` and `scripts/release/lib/release-size.sh`. The branch rules are repository settings.
- **Date**: 2026-12-29
- **Deciders**: the owner's decisions of 2026-12-28
- **Amends**: [ADR 0283](0283-pull-requests-gather-in-develop-and-one-passage-publishes.md) (what opens and merges a passage, and what `main` requires), [ADR 0250](0250-a-pull-request-tests-what-it-touches-and-the-merge-tests-everything.md) (what a pull request runs, and when everything runs)
- **Related**: [ADR 0135](0135-a-release-is-sized-by-a-label-a-maintainer-set.md) (whose label sizes a release), [ADR 0137](0137-a-lane-that-loops-over-modules-reads-the-census.md), [ADR 0147](0147-the-framework-is-a-module-of-the-sdk-above-pkg.md) (the framework's suite reads its sources)
- **Area**: build
- **Need**: decision

## Context

ADR 0283 made pull requests gather in `develop`. Each push of each one still ran the twelve cross-builds, the 32-bit tests, and, when it touched them, the network gate and the benchmarks: 53 to 64 machine minutes a push, up to 140. The same tree was then tested again by the passage, by the push to `main`, and every night.

The passage followed the moving branch `develop`, so a merge during its run started it again, and its verdict was not required.

## Decision

1. **`quick.yml` gates `develop`.** It starts when a pull request is opened or marked ready, never on a push: a new commit on a ready pull request is refused by `post-commit` until it is marked ready again. It calls `checks.yml`, which plans what the change reaches. `ci-develop` is its one verdict, red on a draft.
2. **A passage is a promotion of a fixed commit.** The central command (kodflow/post-commit) cuts `promote/<12 characters>` at a commit of `develop`, opens the pull request to `main` with its App, and merges it when it is green. `develop` stays open meanwhile. Only an administrator can give that command, and giving it is the express agreement ADR 0283 asks for: nothing else opens or merges a passage.
3. **`bazel-ci.yml` runs everything on a promotion, once, and every red blocks.** `checks.yml` whole, `cross-build`, `test-386`, the other systems (`e2e-cross.yml`) and the network gate (`net-kernel-gate.yml`), under the one verdict `ci-main`. Its first job fails for any other pull request.
4. **A push to `main` tests nothing on a proved tree.** `scripts/ci/proved-tree.sh` asks that the tree be the promoted commit's, and that a promotion was green on it; whatever cannot be read runs everything. The run keeps the name `SDK CI (Bazel)`, which `sdk-release.yml` waits for.
5. **The nightly runs become one weekly run**, whole, on `main`. It sees what moves without a commit and fills the Go caches. The vulnerability scan and the fuzz lanes stay daily.
6. **What Bazel cannot prove on Linux has a lane of its own, `go-alone`.** A module that builds only through `go.work`, and the tests that skip in Bazel's sandbox. On a pull request, `cross-build` and `test-386` were the only ones to see them. The tests are found in the sources by `scripts/ci/go-alone.sh`, and all run as soon as a Go package is reached: some walk folders, which no import shows.
7. **Coverage is a report**: the weekly run and a manual one make it. The framework suites Bazel already runs are not run a second time.
8. **macOS asks for one machine a run**, not three, and the darwin bench has a workflow of its own (`net-bench-darwin.yml`), weekly and by hand: a called job counts in its caller's verdict.
9. **`bench-ab.yml` runs once a promotion**, or by hand on a branch, and still gates nothing.

## Consequences

- A defect one other platform alone shows, a 32-bit one, or a slower network engine is found at the promotion, not on the pull request that brought it. By hand, a branch can ask earlier: `gh workflow run bazel-ci.yml --ref <branch>`, or `e2e-cross.yml` for the systems alone.
- The systems and the network gate block now. A macOS machine GitHub does not give, or a bench that varies, holds a promotion until its failed jobs are run again.
- A promotion is sized as ADR 0283 says: `RELEASE_PASSAGE_JQ` recognises a `promote/` branch of this repository as it does `develop`.
- An urgent fix goes through `develop` too: `main` takes promotions only.
- A pull request from a fork is judged by the same lane, but for ktn-linter and the behaviour models, which need a token or a secret GitHub does not give it. The promotion runs both before `main`.
- The merge queue is not used: the triggers and the notes that prepared for it are gone from these workflows.
- Pull requests save no Bazel cache. `cache-warm.yml` compiles `main` after each promotion and saves the one entry every run reads.

## Alternatives considered

- **Require the full run on every pull request to `develop`.** That is what cost 140 minutes a push.
- **Scope the promotion to what changed since `main`.** It is the one run before a release; a wrong scope would be caught by nothing after it.
- **Skip the push run on `main` altogether.** The release waits for a successful push run of that name; without one it stops silently.
- **Hand the promotion's compiler caches to `main` as an artefact.** Nine gigabytes to upload, download and save, against one build.

## Breaking changes

None for a consumer of the SDK.

## Deferred

- The job `bazel` of `quick.yml` repeats the verdict under the name the ruleset of 2026-12-29 requires. It goes once the first promotion has replaced that ruleset.

## References

- The policy and the promotion command: <https://github.com/kodflow/post-commit/blob/main/flow/README.md>
- GitHub: a run reads the caches of its own ref, of its base branch and of the default branch.
