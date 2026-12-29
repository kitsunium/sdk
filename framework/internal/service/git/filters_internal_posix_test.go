//go:build !windows

package git

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Test_runGitOutput_guardsFilters pins that the runner guards by itself a
// command that reads the working tree: a caller cannot forget to.
func Test_runGitOutput_guardsFilters(t *testing.T) {
	t.Parallel()
	for _, subcommand := range []string{"diff", "status"} {
		t.Run(subcommand, func(t *testing.T) {
			t.Parallel()
			repo, evidence := plantHostileRepo(t)
			marker := filepath.Join(t.TempDir(), "ran")
			if _, err := runGitOutput(t.Context(), repo, "config", "filter.planted.clean", "touch '"+marker+"'; cat"); err != nil {
				t.Fatalf("plant the filter: %v", err)
			}
			attributes := filepath.Join(repo, ".git", "info", "attributes")
			if err := os.WriteFile(attributes, []byte("*.txt filter=planted\n"), 0o600); err != nil {
				t.Fatalf("bind the filter: %v", err)
			}
			if _, err := runGitOutput(t.Context(), repo, subcommand); err != nil {
				t.Fatalf("runGitOutput(%s) = %v", subcommand, err)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Errorf("git %s ran the planted filter", subcommand)
			}
			if n := executionCount(t, evidence); n != 0 {
				t.Errorf("planted payload executed %d time(s)", n)
			}
		})
	}
}

// Test_walkFilters_readsADirectoryOnce pins that submodules linked back to their
// own tree are read once, not once per spelling, which has no end in practice.
// git refuses such a tree afterwards, so the walk is asked alone.
func Test_walkFilters_readsADirectoryOnce(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	identity := []string{"-c", "user.name=t", "-c", "user.email=t@example.com"}
	for _, args := range [][]string{{"init", "-q"}, {"commit", "-q", "--allow-empty", "-m", "i"}} {
		if _, err := runGitWith(t.Context(), root, runOptions{config: identity}, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	head, err := runGitOutput(t.Context(), root, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse: %v", err)
	}
	for _, name := range []string{"a", "b"} {
		if _, err := runGitOutput(t.Context(), root, "update-index", "--add", "--cacheinfo", "160000,"+head+","+name); err != nil {
			t.Fatalf("add %s: %v", name, err)
		}
		if err := os.Symlink(".", filepath.Join(root, name)); err != nil {
			t.Fatalf("symlink: %v", err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	walk, err := walkFilters(ctx, root, root, runOptions{}, false)
	if err != nil {
		t.Fatalf("the walk did not end: %v", err)
	}
	if len(walk.trees) != 1 {
		t.Errorf("directories read = %d, want 1", len(walk.trees))
	}
}

// Test_topLevel_keepsTheNameWhole pins that the top of a submodule is used by
// its whole name, which the walk asks for where one holds submodules itself.
func Test_topLevel_keepsTheNameWhole(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]string{"a space": " ", "a newline": "\n"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "tree"+end)
			if err := os.Mkdir(dir, 0o750); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if _, err := runGitOutput(t.Context(), dir, "init", "-q"); err != nil {
				t.Fatalf("init: %v", err)
			}
			top, err := topLevel(t.Context(), dir, runOptions{})
			if err != nil || filepath.Base(top) != "tree"+end {
				t.Errorf("topLevel() = %q, %v; want the directory named %q", top, err, "tree"+end)
			}
		})
	}
}
