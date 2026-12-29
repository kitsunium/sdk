# ADR 0283 — pull requests gather in `develop`, and one passage to `main` plays every system and publishes

- **Status**: Accepted; implemented in `.github/workflows/e2e-cross.yml`, `scripts/ci/lanes-verdict.sh`, `scripts/ci/scope.sh`, `scripts/release/cut-tags.sh`, `scripts/release/lib/release-size.sh`, `scripts/release/check-pr-size.sh`, `scripts/release/release-notes.sh` and `.github/workflows/sdk-release.yml`. The branch and the rules that protect it are repository settings. **Amended by [ADR 0287](0287-a-quick-lane-gates-develop-and-one-promotion-proves-main.md)**: a passage is a promotion of a fixed commit, opened and merged by the central command, and `main` requires all it runs.
- **Date**: 2026-12-28
- **Deciders**: the owner's decision of 2026-12-28
- **Amends**: [ADR 0135](0135-a-release-is-sized-by-a-label-a-maintainer-set.md) (§Decision — whose label is read when `main` receives a passage), [ADR 0250](0250-a-pull-request-tests-what-it-touches-and-the-merge-tests-everything.md) (when `e2e-cross.yml` runs, and what it runs on a pull request)
- **Related**: [ADR 0085](0085-both-halves-of-a-release-read-the-same-range.md) (the first-parent walk), [ADR 0171](0171-a-module-per-family-and-a-version-is-never-reused.md) (a label sizes the modules its merge changed)
- **Area**: release
- **Need**: decision

## Context

Every merge into `main` published a release, and every push to every branch started `e2e-cross.yml`: macOS, Windows, three BSDs, illumos, Solaris and seven Linux legs. Ten small pull requests cost ten releases and, their pushes counted, several dozen runs of machines the organisation shares.

## Decision

1. **A pull request targets `develop`.** `develop` publishes nothing. `bazel-ci.yml` gates the pull request there, scoped against the commit of `develop` it names as its base.
2. **A passage is the pull request from this repository's `develop` to `main`.** It is merged with a merge commit, and it publishes, so it needs the maintainer's express agreement each time: no automation merges it, and auto-merge is not armed on it.
3. **`e2e-cross.yml` runs on a pull request to `main` that is not a draft, every night, and by hand.** No push starts it. On a pull request to `main` every lane runs whole, whatever the change reaches. A draft occupies no machine, and going back to draft cancels the run. The nightly run on `main` fills the Go caches.
4. **`cross-platform` is the one verdict of those systems: visible on every pull request to `main`, and not a required status while GitHub lacks macOS machines.** It fails unless every lane succeeded: failed, cancelled and skipped are all red. On a draft the job is skipped under another name, because GitHub counts a skipped required check as passed, so that a rule can require it later without letting a draft through.
5. **A passage is sized by the pull requests it brings.** `cut-tags.sh` replaces it by `develop`'s own first-parent commits that `main` did not hold, and reads each as it reads a commit of `main`: its pull request's label, for the modules that commit changed, the largest kept, a request without a label refused. A contributor's own commits are never read.
6. **A `release:*` label, or a `Release-bump:` request, on the passage itself is refused**, by `check-pr-size.sh` before the merge and by `cut-tags.sh` after it. It would raise every module the passage carries, against the rule of ADR 0171. To size everything at once, dispatch SDK Release with `bump`.
7. **A passage squashed or rebased is refused.** Its one parent leaves no trace of the pull requests it carried; the same dispatch settles it.

A pull request merged straight to `main` — an urgent fix — is sized, tested and published as before, with the other systems played first. `main` is then merged back into `develop`.

## Consequences

- While `cross-platform` is not required, GitHub lets a passage merge with it red or still running: whoever merges reads it first.
- A defect one platform alone shows is found at the passage or by the night, not on the pull request that brought it. A manual run on a branch answers earlier.
- The default branch stays `main`: scheduled runs, `workflow_run` and the caches every branch reads depend on it. An issue a pull request closes by keyword closes when the passage lands.
- `e2e-cross.yml` does not run on a merge queue entry: requiring `cross-platform` and enabling the queue on `main` needs that trigger first.
- The release asks GitHub about every commit of `develop` that touched a released module, instead of one.

## Alternatives considered

- **The largest label over the whole passage, for every module.** One label on one family would raise them all; ADR 0171 ended that.
- **Honour a label on the passage as an override.** Two sources would then size one module, and the wrong one could win unseen. The dispatch input already exists.
- **Read every commit the passage brought in.** That reads the contributors' commits, which ADR 0135 closed.
- **Scope the other systems on a passage.** It is the one run before a release, and it gathers many changes.

## Breaking changes

None for a consumer of the SDK.

## References

- GitHub: a job skipped by a condition reports success, and a required check accepts it.

## Amendment 2026-12-29 — which gate sees a Release-bump request on a passage

This makes decision 6 precise for a `Release-bump:` request. `check-pr-size.sh` reads the labels of a passage and returns before it reads any commit message, so before the merge it refuses a `release:*` label only. A request written in the passage's merge message is seen by `cut-tags.sh` alone, after the merge, which refuses and publishes nothing, and one left in the description has no effect.
