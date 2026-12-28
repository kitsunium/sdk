// Package git_test counts the git processes one resolution starts.
package git_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	gitpkg "github.com/kitsunium/sdk/framework/internal/service/git"
)

const (
	// cloneProcesses is what one Resolve starts in an ordinary clone, where
	// origin/HEAD names the default branch. Five answer the questions before the
	// diff (top level, shallow, default branch, merge-base, HEAD with the index
	// to copy), two name the filters to empty (configuration, then submodules
	// with the untracked files), and three sources (branch, index, working
	// tree) take two each.
	cloneProcesses int = 13

	// noRemoteProcesses is the same resolution where only a local main exists:
	// origin/HEAD, origin/main and origin/master are each asked for first.
	noRemoteProcesses int = 16

	// processFixtureDirs spreads the changed files over this many directories.
	processFixtureDirs int = 8

	// processFixtureHunks is the number of separate edits in each changed file.
	processFixtureHunks int = 4

	// processFixtureStride is the number of lines from one edit to the next, wide
	// enough that git never joins two of them into one hunk.
	processFixtureStride int = 20
)

// isolateGit cuts every git process of this test off from the machine: no system
// or user configuration, none handed down by the environment, no prompt.
// Setenv refuses a parallel test, so the caller owns the environment.
func isolateGit(tb testing.TB) {
	tb.Helper()
	home := tb.TempDir()
	tb.Setenv("HOME", home)
	tb.Setenv("XDG_CONFIG_HOME", home)
	tb.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	tb.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	tb.Setenv("GIT_CONFIG_COUNT", "0")
	tb.Setenv("GIT_CONFIG_PARAMETERS", "")
	tb.Setenv("GIT_TERMINAL_PROMPT", "0")
}

// fixtureGit runs one git command that builds the fixture.
func fixtureGit(tb testing.TB, root string, args ...string) {
	tb.Helper()
	full := append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)
	out, err := exec.CommandContext(tb.Context(), "git", full...).CombinedOutput()
	//: A fixture that does not build makes every figure meaningless.
	if err != nil {
		tb.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// writeFixtureFiles writes the changed files, each with its edits set to value.
func writeFixtureFiles(tb testing.TB, root string, files int, value string) {
	tb.Helper()
	//: One file at a time, spread over the directories.
	for i := range files {
		dir := filepath.Join(root, fmt.Sprintf("p%02d", i%processFixtureDirs))
		//: The directory exists from the second file on, which MkdirAll accepts.
		if err := os.MkdirAll(dir, 0o750); err != nil {
			tb.Fatalf("mkdir %s: %v", dir, err)
		}
		var body strings.Builder
		//: Only the first line of each stride differs between two values.
		for line := range processFixtureHunks * processFixtureStride {
			text := "unchanged"
			//: This line is one of the edits.
			if line%processFixtureStride == 0 {
				text = value
			}
			fmt.Fprintf(&body, "file %d line %d %s\n", i, line, text)
		}
		path := filepath.Join(dir, fmt.Sprintf("file%03d.txt", i))
		//: The content is the change under measure.
		if err := os.WriteFile(path, []byte(body.String()), 0o600); err != nil {
			tb.Fatalf("write %s: %v", path, err)
		}
	}
}

// changedRepo builds a repository whose feature branch commits an edit to files
// files, with a clean index and working tree. remote gives it the two refs a
// clone has, origin/main and origin/HEAD, without a remote to reach.
func changedRepo(tb testing.TB, files int, remote bool) (root string) {
	tb.Helper()
	root = tb.TempDir()
	fixtureGit(tb, root, "init", "-q", "--template=", "-b", "main")
	writeFixtureFiles(tb, root, files, "before")
	fixtureGit(tb, root, "add", ".")
	fixtureGit(tb, root, "commit", "-q", "-m", "base")
	//: The refs of a clone, written locally: nothing here opens a connection.
	if remote {
		fixtureGit(tb, root, "update-ref", "refs/remotes/origin/main", "HEAD")
		fixtureGit(tb, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	}
	fixtureGit(tb, root, "checkout", "-q", "-b", "feature")
	writeFixtureFiles(tb, root, files, "after")
	fixtureGit(tb, root, "commit", "-q", "-a", "-m", "edit")
	//: Return the root every resolution starts from.
	return root
}

// resolveChanged resolves root and refuses an answer that is not the fixture's:
// a degraded resolution stops early and starts fewer processes.
func resolveChanged(ctx context.Context, tb testing.TB, root string) {
	tb.Helper()
	res := gitpkg.Resolve(ctx, gitpkg.Config{Root: root})
	//: Everything in scope is not a measure of anything.
	if res.Degraded() {
		tb.Fatalf("Resolve degraded: %s", res.Reason)
	}
	//: The first file's first line is one of the edits.
	if !res.Set.ContainsLine(filepath.Join(root, "p00", "file000.txt"), 1) {
		tb.Fatal("the changed line is not in the set")
	}
}

// countGitProcesses resolves root once and returns how many git processes ran.
//
// git counts them: with GIT_TRACE2_EVENT naming a directory, every git process
// writes a file of its own there (git 2.22), those that git starts itself
// included. No shim on PATH, so this holds on every platform.
func countGitProcesses(tb testing.TB, root string) (processes int) {
	tb.Helper()
	traces := tb.TempDir()
	tb.Setenv("GIT_TRACE2_EVENT", traces)
	resolveChanged(tb.Context(), tb, root)
	entries, err := os.ReadDir(traces)
	//: No listing, no count.
	if err != nil {
		tb.Fatalf("read the traces: %v", err)
	}
	//: One file, one process.
	return len(entries)
}

// TestResolveStartsAFixedNumberOfGitProcesses pins what a resolution costs a
// caller: processes, not parsing (BENCH.md). A number that moves here is a
// decision to take, in either direction, and then to write in BENCH.md.
func TestResolveStartsAFixedNumberOfGitProcesses(t *testing.T) {
	tests := []struct {
		name   string
		files  int
		remote bool
		want   int
	}{
		{name: "a clone, 10 changed files", files: 10, remote: true, want: cloneProcesses},
		{name: "a clone, 64 changed files", files: 64, remote: true, want: cloneProcesses},
		{name: "no remote, only a local main", files: 10, remote: false, want: noRemoteProcesses},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateGit(t)
			root := changedRepo(t, tt.files, tt.remote)
			//: The number does not depend on the files, only on the refs.
			if got := countGitProcesses(t, root); got != tt.want {
				t.Fatalf("one Resolve started %d git processes, want %d", got, tt.want)
			}
		})
	}
}
