//go:build !windows

// Tests of what a variable this process inherits may not change. They set the
// environment, so they run alone.
package git_test

import (
	"os"
	"path/filepath"
	"testing"

	gitpkg "github.com/kitsunium/sdk/framework/internal/service/git"
)

// TestAReadUnderLiteralPathspecs pins that a hook started by
// `git --literal-pathspecs` loses neither the untracked files nor the filters of
// a submodule.
func TestAReadUnderLiteralPathspecs(t *testing.T) {
	root := initRepoOnFeature(t)
	assertNone := addGitlink(t, root, filepath.Join(root, "mod"), "mod")
	writeRepoFile(t, root, "new.go", "package p\n")
	t.Setenv("GIT_LITERAL_PATHSPECS", "1")
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if !res.Set.ContainsFile(filepath.Join(root, "new.go")) {
		t.Error("the untracked file is not in the set")
	}
	if _, err := gitpkg.Head(t.Context(), root); err != nil {
		t.Fatalf("Head() = %v", err)
	}
	assertNone()
}

// TestAReadUnderDiffOptions pins that GIT_DIFF_OPTS does not widen the changed
// lines with context.
func TestAReadUnderDiffOptions(t *testing.T) {
	root := initRepo(t)
	writeRepoFile(t, root, "lines.txt", "1\n2\n3\n4\n5\n")
	runGit(t, root, "add", "lines.txt")
	runGit(t, root, "commit", "-q", "-m", "lines")
	runGit(t, root, "checkout", "-q", "-b", "feature")
	writeRepoFile(t, root, "lines.txt", "1\n2\nx\n4\n5\n")
	t.Setenv("GIT_DIFF_OPTS", "--unified=2")
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	path := filepath.Join(root, "lines.txt")
	if !res.Set.ContainsLine(path, 3) || res.Set.ContainsLine(path, 2) {
		t.Error("the changed lines are not line 3 alone")
	}
}

// TestAReadUnderGitConfig pins that GIT_CONFIG, which only `git config` obeys,
// does not hide the filters to empty.
func TestAReadUnderGitConfig(t *testing.T) {
	root := initRepoOnFeature(t)
	command, assertNone := plantedRuns(t)
	runGit(t, root, "config", "filter.planted.clean", command)
	bind(t, root, "filter=planted")
	staleStat(t, root, "base.go")
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	t.Setenv("GIT_CONFIG", empty)
	if res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root}); res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if _, err := gitpkg.Head(t.Context(), root); err != nil {
		t.Fatalf("Head() = %v", err)
	}
	assertNone()
}
