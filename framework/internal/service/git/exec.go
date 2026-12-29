package git

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"

	coregit "github.com/kitsunium/sdk/framework/internal/core/git"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// configVariable has `git config`, which lists the filters to empty, read the
// one file it names, where every other command reads the configuration it
// would anyway. It is taken out of every invocation.
const configVariable string = "GIT_CONFIG"

// privateFileMode is the mode of the copy of an index: its owner's alone.
const privateFileMode os.FileMode = 0o600

// hardenedGitConfig neutralises the git configuration keys that make a git
// child process execute an arbitrary command chosen by the repository it is
// pointed at.
//
// This matters because the MCP daemon runs git against whatever repository the
// user opened, and `.git/config` travels with a clone. A planted key therefore
// runs code as the daemon user on an operation the user believes is read-only.
//
// Both entries below were demonstrated, not assumed. Against a repository with
// the key set to a script, the daemon's own invocations
// (`diff -U0 -M -C`, `status --porcelain`) executed it 5 times; with these two
// overrides in place, 0 times:
//
//   - core.fsmonitor: git runs it to enumerate changed paths, on status and diff.
//     Disabled here by setting it empty; -c beats every config file, so the
//     target repository cannot re-enable it.
//   - diff.external: git runs it in place of its own diff implementation.
//     This one is NOT disabled with -c. Setting diff.external to the empty
//     string does not disable it — git tries to execute "" and aborts with
//     `cannot run : No such file or directory` / `external diff died`, which
//     breaks diff outright. The documented lever is the --no-ext-diff flag,
//     injected per-subcommand by extDiffGuard below.
//
// Deliberately NOT included, to avoid hardening against nothing:
//   - core.pager: tested, does not execute — git detects the non-TTY and skips paging.
//
// Two more run a program and are closed elsewhere:
//
//   - diff.<driver>.textconv: `git diff` runs it to build a patch. Disabled by
//     --no-textconv, injected beside --no-ext-diff.
//   - filter.<driver>.clean and .process: run when git reads a working-tree
//     file. No fixed -c reaches them, since the driver's name is the
//     repository's to choose: see filterGuard.
//
// A third group was added after the first two, and it executes nothing: the
// four keys that choose the a//b/ prefixes of a unified-diff header. They do
// not run code, they make the parser read a path that is not the file's, and
// the symptom is the one this package exists to prevent — a changed line that
// answers false. Measured against a repository carrying each key, on the diff
// this package actually runs:
//
//	diff.srcPrefix=SRC/ + diff.dstPrefix=DST/  ContainsFile true, ContainsLine FALSE
//	diff.mnemonicPrefix=true (index/worktree)  ContainsFile true, ContainsLine FALSE
//	diff.noprefix=true                         both true — "a.txt" survives the
//	                                           "b/" strip by coincidence, so it
//	                                           is neutralised for the coincidence
//	                                           rather than for the symptom
//
// ContainsFile survives all three because the NUL-separated name-status pass
// carries no prefixes at all; only the line ranges are lost. diff.noprefix wins
// over diff.srcPrefix/diff.dstPrefix, so pinning the two prefixes is not enough
// on its own and all four are set.
//
// A last group decides what a diff holds. Each was measured to change what the
// parser reads:
//
//   - color.diff: with color.ui=always the headers arrive coloured, and the
//     line ranges are lost.
//   - diff.submodule: "diff" runs a second diff inside the submodule, without
//     the two flags above, so with the submodule's own drivers.
//   - diff.interHunkContext: joins two hunks, so unchanged lines between them
//     read as changed.
//
// One more setting takes entries out of that list, and no -c reaches it:
// diff.ignoreSubmodules and submodule.<name>.ignore. See submoduleGuard.
var (
	hardenedGitConfig []string = []string{
		//: core.quotepath=off makes git print non-ASCII path bytes verbatim
		//: instead of c-quoting them ("caf\303\251.go" wrapped in double
		//: quotes), which would defeat the a//b/ prefix-stripping and the .go
		//: suffix check in the diff/ls-files parsers and silently drop the file
		//: from the changed-set. Control characters (tab, newline, quote) are
		//: still quoted — the NUL-separated name-status/-z passes cover those
		//: residual cases.
		"-c", "core.quotepath=off",
		"-c", "core.fsmonitor=",
		//: A write of an index runs a hook, and privateIndex keeps git from
		//: writing one. This also keeps the hooks directory's own from running,
		//: whatever a subcommand added here later does.
		"-c", "core.hooksPath=",
		//: The four keys that choose a unified-diff header's path prefixes.
		//: They execute nothing; they make "+++ b/x.go" arrive as "+++ w/x.go"
		//: or "+++ DST/x.go", which the b/ strip leaves intact, so the line
		//: ranges are filed under a path no caller will ever query. Pinned to
		//: git's documented defaults rather than disabled, because "a/" and
		//: "b/" are what the parser is written against. diff.noprefix is set
		//: first in spirit and last in effect: it overrides the two explicit
		//: prefixes, so neutralising them without it changes nothing.
		"-c", "diff.noprefix=false",
		"-c", "diff.mnemonicPrefix=false",
		"-c", "diff.srcPrefix=a/",
		"-c", "diff.dstPrefix=b/",
		//: The shape of a diff, pinned for the parser: see the group above.
		"-c", "color.diff=false",
		"-c", "diff.submodule=short",
		"-c", "diff.interHunkContext=0",
	}

	// extDiffSubcommands lists the git subcommands that honour diff.external
	// and therefore need the --no-ext-diff flag. Other subcommands reject the
	// flag outright, so it cannot simply be appended to every invocation.
	extDiffSubcommands map[string]bool = map[string]bool{
		"diff": true,
		"show": true,
		"log":  true,
	}

	// worktreeSubcommands lists the git subcommands this package runs that
	// read working-tree content, and so would run a configured filter.
	worktreeSubcommands map[string]bool = map[string]bool{
		"diff":   true,
		"status": true,
	}

	// repositoryVariables name a repository over the directory git is run in.
	// git clears them itself before it enters a submodule.
	repositoryVariables []string = []string{
		"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
		"GIT_OBJECT_DIRECTORY", "GIT_NAMESPACE",
	}

	// fixedEnvironment is set on every invocation, over whatever this process
	// inherited.
	//
	// GIT_LITERAL_PATHSPECS, which `git --literal-pathspecs` hands to a hook,
	// reads ":/" as a file of that name, and the listing of a tree comes back
	// empty. GIT_DIFF_OPTS overrides the -U0 the line ranges are read from.
	fixedEnvironment []string = []string{"GIT_LITERAL_PATHSPECS=0", "GIT_DIFF_OPTS="}
)

// extDiffGuard returns args with --no-ext-diff and --no-textconv inserted
// directly after the subcommand when that subcommand produces diffs, and
// unchanged otherwise.
//
// It takes the git subcommand and its arguments, and returns them with the
// flag injected when applicable.
func extDiffGuard(args []string) []string {
	//: Nothing to guard without a subcommand, and only diff-producing
	//: subcommands accept (or need) the flag.
	if len(args) == 0 || !extDiffSubcommands[args[0]] {
		//: Return the invocation untouched.
		return args
	}
	//: Insert immediately after the subcommand, before any other argument.
	guarded := make([]string, 0, len(args)+2)
	guarded = append(guarded, args[0], "--no-ext-diff", "--no-textconv")
	guarded = append(guarded, args[1:]...)
	//: Return the computed result to the caller.
	return guarded
}

// submoduleGuard returns args with --ignore-submodules=untracked after a subcommand
// that lists what changed in the working tree or the index.
//
// diff.ignoreSubmodules and submodule.<name>.ignore, which .gitmodules can set,
// take a changed submodule out of that list. The flag beats both; a -c beats
// only the first. untracked and not none: a file nobody added in a submodule
// does not make it changed, as HeadValue.Modified promises. git then enters the
// submodule, with the filters filterGuard emptied there.
func submoduleGuard(args []string) []string {
	//: only the two subcommands that compare trees take the flag here.
	if len(args) == 0 || !worktreeSubcommands[args[0]] {
		//: untouched.
		return args
	}
	//: before any other argument, a "--" included.
	return slices.Concat([]string{args[0], "--ignore-submodules=untracked"}, args[1:])
}

// runOptions is what one invocation adds to the hardened defaults. The zero
// value adds nothing.
type runOptions struct {
	// config is global options placed before the subcommand, after
	// hardenedGitConfig.
	config []string
	// env is variables set over the process's environment.
	env []string
	// copyDir is the directory of the private copy of the index env names, or
	// empty.
	copyDir string
	// guarded says config already carries filterGuard's overrides, so that one
	// operation reads the filter names once.
	guarded bool
	// top is the top level of the tree git finds from the directory it is run
	// in, when the caller knows it; filterGuard asks git otherwise.
	top string
	// submodule runs the command without the variables that would point it at
	// another repository than the directory it is run in.
	submodule bool
}

// environment is the environment of the invocation: the process's own without
// configVariable, with fixedEnvironment and the options' variables over it.
func (o runOptions) environment() []string {
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		//: a submodule's command answers for the submodule.
		return name == configVariable || o.submodule && slices.Contains(repositoryVariables, name)
	})
	//: the last of two settings wins.
	return slices.Concat(env, fixedEnvironment, o.env)
}

// runGitOutput executes a git subcommand inside repo and returns its standard
// output without the newline git ends it with, every other byte kept. stderr is
// captured and folded into the returned error so a failed invocation is
// debuggable without a silent discard.
//
// Every invocation carries hardenedGitConfig so a hostile `.git/config` in the
// target repository cannot turn a read-only query into code execution.
func runGitOutput(ctx context.Context, repo string, args ...string) (gitOutput string, err error) {
	//: the common case: nothing beyond the hardening.
	return runGitWith(ctx, repo, runOptions{}, args...)
}

// runGitWith is runGitOutput with options for this one invocation.
func runGitWith(ctx context.Context, repo string, opts runOptions, args ...string) (gitOutput string, err error) {
	//: Config hardening plus path-quoting, centralised so every parsed git
	//: invocation in this package benefits. See hardenedGitConfig.
	full := append([]string{"-C", repo}, hardenedGitConfig...)
	//: guarded here, so that no caller can forget to.
	if !opts.guarded && len(args) > 0 && worktreeSubcommands[args[0]] {
		guard, guardErr := filterGuard(ctx, repo, opts.top)
		//: a command that would run a filter is not run.
		if guardErr != nil {
			//: CommandFailed.
			return "", guardErr
		}
		full = append(full, guard...)
	}
	full = append(append(full, opts.config...), submoduleGuard(extDiffGuard(args))...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = opts.environment()

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	stdout, runErr := cmd.Output()
	//: A non-zero git exit is expected for several probes (no origin/HEAD,
	//: unborn branch); surface stderr so the caller can decide fallback vs error.
	if runErr != nil {
		//: The subcommand and git's stderr go in Private: a branch name, a
		//: path or a remote URL is not wire-safe. Public stays the sentinel's.
		return "", errs.Wrap(runErr, errs.WrapParams{
			Code:    coregit.CodeCommandFailed,
			Reason:  "COMMAND_FAILED",
			Public:  "the version-control command failed",
			Private: "service/git: git " + strings.Join(args, " ") + ": " + strings.TrimSpace(stderr.String()),
		})
	}

	//: without git's own last newline and nothing else: a path may begin or end
	//: with a space, a tab or a newline.
	return strings.TrimSuffix(string(stdout), "\n"), nil
}

// runGitBlob is runGitOutput keeping the last newline too: it returns stdout verbatim, and
// hands the failure back unwrapped so the caller can decide which refusal it is.
//
// Dropping it is right for every probe in this package — a SHA, a ref name, a
// top-level path all arrive with a trailing newline nobody wants. It is wrong
// for a file's contents, whose last newline is the file's.
//
// The error is NOT typed here, unlike everywhere else in this file. A blob read
// fails for two reasons a caller has to tell apart — the commit is unreachable,
// or the path is absent from it — and only the caller knows which probes
// separate them. It returns the exec error and git's stderr tail, and
// blobFailure below turns that pair into whichever sentinel applies.
func runGitBlob(ctx context.Context, repo string, args ...string) (blob, stderrTail string, err error) {
	//: Same hardening as every other invocation; only the trim differs.
	full := append(append([]string{"-C", repo}, hardenedGitConfig...), extDiffGuard(args)...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = runOptions{}.environment()

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	stdout, runErr := cmd.Output()
	//: A non-zero exit is the caller's to classify, so pass it through whole.
	if runErr != nil {
		//: Raw failure plus the stderr tail the caller will put in Private.
		return "", strings.TrimSpace(stderr.String()), runErr
	}

	//: Verbatim — the bytes are the file's, not a field to be tidied.
	return string(stdout), "", nil
}

// blobFailure types a failed blob read as CommandFailed, with the subcommand
// and git's stderr in Private where a branch name or a path is not wire-visible.
func blobFailure(cause error, stderrTail string, args ...string) error {
	//: The same typed refusal runGitOutput produces, built where the caller
	//: has already decided this is not an absent path.
	return errs.Wrap(cause, errs.WrapParams{
		Code:    coregit.CodeCommandFailed,
		Reason:  "COMMAND_FAILED",
		Public:  "the version-control command failed",
		Private: "service/git: git " + strings.Join(args, " ") + ": " + stderrTail,
	})
}

// gitProbe runs a git subcommand purely for its success/failure signal,
// discarding stdout. Used by boolean probes (is-shallow, ref existence) where
// the exit code is the answer.
func gitProbe(ctx context.Context, repo string, args ...string) bool {
	_, err := runGitOutput(ctx, repo, args...)
	//: Success (nil error) means the probe condition holds.
	return err == nil
}

// gitProbeStatus is gitProbe for a probe whose exit status 1 means "no" and any
// other failure means "could not tell": present is true on success, false with a
// nil error on exit status 1, and false with the error on anything else — a
// repository git cannot read (128), a git that is not there, a cancelled
// context. gitProbe folds all of them into false, which is right where a
// failure and an absence call for the same step and wrong where an absence
// sends the caller on to a lower-priority candidate.
func gitProbeStatus(ctx context.Context, repo string, args ...string) (present bool, err error) {
	_, runErr := runGitOutput(ctx, repo, args...)
	//: Success: the probe condition holds.
	if runErr == nil {
		//: Present.
		return true, nil
	}
	//: A cancelled or expired context kills git with a signal, which is not an
	//: exit status 1 and must not read as one.
	if ctx.Err() != nil {
		//: Operational failure.
		return false, runErr
	}
	exitErr, isExit := errors.AsType[*exec.ExitError](runErr)
	//: git's own "no" — the only status that means absent.
	if isExit && exitErr.ExitCode() == 1 {
		//: Absent, and nothing went wrong.
		return false, nil
	}
	//: Any other status: the probe did not answer.
	return false, runErr
}
