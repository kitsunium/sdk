//go:build !windows

// Tests that a read finds every submodule git would enter, wherever the tree it
// is asked from lies.
package git_test

import (
	"os"
	"path/filepath"
	"testing"

	gitpkg "github.com/kitsunium/sdk/framework/internal/service/git"
)

// addGitlink makes a repository at dir, records it in root's index as a
// submodule at rel, and gives it a filter whose run is a failure of the test.
func addGitlink(t *testing.T, root, dir, rel string) (assertNone func()) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	runGit(t, dir, "init", "-q")
	writeRepoFile(t, dir, "inner.go", "package p\n")
	runGit(t, dir, "add", "inner.go")
	runGit(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "inner")
	runGit(t, root, "update-index", "--add", "--cacheinfo", "160000,"+runGit(t, dir, "rev-parse", "HEAD")+","+rel)
	command, assertNone := plantedRuns(t)
	runGit(t, dir, "config", "filter.inner.clean", command)
	writeRepoFile(t, dir, filepath.Join(".git", "info", "attributes"), "*.go filter=inner\n")
	staleStat(t, dir, "inner.go")
	return assertNone
}

// TestHeadRunsNoFilterUnderAnotherWorkTree pins the walk when core.worktree
// puts the tree away from the directory the repository is found from.
func TestHeadRunsNoFilterUnderAnotherWorkTree(t *testing.T) {
	t.Parallel()
	root := initRepo(t)
	tree := t.TempDir()
	assertNone := addGitlink(t, root, filepath.Join(tree, "mod"), "mod")
	runGit(t, root, "config", "core.worktree", tree)
	if _, err := gitpkg.Head(t.Context(), root); err != nil {
		t.Fatalf("Head() = %v", err)
	}
	assertNone()
}

// TestHeadRunsNoFilterUnderASubmodulesWorkTree pins the same for a submodule
// whose own core.worktree puts its tree elsewhere.
func TestHeadRunsNoFilterUnderASubmodulesWorkTree(t *testing.T) {
	t.Parallel()
	root := initRepo(t)
	mod := filepath.Join(root, "mod")
	if err := os.MkdirAll(mod, 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	runGit(t, mod, "init", "-q")
	runGit(t, mod, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "mod")
	runGit(t, root, "update-index", "--add", "--cacheinfo", "160000,"+runGit(t, mod, "rev-parse", "HEAD")+",mod")
	tree := t.TempDir()
	assertNone := addGitlink(t, mod, filepath.Join(tree, "inner"), "inner")
	runGit(t, mod, "config", "core.worktree", tree)
	if _, err := gitpkg.Head(t.Context(), root); err != nil {
		t.Fatalf("Head() = %v", err)
	}
	assertNone()
}

// TestHeadRunsNoFilterFromALinkIntoTheTree pins the walk when Head is asked
// through a link to a directory below the top.
func TestHeadRunsNoFilterFromALinkIntoTheTree(t *testing.T) {
	t.Parallel()
	root := initRepo(t)
	writeRepoFile(t, root, filepath.Join("below", "kept.go"), "package p\n")
	runGit(t, root, "add", "below")
	assertNone := addGitlink(t, root, filepath.Join(root, "mod"), "mod")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Join(root, "below"), link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := gitpkg.Head(t.Context(), link); err != nil {
		t.Fatalf("Head() = %v", err)
	}
	assertNone()
}
