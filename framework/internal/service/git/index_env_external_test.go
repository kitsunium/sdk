// External tests that set the process environment, so they run alone.
package git_test

import (
	"os"
	"path/filepath"
	"testing"

	gitpkg "github.com/kitsunium/sdk/framework/internal/service/git"
)

// TestResolveReadsACopyOfTheIndexTheEnvironmentNames pins that GIT_INDEX_FILE,
// as a git hook sets it, names the index that is read and left alone, and that
// no copy stays behind in the temporary directory.
func TestResolveReadsACopyOfTheIndexTheEnvironmentNames(t *testing.T) {
	root := initRepoOnFeature(t)
	other := filepath.Join(t.TempDir(), "other-index")
	data, err := os.ReadFile(filepath.Join(root, ".git", "index"))
	if err != nil {
		t.Fatalf("read the index: %v", err)
	}
	if err := os.WriteFile(other, data, 0o600); err != nil {
		t.Fatalf("write the other index: %v", err)
	}
	t.Setenv("GIT_INDEX_FILE", other)
	writeRepoFile(t, root, "staged.go", "package p\n")
	runGit(t, root, "add", "staged.go")
	staleStat(t, root, "base.go")
	before := indexOf(t, root)
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	//: the file staged in the other index is what that index says.
	if !res.Set.ContainsFile(filepath.Join(root, "staged.go")) {
		t.Error("staged.go is not in the set")
	}
	if after := indexOf(t, root); after != before {
		t.Error("Resolve rewrote the index the environment names")
	}
	left, err := os.ReadDir(temp)
	if err != nil {
		t.Fatalf("read the temporary directory: %v", err)
	}
	if len(left) != 0 {
		t.Errorf("Resolve left %v behind", left)
	}
}

// TestResolveUnderARelativeTemporaryDirectory pins that the copy of the index is
// found by git, which runs in the tree and not where this process is.
func TestResolveUnderARelativeTemporaryDirectory(t *testing.T) {
	root := initRepoOnFeature(t)
	writeRepoFile(t, root, "base.go", "package p\n\nfunc Base() int { return 2 }\n")
	t.Chdir(t.TempDir())
	if err := os.Mkdir("relative", 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	t.Setenv("TMPDIR", "relative")
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if !res.Set.ContainsLine(filepath.Join(root, "base.go"), 3) {
		t.Error("the unstaged edit is not in the set")
	}
}
