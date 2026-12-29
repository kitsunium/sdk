<!-- updated: 2026-10-05T00:00:00Z -->
# framework/internal/service/git/

## Purpose

Implements the `core/git` contract by shelling out to the **git binary** (ADR
0076). No VCS library: git's own porcelain is the contract. Stdlib plus
`framework/internal/core/git` and `internal/kernel/errs`.

It was the SDK library's `internal/service/vcs/git` until ADR 0158 moved the
domain into the framework, where its contract is named `git` too. It declares no
code of its own: it emits the core's `0.2.33.*` sentinels.

## Contents

| File | Role |
|---|---|
| `exec.go` | the hardened runner — `runGitOutput`, `runGitWith`, `runGitBlob`, `gitProbe`, `gitProbeStatus`, `hardenedGitConfig`, `extDiffGuard` |
| `index.go` | `privateIndex` — the copy of the index the working-tree comparison reads, and git never writes |
| `resolve.go` | `Resolve`, the four diff sources it folds together, `shallowState`, `spelledTopLevel`, `chooseBaseRef` / `isRefName` (the reference, ADR 0254) |
| `filters.go` | `filterGuard` — the overrides that leave every configured filter, a submodule's included, with nothing to run |
| `diff_parse.go` | unified-diff and `--name-status -z` parsing, each path filtered through `IncludeFunc` |
| `changed_set.go` | `ChangedSetValue`, the concrete `core/git.ChangedSet`, and its `spelledAs` rewrite |
| `changed_set_compliance.go` | the compile-time proof that `ChangedSetValue` satisfies `core/git.ChangedSet` |
| `config.go` | `Config` — where the repository is, the caller's file filter (`IncludeFunc`) and the reference to compare with (`BaseRef`, ADR 0254) |
| `gitdir.go` | `GitDir`, memoized per root and re-validated on every call |
| `show.go` | `ShowFile` — a blob at a commit, or the two refusals |
| `head.go` | `Head` + `HeadValue` — HEAD's commit, its committer date, tracked changes; `committerTime` reads the raw commit object (ADR 0100) |

## How it works

This prose was the package's hand-written README. The README is now
written by `tools/genindex` from `docs/api`, as every framework package's is
(framework/CLAUDE.md rule 3), so it lives here.

### Resolve degrades, it does not fail

Every condition that prevents a trustworthy answer — no repository, a shallow
clone, an unresolved default branch, no merge-base, a git invocation that failed
or timed out — yields a `ResolutionValue` with `FullFallback` set and a `Reason`.
A partially collected set is discarded rather than returned.

"Nothing changed" and "I could not tell what changed" are opposite instructions
to a caller. A resolver that answered the second with an empty set would make a
scoped review pass on a branch it never examined.

### What the set spans

Four sources, because a review that ignored uncommitted work would contradict
what the author sees:

| Source | Command |
|---|---|
| the branch's contribution | `diff <merge-base> HEAD` |
| staged | `diff --cached` |
| unstaged | `diff` |
| untracked | `ls-files -t --stage --others --exclude-standard`, which also names the submodules |

Everything that reads the index reads one private copy of it, made first.

Renames and copies are detected (`-M -C`). A pure rename or a deletion marks the
file and its directory touched while contributing no line range.

### Which files count is the caller's

`Config.Include` decides. Nil admits everything. A Go tool passes a `.go` suffix
test and a generated-file probe — which is what the source implementation
hard-coded, and what this package deliberately does not.

### Hostile repositories

`.git/config` travels with a clone and several keys make git execute a command
the repository chose. Every invocation goes through the runner, which applies
`hardenedGitConfig`, `--no-ext-diff` and `--no-textconv`, and empties the
configured filters before a command that reads the working tree (ADR 0284). See `CLAUDE.md` for what is hardened, what is deliberately
not, and the measurements behind both.

### Errors

| Sentinel | When |
|---|---|
| `coregit.CommandFailed` | a git subcommand exited non-zero; the command line and stderr travel in `Private` |
| `coregit.RepositoryUnresolved` | the root path could not be made absolute |

### See also

- `framework/git` — the public facade
- `framework/internal/core/git` — the `ChangedSet` port and the value types
- ADR 0076 — the decision, its alternatives, and what it defers

## Rules from ADR 0087

Superseded by ADR 0154 (the charter); ADR 0087 stays as the incident's record, and its rules live here.

- **The caller's spelling of the root and git's canonical one both answer**,
  recorded at build time so a query stays one map lookup — the root only, never
  another link in a queried path.
- **A probe that did not answer degrades** (`shallowState` reports whether it
  KNOWS); it is never folded into a guess.
- **`origin/HEAD` is verified in the invocation that reads it**: `rev-parse
  --verify --quiet --abbrev-ref refs/remotes/origin/HEAD`, the full ref path, so
  a planted `refs/origin/HEAD` cannot steer it.
- **The diff prefixes are pinned** (`diff.srcPrefix`, `dstPrefix`,
  `mnemonicPrefix`, `noprefix`): keys that execute nothing and still misfile
  every line range.
- **What a diff holds is pinned**: `color.diff=false`, `diff.submodule=short`
  (the inline form diffs the submodule with its own drivers),
  `diff.interHunkContext=0`. `diff` and `status` take
  `--ignore-submodules=untracked`, which beats `diff.ignoreSubmodules` and
  `submodule.<name>.ignore`. A driver name may be
  empty (`filter..clean`): `filterGuard` empties that one too.
- **The submodule walk starts from the top git names** (`rev-parse
  --show-toplevel`), never from the directory git is run in, and reads each real
  directory once. A filter name `-c` cannot carry (`=`, no UTF-8) is refused.
- **Inherited variables that change an answer are overridden**
  (`fixedEnvironment`): `GIT_LITERAL_PATHSPECS`, `GIT_DIFF_OPTS`; `GIT_CONFIG`
  is taken out.
- **A name git prints is read whole**: the runner drops git's last newline and
  nothing else. Never `TrimSpace` an output that can hold a path.
- **A file git calls binary is in the set whole** (`addBinaryFiles`): an
  attribute gives a source file no hunk. Never `--text`. A deleted one, and one
  renamed or copied with its content, has no line (`movedUnchanged`).
- **`ShowFile` classifies on the failure path**, the commit probed before the
  path; the `GitDir` memo is re-validated by two `os.Lstat` and `os.SameFile`.
- *Lesson*: a repository reached through a link resolved, was neither degraded
  nor empty, and answered false for every edited file — under-reporting is the
  one direction this domain must never move in.

## What a resolution costs

13 git processes in a clone, 16 where only a local `main` exists, whatever the
number of files, two more for each submodule checked out, and one more for each
that has submodules itself, and one more for each
comparison that holds a file git calls binary. `TestResolveStartsAFixedNumberOfGitProcesses` pins both, and git
counts them (`GIT_TRACE2_EVENT`), not a shim. A change to that number updates the
test and `BENCH.md` §1 together.

## Rules from ADR 0254

- **A named `BaseRef` is the only candidate.** Never fall back to the default branch for it: that answers a question the caller did not ask.
- **Refuse the shape before git sees it.** `isRefName` rejects a leading `-`, space, control byte, DEL and revision syntax (`~ ^ : ? * [ \`, `..`, `@{`, `@`); it does not judge existence.
- **Look a name up by namespace.** `namedRefCandidates`: heads, remotes, tags — never `rev-parse`'s own order, where a tag outranks a branch.
- **Tell an absence from a failed probe.** `gitProbeStatus`: `show-ref` exit 1 is absent and tries the next namespace; any other failure, or a found ref that is not a commit, degrades — never falls through to a lower namespace (a tag `develop` on HEAD would empty the set undegraded).

## Do NOT

- Add a git invocation that bypasses `runGitWith` / `runGitOutput`. The
  hardening is applied there, once.
- Compare the working tree through the repository's own index. `git diff`
  rewrites it when stat data is stale, `--no-optional-locks` does not stop it,
  and `diff.autoRefreshIndex=false` changes the answer: use `privateIndex`, and
  keep the copy's modification time.
- Run a subcommand that reads working-tree content without adding it to
  `worktreeSubcommands`: it would run the repository's filters.
- Return a partial `ChangedSetValue` from a failed collection. Degrade.
- Reintroduce a suffix or generated-file test in this package. It belongs to the
  caller, and `Test_parseNameStatus` pins both directions.
- Read a decision out of git's stderr. It is localised, and a refusal that
  depends on the operator's language is a refusal that changes under `LC_ALL`.
- Add `--find-copies-harder`. `-C` alone only offers a copy whose SOURCE was
  modified in the same changeset, so the source always carries its own record
  and the copy marking adds nothing — which is the whole of why ADR 0076
  §Deferred's copy entry closes without a code change.
  `TestACopysSourceIsAlreadyInTheSetForItsOwnReason` pins the record shapes that
  reasoning rests on.

## Verification

```sh
bazel test --config=race //framework/internal/service/git:git_test
(cd framework && GOWORK=off go test -race ./internal/service/git/...)
```

## Reference in NOTES.md

Moved unchanged to `framework/internal/service/git/NOTES.md`, under the same titles, and read only by a change that needs its mechanics: `Why-this-shape`; `Running against a repository you do not control`; `Two spellings of one root, and only two`; `A probe that did not answer is not an answer`; `Never a silent empty diff`; `Membership is resolved twice, on purpose`; `The file filter is the caller's`; `The memo is re-validated, not merely stored`; ``ShowFile` has two refusals and they mean different things`; ``Head` reads three facts and trusts none of them to `git log``.
