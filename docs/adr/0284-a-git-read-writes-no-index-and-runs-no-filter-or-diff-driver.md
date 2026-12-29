# ADR 0284 — a git read writes no index and runs no filter, diff driver or file monitor a configuration names

- **Status**: Accepted
- **Date**: 2026-12-28
- **Deciders**: SDK maintainers
- **Amends**: [ADR 0100](0100-a-program-reads-what-it-was-built-from-and-asks-git-only-about-a-working-tree.md) (its deferred clean filters)
- **Related**: [ADR 0076](0076-what-a-branch-changed-is-a-value-that-can-say-it-does-not-know.md)
- **Area**: framework
- **Need**: incident

## Context

`framework/git` presents its queries as reads. Two things made them more than
that. `git diff` against the working tree refreshes the stat data it finds stale
and writes the index back. And some configuration keys name a program git runs
while reading: a filter's `clean` or `process`, which ADR 0100 recorded and
deferred, and a diff driver's `textconv`.

Measured on git 2.47: `--no-optional-locks` does not stop `git diff` from
writing the index; `diff.autoRefreshIndex=false` does, and reports every stale,
unchanged file as modified. `textconv` runs on the patch pass. A superproject's
diff runs a filter a submodule's own configuration names, and writes that
submodule's index. A filter marked `required` and emptied fails the command.

## Decision

1. A resolution reads one private copy of the index, made first and removed
   when it ends: the filter names of decision 3, the untracked files and the
   comparisons come from it. It lies outside the repository unless `TMPDIR` is
   inside it, and is then left out of the untracked files. The copy keeps the original's modification time,
   without which git reports some changes as clean. An empty lock file beside
   the copy makes git write no index, and so run no hook a write would run.
   Submodules are covered by `GIT_OPTIONAL_LOCKS=0`.
2. `--no-textconv` joins `--no-ext-diff`, and `diff.submodule=short` keeps a
   diff from running inside a submodule with that submodule's drivers.
   `core.fsmonitor` stays empty, as before.
3. Before a command that reads working-tree content, the runner reads the filter
   names of the repository and of each submodule checked out, and sets for each
   an empty `clean`, an empty `process` and `required=false`. The empty name is a
   name. A name git cannot be given on its command line, one holding `=` or one
   that is no UTF-8, refuses the command on every system, and `Resolve`
   degrades. Submodules are found from the top of the tree git names, and each
   directory is read once.
4. `color.diff=false` and `diff.interHunkContext=0` are pinned, and `diff` and
   `status` take `--ignore-submodules=untracked`: without them a configuration was
   measured to change what the set is read from.
5. `GIT_LITERAL_PATHSPECS` and `GIT_DIFF_OPTS` are overridden on every command,
   and `GIT_CONFIG` is taken out of it: inherited, each was measured to change
   the answer.
6. A file git calls binary has no hunk, and an attribute makes a source file
   one. Its comparison is asked again with `--numstat -z`, and the file is in
   the set whole. A deleted file, and one renamed or copied with its content,
   has no line, as a text file in the same case has none.
7. What git prints is read without the newline that ends it, and nothing else
   is removed: the tree, the git directory or the index may be named with a space, a
   tab or a newline at either end.

## Consequences

- A file a filter manages is compared as it lies in the working tree. Once its
  stat is stale it reads as changed, where the filtered form would not: the set
  is wider, and `Head` may report `Modified`. This is the safe direction.
- The same holds for filters the user's own configuration defines.
- A changed submodule of the repository that `diff.ignoreSubmodules` or `submodule.<name>.ignore`
  hid is in the set, and makes `Head` report `Modified`.
- `Resolve` starts 13 processes in a clone where it started 12, and two more for
  each submodule checked out, and one more for each that has submodules of its
  own. `Head` starts two more. The one more of `Resolve`
  lists the configuration, which no other command answers; the submodules are
  read from the listing of the untracked files. A comparison that holds a binary
  file costs one more.

## Breaking changes

None in the API. The behaviour above changes for trees that use filters.

## Alternatives considered

- `--ignore-submodules=dirty`: a submodule whose only change is in its working
  tree would leave the set.
- `--ignore-submodules=none`: a file nobody added in a submodule would make
  `Head` report `Modified`.
- `--text`, for the lines of a binary file: a large binary that changed would be
  read into memory.
- Emptying only the filters of the repository's own configuration: keeps the
  user's filters running, on files the repository's attributes choose.

## Deferred

- git updates the modification time of a shared index it reads.

## References

- [git-config: `filter.<driver>.*`, `diff.<driver>.textconv`](https://git-scm.com/docs/git-config).
