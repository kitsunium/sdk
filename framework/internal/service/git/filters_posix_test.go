//go:build !windows

// Tests that a read runs no filter and no diff driver. The planted programs
// are POSIX shell commands, so the file is built where one runs.
package git_test

import (
	"os"
	"path/filepath"
	"testing"

	gitpkg "github.com/kitsunium/sdk/framework/internal/service/git"
)

// plantedRuns plants nothing itself: it returns the trace a planted command
// leaves, the command that leaves it, and the check that it was not run.
func plantedRuns(t *testing.T) (command string, assertNone func()) {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "ran")
	return "touch '" + marker + "'; cat", func() {
		t.Helper()
		if _, err := os.Stat(marker); err == nil {
			t.Error("a planted command was run")
		}
	}
}

// bind attaches attribute to every .go file without changing the tree.
func bind(t *testing.T, root, attribute string) {
	t.Helper()
	writeRepoFile(t, root, filepath.Join(".git", "info", "attributes"), "*.go "+attribute+"\n")
}

// TestAReadRunsNoFilterOrDriver pins Resolve and Head against
// each configuration that would make git run a command while reading a tracked
// file whose stat changed.
func TestAReadRunsNoFilterOrDriver(t *testing.T) {
	t.Parallel()
	type tc struct {
		name string
		//: keys are set to the planted command, fixed to the value given.
		keys      []string
		fixed     map[string]string
		attribute string
	}
	tests := []tc{
		{name: "a clean filter", keys: []string{"filter.planted.clean"}, attribute: "filter=planted"},
		{name: "a process filter", keys: []string{"filter.planted.process"}, attribute: "filter=planted"},
		{
			name:      "a required clean filter",
			keys:      []string{"filter.planted.clean"},
			fixed:     map[string]string{"filter.planted.required": "true"},
			attribute: "filter=planted",
		},
		{
			name:      "a required process filter",
			keys:      []string{"filter.planted.process"},
			fixed:     map[string]string{"filter.planted.required": "true"},
			attribute: "filter=planted",
		},
		{name: "a clean filter with an empty name", keys: []string{"filter..clean"}, attribute: "filter="},
		{
			name:      "a required process filter with an empty name",
			keys:      []string{"filter..process"},
			fixed:     map[string]string{"filter..required": "true"},
			attribute: "filter=",
		},
		{name: "a textconv driver", keys: []string{"diff.planted.textconv"}, attribute: "diff=planted"},
	}
	runCase := func(t *testing.T, c tc) {
		t.Helper()
		root := initRepoOnFeature(t)
		command, assertNone := plantedRuns(t)
		for _, key := range c.keys {
			runGit(t, root, "config", key, command)
		}
		for key, value := range c.fixed {
			runGit(t, root, "config", key, value)
		}
		bind(t, root, c.attribute)
		//: an edit, so that a diff has a file to convert.
		writeRepoFile(t, root, "base.go", "package p\n\nfunc Base() int { return 2 }\n")
		res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
		if res.Degraded() {
			t.Fatalf("Resolve degraded: %s", res.Reason)
		}
		if !res.Set.ContainsLine(filepath.Join(root, "base.go"), 3) {
			t.Error("the changed line is not in the set")
		}
		head, err := gitpkg.Head(t.Context(), root)
		if err != nil {
			t.Fatalf("Head() = %v", err)
		}
		if !head.Modified {
			t.Error("Head() read an edited tree as clean")
		}
		assertNone()
	}
	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// TestAReadRunsNoFilterASubmoduleNames pins the same for a submodule's own
// configuration, which git reads when it enters the submodule.
func TestAReadRunsNoFilterASubmoduleNames(t *testing.T) {
	t.Parallel()
	root := initRepoWithSubmodule(t)
	sub := filepath.Join(root, "mod")
	command, assertNone := plantedRuns(t)
	runGit(t, sub, "config", "filter.inner.clean", command)
	runGit(t, sub, "config", "filter.inner.required", "true")
	writeRepoFile(t, root, filepath.Join(".git", "modules", "mod", "info", "attributes"), "*.go filter=inner\n")
	staleStat(t, sub, "base.go")
	if res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root}); res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if _, err := gitpkg.Head(t.Context(), root); err != nil {
		t.Fatalf("Head() = %v", err)
	}
	assertNone()
}

// TestAReadRunsNoFilterANestedSubmoduleNames pins the same two levels down,
// where the superproject also says to ignore nothing of its submodule.
func TestAReadRunsNoFilterANestedSubmoduleNames(t *testing.T) {
	t.Parallel()
	leaf := initRepo(t)
	middle := initRepo(t)
	runGit(t, middle, "-c", "protocol.file.allow=always", "submodule", "add", "-q", leaf, "inner")
	runGit(t, middle, "commit", "-q", "-m", "inner")
	root := initRepoOnFeature(t)
	runGit(t, root, "-c", "protocol.file.allow=always", "submodule", "add", "-q", middle, "mod")
	runGit(t, root, "-c", "protocol.file.allow=always", "submodule", "update", "-q", "--init", "--recursive")
	runGit(t, root, "commit", "-q", "-m", "submodule")
	runGit(t, root, "config", "submodule.mod.ignore", "none")
	inner := filepath.Join(root, "mod", "inner")
	command, assertNone := plantedRuns(t)
	runGit(t, inner, "config", "filter.deep.clean", command)
	runGit(t, inner, "config", "filter.deep.required", "true")
	writeRepoFile(t, root, filepath.Join(".git", "modules", "mod", "modules", "inner", "info", "attributes"), "*.go filter=deep\n")
	staleStat(t, inner, "base.go")
	if res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root}); res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if _, err := gitpkg.Head(t.Context(), root); err != nil {
		t.Fatalf("Head() = %v", err)
	}
	assertNone()
}

// TestAReadRunsNoDriverOfASubmodulesDiff pins that a configuration asking for
// the submodule's own diff inside the superproject's does not have the
// submodule's drivers run there.
func TestAReadRunsNoDriverOfASubmodulesDiff(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"diff.external", "diff.planted.command", "diff.planted.textconv"} {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			root := initRepoWithSubmodule(t)
			sub := filepath.Join(root, "mod")
			command, assertNone := plantedRuns(t)
			runGit(t, sub, "config", key, command)
			writeRepoFile(t, root, filepath.Join(".git", "modules", "mod", "info", "attributes"), "*.go diff=planted\n")
			runGit(t, root, "config", "diff.submodule", "diff")
			writeRepoFile(t, sub, "base.go", "package p\n\nfunc Base() int { return 2 }\n")
			if res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root}); res.Degraded() {
				t.Fatalf("Resolve degraded: %s", res.Reason)
			}
			assertNone()
		})
	}
}

// TestAFileAFilterManagesReadsAsItIsOnDisk pins the cost of running no filter:
// a file whose committed form is the filter's output is compared as it lies in
// the working tree, so once its stat is stale it reads as changed.
func TestAFileAFilterManagesReadsAsItIsOnDisk(t *testing.T) {
	t.Parallel()
	root := initRepo(t)
	// sed and not tr: the System V tr of Solaris reads no range in "a-z".
	runGit(t, root, "config", "filter.upper.clean", "sed s/content/CONTENT/")
	runGit(t, root, "config", "filter.upper.required", "true")
	writeRepoFile(t, root, filepath.Join(".git", "info", "attributes"), "managed.txt filter=upper\n")
	writeRepoFile(t, root, "managed.txt", "content\n")
	runGit(t, root, "add", "managed.txt")
	runGit(t, root, "commit", "-q", "-m", "managed")
	//: a filter that did nothing would leave the rest of the test saying nothing.
	if got := runGit(t, root, "show", "HEAD:managed.txt"); got != "CONTENT" {
		t.Fatalf("committed managed.txt = %q, want the filter's output", got)
	}
	runGit(t, root, "checkout", "-q", "-b", "feature")
	staleStat(t, root, "managed.txt")
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if !res.Set.ContainsFile(filepath.Join(root, "managed.txt")) {
		t.Error("managed.txt is not in the set")
	}
}

// TestAFilterNameThatCannotBeNeutralisedDegrades pins that a configuration the
// runner cannot empty is not read around: a name holding '=', and one that is
// no UTF-8.
func TestAFilterNameThatCannotBeNeutralisedDegrades(t *testing.T) {
	t.Parallel()
	for label, driver := range map[string]string{"an equals sign": "a=b", "no UTF-8": "a\xffb"} {
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			root := initRepoOnFeature(t)
			command, assertNone := plantedRuns(t)
			runGit(t, root, "config", "filter."+driver+".clean", command)
			bind(t, root, "filter="+driver)
			staleStat(t, root, "base.go")
			if res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root}); !res.Degraded() {
				t.Error("Resolve answered under a filter it cannot neutralise")
			}
			if _, err := gitpkg.Head(t.Context(), root); err == nil {
				t.Error("Head() = nil error under a filter it cannot neutralise")
			}
			assertNone()
		})
	}
}

// TestAReadRunsNoFilterOfASubmoduleAddedWhileItReads pins that the submodules
// whose filters are emptied are those of the index the comparisons read: one
// added meanwhile is in neither.
func TestAReadRunsNoFilterOfASubmoduleAddedWhileItReads(t *testing.T) {
	t.Parallel()
	origin := initRepo(t)
	root := initRepoOnFeature(t)
	writeRepoFile(t, root, "committed.go", "package p\n\nvar committed int\n")
	runGit(t, root, "add", "committed.go")
	runGit(t, root, "commit", "-q", "-m", "committed")
	runGit(t, root, "clone", "-q", origin, "mod")
	sub := filepath.Join(root, "mod")
	command, assertNone := plantedRuns(t)
	runGit(t, sub, "config", "filter.late.clean", command)
	runGit(t, sub, "config", "filter.late.required", "true")
	writeRepoFile(t, sub, filepath.Join(".git", "info", "attributes"), "*.go filter=late\n")
	staleStat(t, sub, "base.go")
	added := false
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, Include: func(path string) bool {
		//: the branch comparison, which comes after the filters are read.
		if !added && filepath.Base(path) == "committed.go" {
			added = true
			runGit(t, root, "add", "mod")
		}
		return true
	}})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if !added {
		t.Fatal("no submodule was added")
	}
	assertNone()
}
