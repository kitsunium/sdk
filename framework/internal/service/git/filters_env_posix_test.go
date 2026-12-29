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

// TestAReadKeepsTheSpaceAnIndexNameEndsWith pins that the index git names is
// read by its whole name: one that ends in a space is not another file.
func TestAReadKeepsTheSpaceAnIndexNameEndsWith(t *testing.T) {
	root := initRepoOnFeature(t)
	data, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatalf("read the index: %v", err)
	}
	named := filepath.Join(t.TempDir(), "index ")
	if err := os.WriteFile(named, data, 0o600); err != nil {
		t.Fatalf("write the named index: %v", err)
	}
	t.Setenv("GIT_INDEX_FILE", named)
	writeRepoFile(t, root, "staged.go", "package p\n")
	runGit(t, root, "add", "staged.go")
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if !res.Set.ContainsLine(filepath.Join(root, "staged.go"), 1) {
		t.Error("staged.go is not in the set")
	}
	if res.Set.ContainsFile(filepath.Join(root, "base.go")) {
		t.Error("base.go, which did not change, is in the set")
	}
}

// TestResolveKeepsItsCopyOutOfTheSet pins that the copy of the index is not
// listed among the untracked files when the temporary directory is inside the
// tree, reached by its own name or by a link.
func TestResolveKeepsItsCopyOutOfTheSet(t *testing.T) {
	for _, linked := range []bool{false, true} {
		t.Run(map[bool]string{false: "by its name", true: "by a link"}[linked], func(t *testing.T) {
			root := initRepoOnFeature(t)
			writeRepoFile(t, root, filepath.Join("tmp", "other.go"), "package p\n")
			//: the copy another resolution has there meanwhile.
			writeRepoFile(t, root, filepath.Join("tmp", "git-index-other", "index"), "")
			temp := filepath.Join(root, "tmp")
			if linked {
				link := filepath.Join(t.TempDir(), "link")
				//: a system that gives no link has nothing to pin here.
				if err := os.Symlink(temp, link); err != nil {
					return
				}
				temp = link
			}
			t.Setenv("TMPDIR", temp)
			var listed []string
			res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, Include: func(path string) bool {
				listed = append(listed, filepath.Base(path))
				return true
			}})
			if res.Degraded() {
				t.Fatalf("Resolve degraded: %s", res.Reason)
			}
			if !res.Set.ContainsLine(filepath.Join(root, "tmp", "other.go"), 1) {
				t.Error("the untracked file beside the copy is not in the set")
			}
			if res.Set.ContainsFile(filepath.Join(root, "base.go")) {
				t.Error("base.go, which did not change, is in the set")
			}
			for _, name := range listed {
				if name == "index" || name == "index.lock" {
					t.Errorf("the copy of the index was listed as %s", name)
				}
			}
		})
	}
}
