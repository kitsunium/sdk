package git

import (
	"context"
	"path/filepath"
	"strings"
	"unicode/utf8"

	coregit "github.com/kitsunium/sdk/framework/internal/core/git"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

const (
	// gitlinkMode opens the `ls-files --stage` entry of a submodule.
	gitlinkMode string = "160000 "
	// untrackedTag is how `ls-files -t` tags a file the index does not hold.
	untrackedTag string = "?"
)

// filterGuard returns the -c overrides that make every filter driver the
// configuration defines no filter at all, for a command that reads
// working-tree content.
//
// git converts a tracked file whose stat changed through its clean filter, or
// its long-running process filter, to compare it with the index, and a filter
// is a command a .git/config names. A filter cannot be emptied without its
// name, so the names are read first (reading the configuration runs nothing)
// and each driver's clean and process are set to "", which git treats as no
// filter. required is set to false with them: git fails a required filter it
// cannot run. -c beats every config file, and git hands it to the commands it
// runs inside a submodule, whose own names are therefore read here too.
//
// So a file a filter manages is compared as it lies in the working tree: once
// its stat is stale it reads as changed where the filtered form would not.
//
// A driver whose name holds '=' cannot be written as a -c key, and one that is
// not valid UTF-8 does not reach git unchanged through every system's command
// line: such a configuration is refused with CommandFailed, on every system,
// rather than read around.
//
// dir is where git is run, and top the top level of the tree it finds there, or
// "" to have git asked.
func filterGuard(ctx context.Context, dir, top string) (guard []string, err error) {
	walk, err := walkFilters(ctx, dir, top, false)
	//: a configuration that could not be read through.
	if err != nil {
		//: CommandFailed.
		return nil, err
	}
	//: the overrides, or none.
	return walk.guard, nil
}

// walkFilters reads the tree git finds from dir, whose top level is top, and
// its submodules. With others it also gathers the untracked files of that tree,
// from the listing that names its submodules, so that one process answers both.
func walkFilters(ctx context.Context, dir, top string, others bool) (walk *filterWalk, err error) {
	walk = &filterWalk{drivers: map[string]bool{}, trees: map[string]bool{}}
	//: the tree at dir, then its submodules.
	if err := walk.tree(ctx, filepath.Clean(dir), top, runOptions{}, others); err != nil {
		//: CommandFailed.
		return nil, err
	}
	//: what was read.
	return walk, nil
}

// filterWalk gathers the overrides over a tree and the submodules in it.
type filterWalk struct {
	// drivers are the names already emptied.
	drivers map[string]bool
	// trees are the directories git has been run in, their links resolved, so
	// that one reached by two spellings is read once.
	trees map[string]bool
	// guard is the overrides so far.
	guard []string
	// untracked are the untracked files of the first tree, when asked for.
	untracked []string
}

// tree adds the filters the repository git finds from dir configures, then
// those of each submodule checked out in it.
func (w *filterWalk) tree(ctx context.Context, dir, top string, opts runOptions, others bool) error {
	w.trees[realDirectory(dir)] = true
	keys, err := runGitWith(ctx, dir, opts, "config", "--list", "--name-only")
	//: a configuration git cannot list is not one to read a tree under.
	if err != nil {
		//: CommandFailed, as the runner typed it.
		return err
	}
	//: one key per line.
	if err := w.configured(keys); err != nil {
		//: CommandFailed.
		return err
	}
	submodules, err := w.listed(ctx, dir, opts, others)
	//: nothing to enter, and no top level to ask for.
	if err != nil || len(submodules) == 0 {
		//: this tree is read, or could not be.
		return err
	}
	//: index paths are from the top of the tree, which is not dir when dir is
	//: below it, is a link into it, or core.worktree puts it elsewhere.
	if top == "" {
		top, err = topLevel(ctx, dir, opts)
		//: submodules that cannot be found are not read around.
		if err != nil {
			//: CommandFailed.
			return err
		}
	}
	//: each submodule git would enter.
	for _, path := range submodules {
		sub := filepath.Join(top, path)
		//: one that is not checked out is not entered by git either.
		if lstatOrNil(filepath.Join(sub, gitEntry)) == nil || w.trees[realDirectory(sub)] {
			continue
		}
		//: its own configuration, and its own submodules.
		if err := w.tree(ctx, sub, "", runOptions{submodule: true}, false); err != nil {
			//: CommandFailed.
			return err
		}
	}
	//: this tree is read.
	return nil
}

// listed returns the submodules the index of the tree at dir names, by their
// paths from its top, and with others records its untracked files.
func (w *filterWalk) listed(ctx context.Context, dir string, opts runOptions, others bool) (submodules []string, err error) {
	//: the whole index, with paths from the top; -t tags each entry, so that an
	//: untracked name cannot read as an index entry.
	args := []string{"ls-files", "-t", "-z", "--stage", "--full-name"}
	//: the same process lists the untracked files.
	if others {
		args = append(args, "--others", "--exclude-standard")
	}
	entries, err := runGitWith(ctx, dir, opts, append(args, "--", ":/")...)
	//: an index git cannot list hides its submodules.
	if err != nil {
		//: CommandFailed, as the runner typed it.
		return nil, err
	}
	//: "<tag> <mode> <object> <stage>\t<path>" or "? <path>", NUL-separated.
	for entry := range strings.SplitSeq(entries, "\x00") {
		tag, staged, _ := strings.Cut(entry, " ")
		//: an untracked file, its name verbatim.
		if tag == untrackedTag {
			w.untracked = append(w.untracked, staged)
			continue
		}
		meta, path, found := strings.Cut(staged, "\t")
		//: submodules only.
		if found && strings.HasPrefix(meta, gitlinkMode) {
			submodules = append(submodules, path)
		}
	}
	//: in index order.
	return submodules, nil
}

// topLevel asks git for the top level of the tree it finds from dir.
func topLevel(ctx context.Context, dir string, opts runOptions) (top string, err error) {
	//: a second answer after the path, so that the runner's trim cannot reach
	//: a space the directory's name ends with.
	answer, err := runGitWith(ctx, dir, opts, "rev-parse", "--show-toplevel", "--is-inside-work-tree")
	//: no work tree git can name.
	if err != nil {
		//: CommandFailed, as the runner typed it.
		return "", err
	}
	top, _, _ = strings.CutLast(answer, "\n")
	//: in the operating system's form.
	return filepath.Clean(top), nil
}

// realDirectory is dir with its links resolved, or dir when they do not.
func realDirectory(dir string) string {
	resolved, err := filepath.EvalSymlinks(dir)
	//: compared as spelled.
	if err != nil {
		//: unresolved.
		return dir
	}
	//: the directory itself.
	return resolved
}

// configured adds the overrides for the drivers a configuration listing names.
func (w *filterWalk) configured(keys string) error {
	//: section.subsection.variable, the variable last. The subsection may be
	//: empty, as in filter..clean, and git runs that driver for `filter=`.
	for key := range strings.SplitSeq(keys, "\n") {
		rest, isFilter := strings.CutPrefix(key, "filter.")
		cut := strings.LastIndexByte(rest, '.')
		//: a driver's keys only, each driver once.
		if !isFilter || cut < 0 || w.drivers[rest[:cut]] {
			continue
		}
		name := rest[:cut]
		//: git -c splits at the first '=', and a command line may not carry
		//: bytes that are no UTF-8: such a name cannot be addressed.
		if strings.Contains(name, "=") || !utf8.ValidString(name) {
			//: CommandFailed, naming the problem and not the name.
			return errs.Wrap(coregit.CommandFailed, errs.WrapParams{},
				errs.String("problem", "a filter driver name that git -c cannot address"))
		}
		w.drivers[name] = true
		w.guard = append(w.guard,
			"-c", "filter."+name+".clean=",
			"-c", "filter."+name+".process=",
			"-c", "filter."+name+".required=false")
	}
	//: all addressed.
	return nil
}
