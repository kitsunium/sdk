# ADR 0254 — a caller may name the reference a branch is compared with, and a name that cannot be used degrades

- **Status**: Accepted
- **Date**: 2026-12-18
- **Deciders**: SDK maintainers; the need of `kodflow/ktn-linter` (#1334 compares a branch with `develop`, #1459 asks the SDK for the mechanism first)
- **Amends**: [ADR 0076](0076-what-a-branch-changed-is-a-value-that-can-say-it-does-not-know.md) — the reference a changed set is computed against is no longer only the resolver's choice
- **Related**: [ADR 0031](0031-policy-zero-values-are-never-inert.md) (a zero value is never an inert policy), [ADR 0074](0074-what-a-public-alias-may-point-at.md) (`Config` stays the engine's), [ADR 0158](0158-distribution-mechanisms-are-the-frameworks-not-the-sdks.md) (the domain lives in the framework)
- **Area**: framework
- **Need**: decision

## Context

`Resolve` compares the branch with one reference, and the caller cannot say which. It reads `origin/HEAD`, and when that does not resolve it tries `origin/main`, `origin/master`, `main` and `master`, in that order. A repository whose work integrates on `develop` and promotes to `main` has a branch whose real starting point is `develop`: against `main`, every commit `develop` is ahead by counts as the branch's own, and a scoped review or test selection widens by exactly that much.

The default is right for the common repository and stays as it is. What is missing is a way for the caller, who knows its own integration branch, to state it.

## Decision

1. **A field of `Config`: `BaseRef string`.** It is named after `Resolution.BaseRef`, the field that already reports the reference a changed set was computed against: what the caller names in and what the resolution reports out are the same word. `Base` alone was rejected, because it would sit beside a `BaseRef` and a `BaseSHA` that mean the same thing under another spelling.
2. **Empty is today's behaviour, unchanged** (ADR 0031): `origin/HEAD`, then the candidate list. The default reference is not changed.
3. **A named reference is used alone.** There is no fallback to `origin/HEAD` or the candidates: a caller that asked for `develop` and was answered against `main` got a confident answer to a question it did not ask, which is the failure ADR 0076 exists to prevent. The name is looked up in git's namespaces in a fixed order, `refs/heads/<name>`, `refs/remotes/<name>`, `refs/tags/<name>` — a name already beginning with `refs/` is taken as written — and the first that holds the name wins: `show-ref --verify --quiet <full>` exiting 1 means absent and moves to the next namespace, while any other failure (a ref naming a missing object, a damaged repository, a cancelled context) stops the search, and so does a found ref that is not a commit (`rev-parse --verify --quiet <full>^{commit}`) — both degrade, naming the requested reference, because a lower namespace answering for a name a higher one holds is the same wrong answer. It is not left to `rev-parse`'s own order, where a tag outranks a branch: a tag `develop` on `HEAD` would have emptied the set. Git is then handed the full name, so nothing else can be meant. A tag of a blob or a tree is refused like a missing name.
4. **A name that cannot be used degrades, with a reason that names it.** `Resolve` still returns no error and the rule "a doubt gives a degraded result" is untouched: an unresolved name gives `FullFallback` and `base ref "x" unresolved`, and a value that is not a reference name gives `base ref "x" refused: not a reference name`. The reason quotes the value (`%q`), so a control byte cannot split a log line.
5. **The shape is checked before any git invocation, and only a name passes.** A value is refused when it starts with `-` (an option in disguise: `-x`, `--output=…`), holds a space, a control byte or DEL, one of the characters `git-check-ref-format` forbids and revision syntax uses (`~ ^ : ? * [ \`), `..` or `@{`, or is `@`. Without this, `HEAD~0` or `HEAD^{commit}` would pass the existence probe, make the merge-base `HEAD` itself, and yield an empty set that is not a degrade. This is a refusal of what is not a name, not a re-implementation of `check-ref-format`: whether the name exists stays git's answer. A commit id and `HEAD` are not names either: they match no namespace above and degrade as unresolved. The runner's existing hardening applies to the probe as to every other invocation.
6. **`Resolution.BaseRef` reports the name as the caller spelled it**, and `BaseSHA` the merge-base, as for a default, although git was handed the full name.

## Consequences / Semantics

- A branch cut from `develop` and compared with `develop` lists only its own commits; compared with the default, it also lists `develop`'s lead over `main`. A test fixes both lists on one repository.
- A consumer that sets nothing sees no difference: the zero `Config` answers the same value for the same repository.
- The merge-base is still computed from `HEAD`, and the staged, unstaged and untracked sources are unchanged: only the point the committed delta starts from moves.
- The SDK does not guess a caller's integration branch. Reading it from a repository setting or a file was considered and left to the caller, which already owns that knowledge.

## Breaking changes

None. `Config` gains a field whose zero value is the previous behaviour; every keyed literal compiles unchanged (the SDK is v0, ADR 0040).

## Alternatives considered

### Why not a list of candidates

A caller naming `develop` and `main` in order would be answered against `main` whenever `develop` is missing — the silent substitution the single name exists to prevent.

### Why not read the configuration of the repository

A `branch.<name>.base` or a hosting-side setting is one more source that can disagree with what the caller knows, and one more place a repository the caller does not control (ADR 0076) can steer the answer.

### Why not accept any revision expression

`HEAD~3`, a SHA or `A...B` would work through `rev-parse`, but `HEAD~0` and `HEAD^{commit}` then give an empty, non-degraded set, and the field is documented as a reference name: accepting expressions widens what a value can mean.

## Deferred

- Naming a commit by its SHA as the reference: possible later, with its own rule. (A tag already works, by decision 3.)
- Reporting, in the resolution, whether the reference was the caller's or the default's: the caller already knows, since it set the field.

## References

- `framework/internal/service/git/config.go` (`Config.BaseRef`), `resolve.go` (`chooseBaseRef`, `isRefName`)
- `framework/internal/service/git/resolve_baseref_external_test.go`
- `design/framework/git.yaml`
