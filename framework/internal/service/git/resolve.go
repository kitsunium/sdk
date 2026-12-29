package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	coregit "github.com/kitsunium/sdk/framework/internal/core/git"
)

// originHEAD is the remote-tracking symbolic ref that names the default branch.
// It is spelled in full rather than as "origin/HEAD" so rev-parse resolves the
// remote-tracking ref and cannot be steered onto a refs/origin/HEAD a
// repository planted higher in its search order.
const originHEAD string = "refs/remotes/origin/HEAD"

// asciiDEL is the one control byte above the space, which a reference name may
// not hold any more than it may hold the bytes below it.
const asciiDEL byte = 0x7f

// refSyntaxBytes are the printable bytes git-check-ref-format forbids in a
// reference name, which revision syntax gives a meaning of its own.
const refSyntaxBytes string = "~^:?*[\\"

// separator is the OS path separator as a string, for the prefix and suffix
// tests that rewrite one spelling of the repository root into the other.
const separator string = string(filepath.Separator)

// diffFailedReason is the reason given for a set whose comparisons could not be
// made.
const diffFailedReason string = "git diff failed or timed out — everything in scope"

var (
	// defaultBranchCandidates are the fallback refs tried, in order, when
	// origin/HEAD does not resolve the default branch symbolically.
	defaultBranchCandidates = []string{"origin/main", "origin/master", "main", "master"}

	// diffBaseArgs is the fixed `git diff` argument prefix shared by every diff
	// source: minimal context (-U0) with rename (-M) and copy (-C) detection.
	diffBaseArgs = []string{"diff", "-U0", "-M", "-C"}

	// nameStatusBaseArgs is the fixed argument prefix of the membership pass:
	// NUL-separated (-z), never c-quoted file statuses with the same rename
	// (-M) and copy (-C) detection as diffBaseArgs, immune to exotic filenames
	// (spaces, tabs, newlines, non-ASCII) that defeat unified-diff headers.
	nameStatusBaseArgs = []string{"diff", "--name-status", "-z", "-M", "-C"}

	// numstatBaseArgs is the fixed argument prefix of the pass that names the
	// binary files, with the same rename and copy detection.
	numstatBaseArgs = []string{"diff", "--numstat", "-z", "-M", "-C"}
)

// fullFallback builds a ResolutionValue signalling the degrade, with the given
// reason. Nil Set + FullFallback=true is the contract a caller checks to treat
// everything as in scope.
func fullFallback(reason string) coregit.ResolutionValue {
	//: Nil Set + FullFallback=true is the documented degrade signal.
	return coregit.ResolutionValue{FullFallback: true, Reason: reason}
}

// Resolve computes the changed set for the repository containing cfg.Root
// (a directory hint; "" resolves from the current working directory).
//
// It is fail-safe by design: any condition that prevents a trustworthy diff
// (no repository, shallow clone, unresolved default branch, no merge-base)
// yields a ResolutionValue with FullFallback=true and a Reason — never an error
// and never a silent empty diff. The caller degrades to treating everything as
// in scope, and surfaces Reason.
//
// That asymmetry is the whole design. "Nothing changed" and "I could not tell
// what changed" are opposite instructions to a caller, and a resolver that
// returned an empty set for the second would make a review pass on a branch it
// never looked at.
func Resolve(ctx context.Context, cfg Config) coregit.ResolutionValue {
	//: A named reference that is not a name is refused first, before any git
	//: invocation and whatever the repository turns out to be, so the caller is
	//: told its value was wrong rather than that the repository was unusable.
	if cfg.BaseRef != "" && !isRefName(cfg.BaseRef) {
		//: Degrade loudly, quoting the value as given.
		return fullFallback(refusedBaseRef(cfg.BaseRef))
	}
	root, spelled, ok := repoTopLevel(ctx, cfg.Root)
	//: No repository → everything in scope (the documented fallback).
	if !ok {
		//: Degrade loudly: everything is in scope.
		return fullFallback("not a git repository — everything in scope")
	}
	shallow, known := shallowState(ctx, root)
	//: A probe that did not answer is not a repository with full history.
	if !known {
		//: Degrade loudly rather than guess the answer git refused to give.
		return fullFallback("shallow probe failed — everything in scope")
	}
	//: A shallow clone lacks the history needed for a trustworthy merge-base.
	if shallow {
		//: Degrade loudly rather than trust truncated history.
		return fullFallback("shallow clone — everything in scope")
	}
	baseRef, reason := chooseBaseRef(ctx, root, cfg.BaseRef)
	//: No usable reference → cannot define "changed vs" anything.
	if reason != "" {
		//: Degrade loudly: everything is in scope.
		return fullFallback(reason)
	}
	//: The resolution reports the reference as the caller spelled it, while git
	//: is handed the full name chooseBaseRef settled on.
	reported := baseRef
	//: A named reference keeps its own spelling in the answer.
	if cfg.BaseRef != "" {
		reported = cfg.BaseRef
	}
	baseSHA, ok := mergeBase(ctx, root, baseRef)
	//: Unrelated histories / unborn branch → no comparison point.
	if !ok {
		//: Degrade loudly: everything is in scope.
		return fullFallback("no merge-base with " + reported + " — everything in scope")
	}
	//: One process answers both: the commit, then the index git reads, which
	//: the working-tree comparison copies.
	answer, err := runGitOutput(ctx, root, "rev-parse", "HEAD", "--git-path", "index")
	headSHA, indexPath, both := strings.Cut(answer, "\n")
	//: An unresolved HEAD (empty repo) → everything in scope.
	if err != nil || !both {
		//: Degrade loudly: everything is in scope.
		return fullFallback("HEAD unresolved — everything in scope")
	}

	set := newChangedSetValue(root, spelled)
	//: A git failure or timeout while collecting the diff yields a PARTIAL
	//: changed-set; surfacing that would silently hide real issues. Degrade
	//: loudly to a full scan instead (fail-safe: never a silent empty diff).
	read := treeRead{base: baseSHA, head: headSHA, index: indexPath}
	if reason, err := collectChanges(ctx, root, read, set, cfg.Include); err != nil {
		//: Degrade loudly, saying which reading failed.
		return fullFallback(reason)
	}

	//: Successful resolution — the set is trustworthy.
	return coregit.ResolutionValue{
		Set:     set,
		BaseRef: reported,
		BaseSHA: baseSHA,
		HeadSHA: headSHA,
	}
}

// repoTopLevel resolves the repository root from a hint directory; an empty
// hint resolves from the process working directory.
//
// It answers with TWO spellings of one directory. canonical is git's own
// --show-toplevel, in the operating system's path form, which every recorded
// path is built from. asSpelled is the same directory named the way the caller
// named it, and is empty unless the caller's spelling differs from git's — a
// symbolic link git resolved away, or on Windows an 8.3 short name git
// expanded — so without it a caller whose paths use that spelling queries a
// set keyed under a root it never spells.
func repoTopLevel(ctx context.Context, hint string) (canonical, asSpelled string, ok bool) {
	start := hint
	//: An empty hint means "the repository around the working directory".
	if start == "" {
		start = "."
	}
	abs, err := filepath.Abs(start)
	//: An unresolvable hint cannot anchor a repo lookup.
	if err != nil {
		//: Signal "no repo" so the caller falls back.
		return "", "", false
	}
	out, err := runGitOutput(ctx, abs, "rev-parse", "--show-toplevel")
	//: A git failure means the hint is not inside a repo.
	if err != nil {
		//: Signal "no repo".
		return "", "", false
	}
	//: git prints '/'-separated paths on every platform, Windows included,
	//: while every recorded path is built by filepath.Join in the OS's own
	//: form. Keyed raw, the root was `C:/…` against entries under `C:\…` on
	//: Windows, so the alias rewrite — a prefix match on the root — never
	//: matched, and every query through the caller's spelling answered false.
	canonical = filepath.Clean(out)
	asSpelled, _ = spelledTopLevel(abs, canonical)
	//: Resolved top-level, plus the caller's own spelling of it when it differs.
	//: A hint that already reaches the root directly yields no second spelling,
	//: and "" is exactly what the changed set reads as "there is none".
	return canonical, asSpelled, true
}

// spelledTopLevel returns the repository top-level named the way the caller
// named it, or "" when the caller's path already reaches it directly.
//
// The links are resolved here only when the hint is not already inside the
// canonical root — which is the ordinary case, so the ordinary case pays
// nothing (the filter walk resolves its own: see realDirectory). What they buy is an O(1) prefix rewrite
// on every later query instead of a syscall per query.
//
// Both sides are resolved before they are compared. The hint, because that is
// where the caller's indirection lives. The canonical root, because what git
// resolves is git's business and differs by platform: on Windows it expands an
// 8.3 short name (`RUNNER~1`, which is how %TEMP% is spelled on a CI runner)
// and EvalSymlinks does too, but whether it follows a link is the git build's
// choice. Comparing git's answer to a fully resolved hint would name no alias
// whenever the two stopped at different places.
func spelledTopLevel(absHint, canonical string) (alias string, ok bool) {
	clean := filepath.Clean(absHint)
	//: The caller is already speaking git's spelling — nothing to alias.
	if clean == canonical || strings.HasPrefix(clean, canonical+separator) {
		//: No alias.
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(clean)
	//: A hint whose links do not resolve keeps the purely lexical behaviour.
	if err != nil {
		//: No alias.
		return "", false
	}
	root, rootErr := filepath.EvalSymlinks(canonical)
	//: A root that no longer resolves is compared as git spelled it.
	if rootErr != nil {
		root = canonical
	}
	//: The alias is the hint with its in-repository tail stripped back off.
	return trimRepoTail(clean, root, resolved)
}

// trimRepoTail removes from clean the path the resolved hint holds below
// canonical, leaving the caller's spelling of the top level. It returns ""
// when the resolved hint is not under canonical, or when the tail is not
// literally present in the caller's spelling — which is the case where the
// indirection sits inside the last components and no prefix can describe it.
func trimRepoTail(clean, canonical, resolved string) (alias string, ok bool) {
	rel, err := filepath.Rel(canonical, resolved)
	//: A hint that does not sit under the canonical root cannot name it.
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+separator) {
		//: No alias.
		return "", false
	}
	//: The hint IS the top level, spelled the caller's way.
	if rel == "." {
		//: The whole hint is the alias.
		return clean, true
	}
	trimmed, cut := strings.CutSuffix(clean, separator+rel)
	//: Without a literal tail match the alias would be a guess, so there is none.
	if !cut {
		//: No alias.
		return "", false
	}
	//: The caller's spelling of the top level.
	return trimmed, true
}

// shallowState reports whether the repository is a shallow clone, and whether
// the probe answered at all.
//
// Those are two facts and only one of them is safe to guess. A probe that
// fails — a git too old for the flag, a git that is not there, a repository
// that became unreadable between two invocations — has told us nothing, and
// nothing is not "full history": reading it that way hands back a set scoped
// against history that was truncated. known=false is what makes Resolve
// degrade instead of computing a diff it cannot trust.
func shallowState(ctx context.Context, root string) (shallow, known bool) {
	out, err := runGitOutput(ctx, root, "rev-parse", "--is-shallow-repository")
	//: The probe did not run — we know nothing, and nothing is not "false".
	if err != nil {
		//: Unknown: Resolve degrades.
		return false, false
	}
	//: git answers with exactly two words, and anything else is a git whose
	//: output this package was not written against.
	switch out {
	//: git's own word for a truncated history.
	case "true":
		//: Shallow, and we know it.
		return true, true
	//: git's own word for full history — stated by git, not assumed by us.
	case "false":
		//: Not shallow, and we know it.
		return false, true
	//: Anything else is a git whose answer we cannot read.
	default:
		//: Unknown: Resolve degrades.
		return false, false
	}
}

// chooseBaseRef returns the reference the branch is compared with, or the
// reason none could be used. An empty request keeps the resolver's default; a
// named one is the only candidate, so it never falls back to the default. A
// named reference is returned as the full name it resolved to; Resolve has
// already refused one that is not a name.
func chooseBaseRef(ctx context.Context, root, requested string) (ref, reason string) {
	//: No request: today's behaviour, byte for byte.
	if requested == "" {
		//: The default branch, or the reason there is none.
		if def, ok := resolveBaseRef(ctx, root); ok {
			//: A verified default-branch ref.
			return def, ""
		}
		//: Nothing to compare against.
		return "", "default branch unresolved — everything in scope"
	}
	//: A name is looked up in git's namespaces in a fixed order, not through
	//: rev-parse's own: there a tag outranks a branch, so a tag named develop
	//: on HEAD would silently make the set empty.
	for _, full := range namedRefCandidates(requested) {
		//: show-ref --verify wants EXACTLY this ref: rev-parse would expand the
		//: name again and find refs/tags/<full> for a full name, so a tag spelled
		//: refs/heads/origin/develop would answer for a remote-tracking branch.
		present, err := gitProbeStatus(ctx, root, "show-ref", "--verify", "--quiet", full)
		//: Only exit status 1 is an absence. Any other failure — a ref naming a
		//: missing object, a damaged repository, a cancelled context — leaves the
		//: namespace undecided, and a lower one must not answer in its place.
		if err != nil {
			//: Stop: everything in scope, naming what was asked for.
			return "", fmt.Sprintf("base ref %q unreadable — everything in scope", requested)
		}
		//: Absent here: the next namespace.
		if !present {
			continue
		}
		//: ^{commit} makes a tag of a blob or a tree fail: only a commit can be
		//: a merge-base. The name was found, so a failure here ends the search
		//: as well: a lower namespace holding the same name is not what the
		//: caller meant.
		isCommit, err := gitProbeStatus(ctx, root, "rev-parse", "--verify", "--quiet", full+"^{commit}")
		//: Found but unusable, whatever the reason.
		if err != nil || !isCommit {
			//: Stop: everything in scope, naming what was asked for.
			return "", fmt.Sprintf("base ref %q is not a readable commit — everything in scope", requested)
		}
		//: The first namespace that holds the name; the full name is what git gets.
		return full, ""
	}
	//: Named, so the caller sees which reference was missing; never main.
	return "", fmt.Sprintf("base ref %q unresolved — everything in scope", requested)
}

// refusedBaseRef is the reason Resolve gives for a BaseRef that is not a
// reference name. %q keeps a control byte out of the log.
func refusedBaseRef(requested string) string {
	//: The one wording both the early check and the tests rely on.
	return fmt.Sprintf("base ref %q refused: not a reference name — everything in scope", requested)
}

// namedRefCandidates lists the full reference names a caller's name can mean,
// in the order they are tried: a local branch, a remote-tracking branch, a tag.
// A name that already begins with refs/ is taken as fully spelled.
func namedRefCandidates(name string) []string {
	//: Already a full name: nothing to prefix.
	if strings.HasPrefix(name, "refs/") {
		//: The caller chose the namespace.
		return []string{name}
	}
	//: Branches before tags, as a caller who writes "develop" means the branch.
	return []string{"refs/heads/" + name, "refs/remotes/" + name, "refs/tags/" + name}
}

// isRefName reports whether s can be handed to git as a reference NAME, and not
// as a revision expression or an option.
//
// It refuses what git would read as something else: a leading '-' is an option;
// a space, a control byte or DEL cannot occur in a reference name at all, and
// can split a value into arguments; and the characters git-check-ref-format
// forbids — '~', '^', ':', '?', '*', '[', '\\', "..", "@{" and a lone '@' —
// are exactly the ones that turn a name into an expression (HEAD~0,
// HEAD^{commit}, a range, a path in a tree), which resolves to a commit without
// being a branch and so would pass the existence probe. It does not judge
// whether the reference exists; that is git's answer to give.
func isRefName(s string) bool {
	//: An option in disguise, nothing at all, or revision syntax.
	if s == "" || s[0] == '-' || isRevisionSyntax(s) {
		//: Not a reference.
		return false
	}
	//: Byte loop: every forbidden byte is ASCII, and UTF-8 never reuses one.
	for i := range len(s) {
		//: Space, control bytes and DEL cannot be part of a reference name.
		if s[i] <= ' ' || s[i] == asciiDEL || strings.IndexByte(refSyntaxBytes, s[i]) >= 0 {
			//: Not a reference.
			return false
		}
	}
	//: A plausible name; git decides whether it exists.
	return true
}

// isRevisionSyntax reports the multi-byte spellings of a revision expression
// that no single forbidden byte catches: the lone "@" (HEAD), a range ("..")
// and a reflog selector ("@{").
func isRevisionSyntax(s string) bool {
	//: Each of the three is meaningful to rev-parse and illegal in a name.
	return s == "@" || strings.Contains(s, "..") || strings.Contains(s, "@{")
}

// resolveBaseRef resolves the default-branch ref, preferring the symbolic
// origin/HEAD and falling back to a fixed candidate list.
func resolveBaseRef(ctx context.Context, root string) (string, bool) {
	out, err := runGitOutput(ctx, root, "rev-parse", "--verify", "--quiet", "--abbrev-ref", originHEAD)
	//: origin/HEAD names the true default branch on most clones — and
	//: --verify answers only while that branch still EXISTS, which
	//: symbolic-ref does not check: it reports a symref whose target was
	//: pruned exactly as happily as a live one, and every clone taken before
	//: an upstream renamed master to main is in that state until someone runs
	//: `git remote set-head`. --abbrev-ref renders it as "origin/main",
	//: the same shape the candidate list below uses.
	if err == nil && out != "" {
		//: A verified default-branch ref.
		return out, true
	}
	//: Fall back to conventional default-branch refs.
	for _, cand := range defaultBranchCandidates {
		//: Accept the first candidate that names a real commit.
		if gitProbe(ctx, root, "rev-parse", "--verify", "--quiet", cand+"^{commit}") {
			//: Use the first existing candidate.
			return cand, true
		}
	}
	//: No default branch could be resolved.
	return "", false
}

// mergeBase returns the merge-base commit between baseRef and HEAD.
func mergeBase(ctx context.Context, root, baseRef string) (string, bool) {
	out, err := runGitOutput(ctx, root, "merge-base", baseRef, "HEAD")
	//: No common ancestor (unrelated histories) → no comparison point.
	if err != nil || out == "" {
		//: Signal "no base".
		return "", false
	}
	//: The merge-base SHA defines the branch's true starting point.
	return out, true
}

// treeRead names what the sources of a changed set are read against.
type treeRead struct {
	// base is the commit the branch left the default one at.
	base string
	// head is the commit HEAD named at the start: asked for again by name, a
	// commit made meanwhile would take its files out of every source.
	head string
	// index is the index git reads, as git names it.
	index string
}

// collectChanges populates set from the four diff sources that together define
// "changed vs the default branch": committed (merge-base→HEAD), staged
// (index), unstaged (working tree), and untracked files. Any git failure or
// timeout is returned, with the reason to give for it, so the caller can
// degrade loudly to a full scan rather than surface a partial (silently
// under-reported) changed-set.
//
// Everything that reads the index reads one private copy of it (see
// privateIndex), made first: the filters to empty and the untracked files are
// then those of the index the comparisons are made with. git also answers the
// working-tree comparison by rewriting the index it reads.
func collectChanges(ctx context.Context, root string, read treeRead, set *ChangedSetValue, include IncludeFunc) (reason string, err error) {
	private, release, err := privateIndex(ctx, root, read.index)
	//: no copy, no reading: the real index is not a fallback.
	if err != nil {
		//: Propagate so the caller falls back loudly.
		return diffFailedReason, err
	}
	defer func() {
		removed := release()
		//: a directory left in TMPDIR changes nothing of a set that was read, so
		//: it is reported only beside a failure.
		if err != nil {
			err = errors.Join(err, removed)
		}
	}()
	walk, err := walkFilters(ctx, root, root, private, true)
	//: a filter that cannot be emptied is not read around.
	if err != nil {
		//: Degrade loudly: everything is in scope.
		return "the configured filters cannot be neutralised — everything in scope", err
	}
	//: the filter names are read once for the whole resolution.
	opts := runOptions{config: slices.Concat(walk.guard, private.config), env: private.env, guarded: true}
	//: the three comparisons.
	if err := addDiffs(ctx, root, read, opts, set, include); err != nil {
		//: Propagate so the caller falls back loudly.
		return diffFailedReason, err
	}
	//: where TMPDIR is in the tree, the copy is listed with the untracked files.
	untracked := slices.DeleteFunc(walk.untracked, copyFiles(root, private.copyDir))
	addUntracked(root, untracked, set, include)
	//: Every source folded in.
	return "", nil
}

// addDiffs folds into set the committed delta from the merge-base to HEAD, the
// staged edits and the unstaged ones.
func addDiffs(ctx context.Context, root string, read treeRead, opts runOptions, set *ChangedSetValue, include IncludeFunc) error {
	//: Committed delta from the merge-base to HEAD (the branch's contribution).
	if err := addDiff(ctx, root, opts, set, include, read.base, read.head); err != nil {
		//: Propagate so the caller falls back loudly.
		return err
	}
	//: Staged but uncommitted edits.
	if err := addDiff(ctx, root, opts, set, include, "--cached", read.head); err != nil {
		//: Propagate so the caller falls back loudly.
		return err
	}
	//: Unstaged working-tree edits.
	return addDiff(ctx, root, opts, set, include)
}

// copyFiles reports whether a path of the tree at root is a file of a copy of
// an index: this resolution's, which lies in dir, or one that another makes
// beside it meanwhile.
func copyFiles(root, dir string) func(rel string) bool {
	temporary, err := os.Stat(filepath.Dir(dir))
	//: the answer for one path, relative to root.
	return func(rel string) bool {
		name, parent := filepath.Base(rel), filepath.Dir(rel)
		//: by the names first, which costs nothing.
		if err != nil || (name != copyName && name != copyName+lockSuffix) ||
			!strings.HasPrefix(filepath.Base(parent), copyDirPrefix) {
			//: a file of the tree.
			return false
		}
		//: by the temporary directory itself, however TMPDIR spells it.
		holder, holderErr := os.Stat(filepath.Join(root, filepath.Dir(parent)))
		//: the same directory, or a tree that only has these names.
		return holderErr == nil && os.SameFile(temporary, holder)
	}
}

// addDiff folds one diff source into set in two passes: first the NUL-separated
// `git diff --name-status -z` file list (authoritative file/package membership,
// robust to any filename), then the unified `git diff -U0 -M -C` payload solely
// for "+"-side line ranges. A genuine git failure (bad ref, killed by the
// context deadline) is returned; an empty diff (no changes, exit 0) contributes
// nothing and is not an error.
func addDiff(ctx context.Context, root string, opts runOptions, set *ChangedSetValue, include IncludeFunc, extraArgs ...string) error {
	//: Membership first: the -z name-status list cannot be defeated by
	//: c-quoting, so a file whose unified-diff header is unresolvable
	//: (tab/newline in the name) is still file-touched — no silent drops, ever.
	if err := addNameStatus(ctx, root, opts, set, include, extraArgs...); err != nil {
		//: Propagate the failure to trigger a loud full-scan fallback.
		return err
	}
	//: Concat clones the package-level prefix so appending extraArgs never
	//: mutates the shared backing array.
	args := slices.Concat(diffBaseArgs, extraArgs)
	out, err := runGitWith(ctx, root, opts, args...)
	//: A real git failure (or timeout) must surface — never a silent partial.
	if err != nil {
		//: Propagate the failure to trigger a loud full-scan fallback.
		return err
	}
	//: An empty diff (exit 0, no changes) legitimately contributes nothing.
	if out == "" {
		//: Nothing to fold in from this source.
		return nil
	}
	parseUnifiedDiff(out, root, set, include)
	//: a file git calls binary has no hunk, and its lines would be lost.
	if !hasBinaryPatch(out) {
		//: Source folded in successfully.
		return nil
	}
	//: the same comparison, asked which files those are.
	return addBinaryFiles(ctx, root, opts, set, include, comparison{patch: out, args: extraArgs})
}

// comparison is what one diff source has said so far.
type comparison struct {
	// patch is its unified diff.
	patch string
	// args name the source, after the fixed arguments of a pass.
	args []string
}

// addBinaryFiles folds into set, as whole-file changes, the files of one diff
// source that git calls binary. An attribute (`-diff`, `binary`) makes a source
// file one. git is not asked for their text instead, which a large binary would
// make as large. One that was deleted, or renamed or copied with its content,
// has no line of its own and stays as the file list left it.
func addBinaryFiles(ctx context.Context, root string, opts runOptions, set *ChangedSetValue, include IncludeFunc, source comparison) error {
	//: Concat clones the package-level prefix, as in addDiff.
	args := slices.Concat(numstatBaseArgs, source.args)
	out, err := runGitWith(ctx, root, opts, args...)
	//: a source that cannot say is one that would lose lines.
	if err != nil {
		//: Propagate the failure to trigger a loud full-scan fallback.
		return err
	}
	//: what the patch itself says has no line: the tree may have changed since the
	//: list of files was read.
	moved, gone := movedUnchanged(source.patch), deletedBinaries(source.patch)
	//: one path per binary file, relative to root.
	for _, rel := range binaryPaths(out) {
		//: nothing in it is new.
		if gone[deletionLine(rel)] || moved[quotedName(rel)] {
			continue
		}
		//: the caller's filter decides.
		if abs, ok := scopedAbs(rel, root, include); ok {
			set.addWholeFile(abs)
		}
	}
	//: all folded in.
	return nil
}

// addNameStatus runs `git diff --name-status -z -M -C <extraArgs...>` and folds
// the NUL-separated file list into set as file/package membership (no line
// ranges — those come from the unified-diff pass). A genuine git failure (or
// timeout) is returned; an empty list (exit 0) contributes nothing and is not
// an error.
func addNameStatus(ctx context.Context, root string, opts runOptions, set *ChangedSetValue, include IncludeFunc, extraArgs ...string) error {
	//: Concat clones the package-level prefix so appending extraArgs never
	//: mutates the shared backing array.
	args := slices.Concat(nameStatusBaseArgs, extraArgs)
	out, err := runGitWith(ctx, root, opts, args...)
	//: A real git failure (or timeout) must surface — never a silent partial.
	if err != nil {
		//: Propagate the failure to trigger a loud full-scan fallback.
		return err
	}
	//: An empty list (exit 0, no changes) legitimately contributes nothing.
	if out == "" {
		//: Nothing to fold in from this source.
		return nil
	}
	parseNameStatus(out, root, set, include)
	//: Membership folded in successfully.
	return nil
}

// addUntracked folds the untracked files into set as whole-file changes, so
// every one of their lines is in scope.
func addUntracked(root string, untracked []string, set *ChangedSetValue, include IncludeFunc) {
	//: one path per file, relative to root.
	for _, rel := range untracked {
		//: an empty listing has none.
		if rel == "" {
			continue
		}
		//: the caller's filter decides.
		if abs, ok := scopedAbs(rel, root, include); ok {
			set.addWholeFile(abs)
		}
	}
}
