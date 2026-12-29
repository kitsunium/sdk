// External tests: a read leaves the repository's index as it found it.
package git_test

import (
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	gitpkg "github.com/kitsunium/sdk/framework/internal/service/git"
)

// indexState is what a rewrite of an index would move.
type indexState struct {
	sum     [sha256.Size]byte
	modTime time.Time
	present bool
}

// indexOf reads the state of the index git uses for the tree at root.
func indexOf(t *testing.T, root string) indexState {
	t.Helper()
	path := runGit(t, root, "rev-parse", "--git-path", "index")
	//: relative to the tree it was asked from.
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	data, err := os.ReadFile(path)
	//: no index at all is a state of its own.
	if errors.Is(err, fs.ErrNotExist) {
		return indexState{}
	}
	if err != nil {
		t.Fatalf("read the index: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat the index: %v", err)
	}
	return indexState{sum: sha256.Sum256(data), modTime: info.ModTime(), present: true}
}

// staleStat gives rel a new stat and the same content, so the index's cached
// data about it no longer holds and git would refresh it.
func staleStat(t *testing.T, root, rel string) {
	t.Helper()
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(root, rel), later, later); err != nil {
		t.Fatalf("touch %s: %v", rel, err)
	}
}

// changeEverySource puts one change in each of the four places Resolve reads,
// and leaves base.go stat-dirty with its content unchanged.
func changeEverySource(t *testing.T, root string) {
	t.Helper()
	writeRepoFile(t, root, "committed.go", "package p\n")
	writeRepoFile(t, root, "edited.go", "package p\n")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-q", "-m", "work")
	writeRepoFile(t, root, "staged.go", "package p\n")
	runGit(t, root, "add", "staged.go")
	writeRepoFile(t, root, "edited.go", "package p\n\nvar edited int\n")
	writeRepoFile(t, root, "untracked.go", "package p\n")
	staleStat(t, root, "base.go")
}

// inSet lists which of the fixture's files the resolution holds.
func inSet(t *testing.T, root string) (files []string) {
	t.Helper()
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	for _, rel := range []string{"base.go", "committed.go", "edited.go", "staged.go", "untracked.go"} {
		//: membership, by the root the caller gave.
		if res.Set.ContainsFile(filepath.Join(root, rel)) {
			files = append(files, rel)
		}
	}
	//: the unstaged pass keeps its line ranges.
	if !res.Set.ContainsLine(filepath.Join(root, "edited.go"), 3) {
		t.Error("the unstaged line is not in the set")
	}
	return files
}

// TestAReadDoesNotRewriteTheIndex pins that neither Resolve nor Head writes the
// index, stale stat data or not, and that Resolve answers the same set.
func TestAReadDoesNotRewriteTheIndex(t *testing.T) {
	t.Parallel()
	type tc struct {
		name string
		//: tree returns the working tree to work in.
		tree func(t *testing.T) string
	}
	tests := []tc{
		{name: "a repository", tree: initRepoOnFeature},
		{
			name: "a linked worktree",
			tree: func(t *testing.T) string {
				main := initRepo(t)
				linked := filepath.Join(t.TempDir(), "linked")
				runGit(t, main, "worktree", "add", "-q", "-b", "feature", linked)
				return runGit(t, linked, "rev-parse", "--show-toplevel")
			},
		},
		{
			name: "a split index",
			tree: func(t *testing.T) string {
				root := initRepoOnFeature(t)
				runGit(t, root, "config", "core.splitIndex", "true")
				runGit(t, root, "update-index", "--split-index")
				return root
			},
		},
	}
	runCase := func(t *testing.T, c tc) {
		t.Helper()
		root := c.tree(t)
		changeEverySource(t, root)
		before := indexOf(t, root)
		want := []string{"committed.go", "edited.go", "staged.go", "untracked.go"}
		if got := inSet(t, root); !slices.Equal(got, want) {
			t.Errorf("files in the set = %v, want %v", got, want)
		}
		if after := indexOf(t, root); after != before {
			t.Error("Resolve rewrote the index")
		}
		if _, err := gitpkg.Head(t.Context(), root); err != nil {
			t.Fatalf("Head() = %v", err)
		}
		if after := indexOf(t, root); after != before {
			t.Error("Head rewrote the index")
		}
	}
	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// TestAReadDoesNotRewriteASubmodulesIndex pins the same for a submodule, which
// git diff enters to say whether it is dirty.
func TestAReadDoesNotRewriteASubmodulesIndex(t *testing.T) {
	t.Parallel()
	root := initRepoWithSubmodule(t)
	sub := filepath.Join(root, "mod")
	staleStat(t, sub, "base.go")
	before := indexOf(t, sub)
	if res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root}); res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if after := indexOf(t, sub); after != before {
		t.Error("Resolve rewrote the submodule's index")
	}
}

// initRepoWithSubmodule returns a repository on a branch that adds, as mod, a
// submodule holding one committed base.go.
func initRepoWithSubmodule(t *testing.T) string {
	t.Helper()
	origin := initRepo(t)
	root := initRepoOnFeature(t)
	runGit(t, root, "-c", "protocol.file.allow=always", "submodule", "add", "-q", origin, "mod")
	runGit(t, root, "commit", "-q", "-m", "submodule")
	return root
}

// TestResolveWithoutAnIndex pins that a tree whose index is gone resolves as
// git reads it, and is not given one.
func TestResolveWithoutAnIndex(t *testing.T) {
	t.Parallel()
	root := initRepoOnFeature(t)
	if err := os.Remove(filepath.Join(root, ".git", "index")); err != nil {
		t.Fatalf("remove the index: %v", err)
	}
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	//: with no index git reads every committed file as removed and untracked.
	if !res.Set.ContainsFile(filepath.Join(root, "base.go")) {
		t.Error("base.go is not in the set")
	}
	if indexOf(t, root).present {
		t.Error("Resolve wrote an index")
	}
}

// TestResolveSeesAChangeTheStatCannotShow pins the one thing a copy of the
// index must keep: its modification time. git compares the content of a file
// as old as its index; a copy stamped now would call that file clean.
func TestResolveSeesAChangeTheStatCannotShow(t *testing.T) {
	t.Parallel()
	root := initRepo(t)
	runGit(t, root, "config", "core.trustctime", "false")
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	stamp := func(rel string) {
		t.Helper()
		if err := os.Chtimes(filepath.Join(root, rel), old, old); err != nil {
			t.Fatalf("stamp %s: %v", rel, err)
		}
	}
	writeRepoFile(t, root, "racy.go", "aa\n")
	stamp("racy.go")
	runGit(t, root, "add", "racy.go")
	runGit(t, root, "commit", "-q", "-m", "racy")
	//: committed on the base branch: the branch's own diff does not list the
	//: file, so only reading the working tree can.
	runGit(t, root, "checkout", "-q", "-b", "feature")
	//: same size, same time, rewritten in place: only the content differs.
	writeRepoFile(t, root, "racy.go", "bb\n")
	stamp("racy.go")
	stamp(filepath.Join(".git", "index"))
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if !res.Set.ContainsLine(filepath.Join(root, "racy.go"), 1) {
		t.Error("the change the stat cannot show is not in the set")
	}
	if res.Set.ContainsFile(filepath.Join(root, "base.go")) {
		t.Error("base.go, which did not change, is in the set")
	}
}

// TestResolveSeesAFileStagedWhileItReads pins that the staged and the unstaged
// comparisons read one index: a file staged between them is not lost.
func TestResolveSeesAFileStagedWhileItReads(t *testing.T) {
	t.Parallel()
	root := initRepoOnFeature(t)
	writeRepoFile(t, root, "staged.go", "package p\n")
	runGit(t, root, "add", "staged.go")
	writeRepoFile(t, root, "base.go", "package p\n\nfunc Base() int { return 2 }\n")
	asked := 0
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, Include: func(path string) bool {
		//: the second time is the staged comparison's last word.
		if filepath.Base(path) == "staged.go" {
			asked++
			if asked == 2 {
				runGit(t, root, "add", "base.go")
			}
		}
		return true
	}})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if asked < 2 {
		t.Fatalf("the file was staged at no point: asked %d time(s)", asked)
	}
	if !res.Set.ContainsLine(filepath.Join(root, "base.go"), 3) {
		t.Error("the file staged between the comparisons is not in the set")
	}
	if res.Set.ContainsLine(filepath.Join(root, "base.go"), 1) {
		t.Error("base.go is in the set whole")
	}
}

// TestResolveSeesAFileCommittedWhileItReads pins that the staged comparison is
// made with the commit the branch's was: a commit made between them loses
// nothing.
func TestResolveSeesAFileCommittedWhileItReads(t *testing.T) {
	t.Parallel()
	root := initRepoOnFeature(t)
	writeRepoFile(t, root, "committed.go", "package p\n")
	runGit(t, root, "add", "committed.go")
	runGit(t, root, "commit", "-q", "-m", "committed")
	writeRepoFile(t, root, "staged.go", "package q\n\nvar staged int\n")
	runGit(t, root, "add", "staged.go")
	asked := 0
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, Include: func(path string) bool {
		//: the second time is the branch comparison's last word.
		if filepath.Base(path) == "committed.go" {
			asked++
			if asked == 2 {
				runGit(t, root, "commit", "-q", "-m", "meanwhile")
			}
		}
		return true
	}})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if asked < 2 {
		t.Fatalf("nothing was committed: asked %d time(s)", asked)
	}
	if !res.Set.ContainsLine(filepath.Join(root, "staged.go"), 3) {
		t.Error("the file committed between the comparisons is not in the set")
	}
	if res.Set.ContainsFile(filepath.Join(root, "base.go")) {
		t.Error("base.go, which did not change, is in the set")
	}
}

// TestResolveKeepsAFileUnstagedWhileItReads pins that the untracked files and
// the staged comparison are read from one index: a new file taken out of it
// meanwhile is in one of the two.
func TestResolveKeepsAFileUnstagedWhileItReads(t *testing.T) {
	t.Parallel()
	root := initRepoOnFeature(t)
	writeRepoFile(t, root, "committed.go", "package p\n\nvar committed int\n")
	runGit(t, root, "add", "committed.go")
	runGit(t, root, "commit", "-q", "-m", "committed")
	writeRepoFile(t, root, "added.go", "package q\n\nfunc Added() {}\n")
	runGit(t, root, "add", "added.go")
	unstaged := false
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, Include: func(path string) bool {
		//: the branch comparison, which comes after the files are listed.
		if !unstaged && filepath.Base(path) == "committed.go" {
			unstaged = true
			runGit(t, root, "rm", "-q", "--cached", "added.go")
		}
		return true
	}})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if !unstaged {
		t.Fatal("nothing was unstaged")
	}
	if !res.Set.ContainsLine(filepath.Join(root, "added.go"), 3) {
		t.Error("the file unstaged while it was read is not in the set")
	}
	if res.Set.ContainsFile(filepath.Join(root, "base.go")) {
		t.Error("base.go, which did not change, is in the set")
	}
}
