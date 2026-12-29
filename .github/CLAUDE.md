<!-- updated: 2026-10-25T20:00:00Z -->
# .github/

## Purpose

GitHub-side configuration for the SDK repo: the workflows — the SDK lanes, the scans, the runtime suites, the docs and the benchmarks, each described in `workflows/CLAUDE.md` — and Dependabot. No workflow is inherited from a template any more: the template's `release.yml` was deleted in #260, and its image build went with the devcontainer itself (ADR 0153).

## Contents

| Path | Role |
|---|---|
| `workflows/quick.yml`           | The gate of a pull request to `develop`: what the change reaches of `checks.yml`; `ci-develop` is its verdict |
| `workflows/checks.yml`          | Called by the two lanes: drift check, build, race tests, alloc lane, guards, lint, the tests Bazel skips, the shell suites, the models, the docs portal — see `workflows/CLAUDE.md` |
| `workflows/bazel-ci.yml`        | `SDK CI (Bazel)`: everything, once, on a promotion to `main` and every Monday — `checks.yml` whole, the cross-build and 386 matrices, `e2e-cross.yml`, `net-kernel-gate.yml`; `ci-main` is its verdict |
| `workflows/cache-warm.yml`      | Compiles `main` after a promotion and saves the Bazel cache every run reads |
| `flow-policy.json`, `select`    | The two lanes as kodflow/post-commit reads them; which of the gates that read no Go package a change reaches |
| `workflows/post-commit.yml`     | The other required check: no AI attribution in the history, conventional subjects, no credentials |
| `workflows/sdk-release.yml`     | Tags a release after a green `SDK CI (Bazel)` run on `main` — after a passage, one release for all it brought |
| `workflows/release-size.yml`    | The size a pull request would publish, asked before it merges |
| `workflows/vuln-scan.yml`       | Daily govulncheck over every module |
| `workflows/e2e-cross.yml`       | Runtime tests on Linux (unprivileged, as root under systemd and OpenRC, and on the Debian, Fedora and Alpine kernels in QEMU/KVM guests), macOS, Windows, the three BSDs, illumos and Solaris — called by a promotion and the weekly run, and by hand |
| `workflows/docs-deploy.yml`     | Builds and deploys the versioned docs portal |
| `workflows/bazel-bench.yml`     | Kernel benchmarks, on demand or weekly |
| `workflows/net-kernel-gate.yml` | The network engines' merge gate: path filter, kernel lanes failing closed on `requiredBackends`/`requiredCaps`, engine A against engine B judged by `tools/netgate`, and the `net-kernel-gate` verdict; called by a promotion and the weekly run, and by hand |
| `workflows/net-default-change.yml` | The `net:default-change` label's `Override:` block, held to the capability registry |
| `dependabot.yml`                | Weekly `github-actions` ecosystem updates, `chore:` commit prefix, `dependencies` label |

## Two branches (ADR 0283, ADR 0287)

- **A pull request targets `develop`.** `quick.yml` gates it, when it is opened or marked ready, never on a push. After a new commit, ask again: `gh pr ready --undo N && gh pr ready N`. Nothing is published. Its `release:*` label is set on it, before or after its merge, until the release runs.
- **A promotion publishes.** `bash scripts/promote.sh kitsunium/sdk`, in kodflow/post-commit, takes a fixed commit of `develop` to `main`: it opens the pull request, `bazel-ci.yml` runs everything, and it merges by itself once green. The command is the maintainer's express agreement: never give it without that. It takes no `release:*` label.
- **`main` takes promotions only.** An urgent fix goes to `develop`, then is promoted.
- A red promotion: when a machine failed, "Re-run failed jobs", then the same command. Otherwise correct it on `develop`, then the same command.
- **Delete no run** of `quick.yml` or `bazel-ci.yml` while its pull request is not promoted: the command reads them.
- The default branch stays `main` (schedules, `workflow_run` and the shared caches depend on it).

## Conventions

- `ubuntu-latest` runners, except where the platform is the point (`e2e-cross.yml`'s macOS and Windows cells — its BSDs, illumos, Solaris and distro-kernel legs run in VMs on `ubuntu-latest`); no workflow uses a self-hosted runner); action references SHA-pinned with a trailing `# vX` version comment, except `kodflow/post-commit@main`, unpinned on purpose.
- `permissions: contents: read` at the workflow root unless a step needs more; a grant one job needs is made at that job, never at the root — `checks.yml`'s `lint-ktn` job alone holds `id-token: write` (its callers grant it to the call), for ktn-linter's OIDC licence check — never the `bazel` job, whose entitlement suites read the variable that grant exports.
- Concurrency group `${{ github.workflow }}-${{ github.ref }}` with `cancel-in-progress: true` so rapid re-pushes do not corrupt Bazel caches — except where a run must never be cut short: `sdk-release.yml` (a tag push in flight), and `docs-deploy.yml` do not cancel.
- Authenticate via `GITHUB_TOKEN`, the runner's OIDC token where a third party verifies the run itself (`kodflow/ktn/setup`, ktn-linter's licence), or a repository secret where neither reaches; never inline secrets.

## Do NOT

- Add a `go test` lane for a platform Bazel already covers. The source of truth is `bazel test --config=race //...`; `cross-build` and `test-386` run raw `go` only because Bazel here builds for the host (see `workflows/CLAUDE.md` §Do NOT).
- Bring a template's workflows back from a sync — `release.yml` (#260) or the devcontainer image build (ADR 0153). Neither built anything this repository ships.

## Subtree

- `workflows/` — see `workflows/CLAUDE.md`
