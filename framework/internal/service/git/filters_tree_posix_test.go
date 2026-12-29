//go:build !windows

// Tests that a read finds every submodule git would enter, wherever the tree it
// is asked from lies.
package git_test

import (
	"os"
	"path/filepath"
	"strings"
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

// TestAReadKeepsTheWhitespaceTheTreesNameEndsWith pins that the top level git
// names is used whole: Resolve and Head answer for it, and find its submodules.
func TestAReadKeepsTheWhitespaceTheTreesNameEndsWith(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]string{"a space": " ", "a tab": "\t", "a newline": "\n"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := filepath.Join(t.TempDir(), "tree"+end)
			if err := os.Rename(initRepoOnFeature(t), root); err != nil {
				t.Fatalf("rename: %v", err)
			}
			writeRepoFile(t, root, "base.go", "package p\n\nfunc Base() int { return 2 }\n")
			assertNone := addGitlink(t, root, filepath.Join(root, "mod"), "mod")
			head, err := gitpkg.Head(t.Context(), root)
			if err != nil || !head.Modified {
				t.Errorf("Head() = %+v, %v; want a modified tree", head, err)
			}
			res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
			if res.Degraded() {
				t.Fatalf("Resolve degraded: %s", res.Reason)
			}
			if !res.Set.ContainsLine(filepath.Join(root, "base.go"), 3) {
				t.Error("the edited line is not in the set")
			}
			if res.Set.ContainsLine(filepath.Join(root, "base.go"), 1) {
				t.Error("base.go is in the set whole")
			}
			assertNone()
		})
	}
}

// TestGitDirKeepsTheWhitespaceItsNameEndsWith pins the same for the directory
// GitDir names.
func TestGitDirKeepsTheWhitespaceItsNameEndsWith(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]string{"a space": " ", "a tab": "\t"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			apart := filepath.Join(t.TempDir(), "apart"+end)
			runGit(t, root, "init", "-q", "--separate-git-dir="+apart)
			dir, err := gitpkg.GitDir(t.Context(), root)
			if err != nil {
				t.Fatalf("GitDir() = %v", err)
			}
			if filepath.Base(dir) != "apart"+end {
				t.Errorf("GitDir() = %q, want the directory named %q", dir, "apart"+end)
			}
		})
	}
}

// TestARenameKeepsTheNameWhole pins that the name a patch ends with is not cut:
// no other file is put in the set, and a binary one, whatever its name, has no
// line.
func TestARenameKeepsTheNameWhole(t *testing.T) {
	t.Parallel()
	for name, to := range map[string]string{
		"a space":         "new.go ",
		"a tab":           "new.go\t",
		"quoted by git":   "a \"new\"\\\t\x01\x7f.go",
		"an accented one": "né.go ",
	} {
		for _, attribute := range []string{"diff", "-diff"} {
			t.Run(name+" "+attribute, func(t *testing.T) {
				t.Parallel()
				root := initRepo(t)
				writeRepoFile(t, root, filepath.Join(".git", "info", "attributes"), "* "+attribute+"\n")
				writeRepoFile(t, root, "moved.go", "package p\n\nvar moved int\n")
				writeRepoFile(t, root, "other.go", "package p\n\nvar other int\n")
				runGit(t, root, "add", ".")
				runGit(t, root, "commit", "-q", "-m", "moved")
				runGit(t, root, "checkout", "-q", "-b", "feature")
				runGit(t, root, "mv", "moved.go", to)
				//: a change beside it, so that a binary comparison is asked again.
				writeRepoFile(t, root, "base.go", "package p\n\nfunc Base() int { return 2 }\n")
				runGit(t, root, "add", "base.go")
				res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
				if res.Degraded() {
					t.Fatalf("Resolve degraded: %s", res.Reason)
				}
				if !res.Set.ContainsFile(filepath.Join(root, to)) || res.Set.ContainsLine(filepath.Join(root, to), 1) {
					t.Errorf("%q is not in the set as a file without lines", to)
				}
				if cut := strings.TrimSpace(to); cut != to && res.Set.ContainsFile(filepath.Join(root, cut)) {
					t.Errorf("%q, which is no file, is in the set", cut)
				}
			})
		}
	}
}

// TestADeletedBinaryFileWithAnyNameHasNoLine pins the line a patch gives a
// deleted binary file, whatever its name.
func TestADeletedBinaryFileWithAnyNameHasNoLine(t *testing.T) {
	t.Parallel()
	names := []string{"plain.go", "this and that.go", "ends with a space.go ", "a \"quoted\"\\\t.go", "né.go"}
	root := initRepo(t)
	writeRepoFile(t, root, filepath.Join(".git", "info", "attributes"), "* -diff\n")
	for _, name := range names {
		writeRepoFile(t, root, name, name+"\n")
	}
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-q", "-m", "named")
	runGit(t, root, "checkout", "-q", "-b", "feature")
	for _, name := range names {
		if err := os.Remove(filepath.Join(root, name)); err != nil {
			t.Fatalf("remove: %v", err)
		}
	}
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	for _, name := range names {
		path := filepath.Join(root, name)
		if !res.Set.ContainsFile(path) || res.Set.ContainsLine(path, 1) {
			t.Errorf("%q is not in the set as a file without lines", name)
		}
	}
}
