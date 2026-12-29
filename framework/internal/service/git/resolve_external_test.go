// Package git_test exercises changed-set resolution against real temp repos.
package git_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	gitpkg "github.com/kitsunium/sdk/framework/internal/service/git"

	coregit "github.com/kitsunium/sdk/framework/internal/core/git"
)

// runGit runs a git subcommand in dir and fails the test on error.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir}, args...)
	cmd := exec.CommandContext(t.Context(), "git", full...)
	out, err := cmd.CombinedOutput()
	//: A git failure in a fixture is a test-setup bug, not a soft condition.
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	//: Return trimmed stdout for callers that need it (e.g. toplevel).
	return strings.TrimSpace(string(out))
}

// writeRepoFile writes content to dir/rel, creating parent directories.
func writeRepoFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	abs := filepath.Join(dir, rel)
	//: Parent dirs must exist before the write.
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", abs, err)
	}
	//: A failed fixture write invalidates the test.
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", abs, err)
	}
}

// initRepo creates a git repo on branch main with one committed file and
// returns the git top-level path (symlink-canonicalised so it matches the
// absolute paths Resolve records).
func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "Test")
	writeRepoFile(t, dir, "base.go", "package p\n\nfunc Base() int { return 1 }\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "base")
	return runGit(t, dir, "rev-parse", "--show-toplevel")
}

// initRepoOnFeature creates the base repo and checks out a fresh feature branch.
func initRepoOnFeature(t *testing.T) string {
	t.Helper()
	root := initRepo(t)
	runGit(t, root, "checkout", "-b", "feature")
	return root
}

// TestResolve drives changed-set resolution across the scenario matrix. Each
// row owns its full repository setup and assertions.
func TestResolve(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		setup func(t *testing.T) string
		check func(t *testing.T, root string, res coregit.ResolutionValue)
	}{
		{
			name:  "no git repository falls back to full scan",
			setup: func(t *testing.T) string { t.Helper(); return t.TempDir() },
			check: func(t *testing.T, _ string, res coregit.ResolutionValue) {
				t.Helper()
				//: No .git → loud full-scan fallback with a reason.
				if !res.FullFallback || res.Reason == "" {
					t.Fatalf("expected loud FullFallback, got %+v", res)
				}
			},
		},
		{
			name:  "clean branch resolves to an empty set",
			setup: initRepoOnFeature,
			check: func(t *testing.T, _ string, res coregit.ResolutionValue) {
				t.Helper()
				//: A resolvable clean branch is NOT a fallback.
				if res.FullFallback {
					t.Fatalf("unexpected fallback: %s", res.Reason)
				}
				//: With no changes the set is empty.
				if res.Set == nil || !res.Set.IsEmpty() {
					t.Fatalf("expected empty set, got %+v", res.Set)
				}
			},
		},
		{
			name: "modified hunk surfaces only the changed file and line",
			setup: func(t *testing.T) string {
				t.Helper()
				root := initRepoOnFeature(t)
				writeRepoFile(t, root, "base.go", "package p\n\nfunc Base() int { return 1 }\n\nfunc Added() int { return 2 }\n")
				runGit(t, root, "commit", "-am", "edit")
				return root
			},
			check: func(t *testing.T, root string, res coregit.ResolutionValue) {
				t.Helper()
				set := res.Set
				//: Resolution must succeed with a populated set.
				if res.FullFallback || set == nil {
					t.Fatalf("unexpected fallback/nil: %+v", res)
				}
				base := filepath.Join(root, "base.go")
				//: The edited file and its new line (5) are in the diff.
				if !set.ContainsFile(base) || !set.ContainsLine(base, 5) {
					t.Errorf("edited base.go line 5 not in diff: %+v", set)
				}
				//: An untouched file is absent.
				if set.ContainsFile(filepath.Join(root, "other.go")) {
					t.Error("untouched other.go reported in diff")
				}
				//: The package directory is touched.
				if !set.ContainsDir(root) {
					t.Error("package dir not touched")
				}
			},
		},
		{
			name: "new untracked file is wholly in the diff",
			setup: func(t *testing.T) string {
				t.Helper()
				root := initRepoOnFeature(t)
				writeRepoFile(t, root, "fresh.go", "package p\n\nfunc Fresh() {}\n")
				return root
			},
			check: func(t *testing.T, root string, res coregit.ResolutionValue) {
				t.Helper()
				fresh := filepath.Join(root, "fresh.go")
				//: A brand-new file is fully in the diff — any line matches.
				if !res.Set.ContainsLine(fresh, 3) || !res.Set.ContainsFile(fresh) {
					t.Errorf("new file not wholly in diff: %+v", res.Set)
				}
			},
		},
		{
			name: "staged uncommitted change is included",
			setup: func(t *testing.T) string {
				t.Helper()
				root := initRepoOnFeature(t)
				writeRepoFile(t, root, "staged.go", "package p\n\nfunc Staged() {}\n")
				runGit(t, root, "add", "staged.go")
				return root
			},
			check: func(t *testing.T, root string, res coregit.ResolutionValue) {
				t.Helper()
				//: A staged-but-uncommitted file must be visible (agent/IDE flow).
				if !res.Set.ContainsFile(filepath.Join(root, "staged.go")) {
					t.Error("staged file not in changed-set")
				}
			},
		},
		{
			name: "unstaged working-tree edit is included",
			setup: func(t *testing.T) string {
				t.Helper()
				root := initRepoOnFeature(t)
				writeRepoFile(t, root, "base.go", "package p\n\nfunc Base() int { return 42 }\n")
				return root
			},
			check: func(t *testing.T, root string, res coregit.ResolutionValue) {
				t.Helper()
				//: The uncommitted working-tree edit must be in the set.
				if !res.Set.ContainsLine(filepath.Join(root, "base.go"), 3) {
					t.Error("unstaged edit not in changed-set")
				}
			},
		},
		{
			name: "pure rename touches the file without changed lines",
			setup: func(t *testing.T) string {
				t.Helper()
				root := initRepoOnFeature(t)
				runGit(t, root, "mv", "base.go", "renamed.go")
				runGit(t, root, "commit", "-am", "rename")
				return root
			},
			check: func(t *testing.T, root string, res coregit.ResolutionValue) {
				t.Helper()
				renamed := filepath.Join(root, "renamed.go")
				//: The moved file is file/package-touched...
				if !res.Set.ContainsFile(renamed) {
					t.Error("renamed file should be file-touched")
				}
				//: ...but a pure rename adds no changed lines.
				if res.Set.ContainsLine(renamed, 3) {
					t.Error("pure rename must not record changed lines")
				}
			},
		},
		{
			name: "deletion keeps the package dir touched",
			setup: func(t *testing.T) string {
				t.Helper()
				root := initRepo(t)
				writeRepoFile(t, root, "sub/keep.go", "package sub\n\nfunc Keep() {}\n")
				writeRepoFile(t, root, "sub/gone.go", "package sub\n\nfunc Gone() {}\n")
				runGit(t, root, "add", ".")
				runGit(t, root, "commit", "-m", "two files")
				runGit(t, root, "checkout", "-b", "feature")
				runGit(t, root, "rm", "sub/gone.go")
				runGit(t, root, "commit", "-am", "delete gone")
				return root
			},
			check: func(t *testing.T, root string, res coregit.ResolutionValue) {
				t.Helper()
				//: The deleted file's package dir must stay touched.
				if !res.Set.ContainsDir(filepath.Join(root, "sub")) {
					t.Error("deleted file's package dir should be touched")
				}
			},
		},
		{
			name: "generated file is excluded from the diff",
			setup: func(t *testing.T) string {
				t.Helper()
				root := initRepoOnFeature(t)
				writeRepoFile(t, root, "zz_gen.go", "// Code generated by tool. DO NOT EDIT.\npackage p\n\nfunc Gen() {}\n")
				return root
			},
			check: func(t *testing.T, root string, res coregit.ResolutionValue) {
				t.Helper()
				//: A generated file must not be file-touched.
				if res.Set.ContainsFile(filepath.Join(root, "zz_gen.go")) {
					t.Error("generated file leaked into changed-set")
				}
			},
		},
		{
			name: "modified accented filename keeps its line range",
			setup: func(t *testing.T) string {
				t.Helper()
				root := initRepo(t)
				writeRepoFile(t, root, "café.go", "package p\n\nfunc Caf() int { return 1 }\n")
				runGit(t, root, "add", ".")
				runGit(t, root, "commit", "-m", "accent base")
				runGit(t, root, "checkout", "-b", "feature")
				writeRepoFile(t, root, "café.go", "package p\n\nfunc Caf() int { return 1 }\n\nfunc CafAdded() int { return 2 }\n")
				runGit(t, root, "commit", "-am", "accent edit")
				return root
			},
			check: func(t *testing.T, root string, res coregit.ResolutionValue) {
				t.Helper()
				accented := filepath.Join(root, "café.go")
				//: The non-ASCII name must not be c-quoted out of the set.
				if !res.Set.ContainsFile(accented) {
					t.Error("accented file dropped from changed-set")
				}
				//: The added line (5) carries its exact range.
				if !res.Set.ContainsLine(accented, 5) {
					t.Error("accented file lost its changed line range")
				}
				//: An untouched line stays out of the diff.
				if res.Set.ContainsLine(accented, 3) {
					t.Error("unchanged line 3 reported in diff")
				}
			},
		},
		{
			name: "modified filename with a space keeps its line range",
			setup: func(t *testing.T) string {
				t.Helper()
				root := initRepo(t)
				writeRepoFile(t, root, "with space.go", "package p\n\nfunc Sp() int { return 1 }\n")
				runGit(t, root, "add", ".")
				runGit(t, root, "commit", "-m", "space base")
				runGit(t, root, "checkout", "-b", "feature")
				writeRepoFile(t, root, "with space.go", "package p\n\nfunc Sp() int { return 1 }\n\nfunc SpAdded() int { return 2 }\n")
				runGit(t, root, "commit", "-am", "space edit")
				return root
			},
			check: func(t *testing.T, root string, res coregit.ResolutionValue) {
				t.Helper()
				spaced := filepath.Join(root, "with space.go")
				//: The spaced name survives both diff passes with its range.
				if !res.Set.ContainsFile(spaced) || !res.Set.ContainsLine(spaced, 5) {
					t.Error("file with space missing from changed-set or lost its range")
				}
			},
		},
		{
			name: "rename of an accented file is file-touched without lines",
			setup: func(t *testing.T) string {
				t.Helper()
				root := initRepo(t)
				writeRepoFile(t, root, "café.go", "package p\n\nfunc Caf() int { return 1 }\n")
				runGit(t, root, "add", ".")
				runGit(t, root, "commit", "-m", "accent base")
				runGit(t, root, "checkout", "-b", "feature")
				runGit(t, root, "mv", "café.go", "thé.go")
				runGit(t, root, "commit", "-am", "accent rename")
				return root
			},
			check: func(t *testing.T, root string, res coregit.ResolutionValue) {
				t.Helper()
				renamed := filepath.Join(root, "thé.go")
				//: The accented rename target is file-touched...
				if !res.Set.ContainsFile(renamed) {
					t.Error("accented rename target dropped from changed-set")
				}
				//: ...but a pure rename records no changed lines.
				if res.Set.ContainsLine(renamed, 1) {
					t.Error("pure rename must not record changed lines")
				}
				//: The old side keeps the package dir touched.
				if !res.Set.ContainsDir(root) {
					t.Error("rename did not keep the package dir touched")
				}
			},
		},
		{
			name: "untracked accented file is wholly in the diff",
			setup: func(t *testing.T) string {
				t.Helper()
				root := initRepoOnFeature(t)
				writeRepoFile(t, root, "frais café.go", "package p\n\nfunc Frais() {}\n")
				return root
			},
			check: func(t *testing.T, root string, res coregit.ResolutionValue) {
				t.Helper()
				fresh := filepath.Join(root, "frais café.go")
				//: ls-files -z must carry the exotic name verbatim — any line hits.
				if !res.Set.ContainsFile(fresh) || !res.Set.ContainsLine(fresh, 3) {
					t.Errorf("untracked accented file not wholly in diff: %+v", res.Set)
				}
			},
		},
		{
			name: "non-Go change does not touch the package",
			setup: func(t *testing.T) string {
				t.Helper()
				root := initRepoOnFeature(t)
				writeRepoFile(t, root, "README.md", "# changed\n")
				return root
			},
			check: func(t *testing.T, root string, res coregit.ResolutionValue) {
				t.Helper()
				//: A README-only change must not mark the Go package touched.
				if res.Set.ContainsDir(root) {
					t.Error("non-Go change should not touch the package dir")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			root := tt.setup(t)
			res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, Include: goNonGenerated})
			tt.check(t, root, res)
		})
	}
}

// goNonGenerated is the filter the source implementation hard-coded: a ".go"
// suffix plus a generated-file probe.
//
// It lives HERE, in the suite, rather than in the package, and that placement is
// the point. Every assertion below — the generated file excluded, the non-Go
// change that must not touch a directory — was written against the hard-coded
// version. They pass unchanged against the injected one, which is what proves
// the extraction moved the policy without weakening it. Drop this filter from
// the Config and two of them fail.
func goNonGenerated(absPath string) bool {
	//: a changed README must not mark a directory touched for a Go tool.
	if !strings.HasSuffix(absPath, ".go") {
		//: not a Go file — outside this caller's policy.
		return false
	}
	content, err := os.ReadFile(absPath)
	//: a file the filter cannot read is left in scope rather than dropped
	//: silently: under-reporting a diff is the one answer that must not happen.
	if err != nil {
		//: keep it.
		return true
	}
	//: the convention is a line matching "^// Code generated .* DO NOT EDIT\.$"
	//: appearing before the package clause (see go/build).
	for line := range strings.SplitSeq(string(content), "\n") {
		trimmed := strings.TrimSpace(line)
		//: the package clause ends the header region.
		if strings.HasPrefix(trimmed, "package ") {
			break
		}
		//: a generated file is excluded so tool churn never floods a diff.
		if strings.HasPrefix(trimmed, "// Code generated ") && strings.HasSuffix(trimmed, " DO NOT EDIT.") {
			//: generated — outside this caller's policy.
			return false
		}
	}

	//: a hand-written Go file is in scope.
	return true
}

// TestASettingDoesNotChangeTheLinesRead pins that a setting that changes how git
// prints a diff leaves the lines of the set as they are.
func TestASettingDoesNotChangeTheLinesRead(t *testing.T) {
	t.Parallel()
	for _, setting := range [][2]string{{"color.ui", "always"}, {"color.diff", "always"}, {"diff.interHunkContext", "10"}} {
		t.Run(setting[0], func(t *testing.T) {
			t.Parallel()
			root := initRepo(t)
			writeRepoFile(t, root, "lines.go", "a\nb\nc\nd\ne\nf\ng\n")
			runGit(t, root, "add", "lines.go")
			runGit(t, root, "commit", "-q", "-m", "lines")
			runGit(t, root, "checkout", "-q", "-b", "feature")
			runGit(t, root, "config", setting[0], setting[1])
			writeRepoFile(t, root, "lines.go", "a\nB\nc\nd\ne\nF\ng\n")
			res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
			if res.Degraded() {
				t.Fatalf("Resolve degraded: %s", res.Reason)
			}
			file := filepath.Join(root, "lines.go")
			for line, want := range map[int]bool{2: true, 4: false, 6: true} {
				if got := res.Set.ContainsLine(file, line); got != want {
					t.Errorf("ContainsLine(%d) = %v, want %v", line, got, want)
				}
			}
		})
	}
}

// TestAnAttributeThatMakesAFileBinaryLosesNoLine pins that a source file an
// attribute has git call binary is in the set whole, from each of the three
// comparisons and after a rename.
func TestAnAttributeThatMakesAFileBinaryLosesNoLine(t *testing.T) {
	t.Parallel()
	for _, attribute := range []string{"-diff", "binary"} {
		t.Run(attribute, func(t *testing.T) {
			t.Parallel()
			root := initRepo(t)
			body := "package p\n\nvar a = 1\n\nvar b = 2\n\nvar c = 3\n"
			writeRepoFile(t, root, "moved.go", body)
			runGit(t, root, "add", "moved.go")
			runGit(t, root, "commit", "-q", "-m", "moved")
			runGit(t, root, "checkout", "-q", "-b", "feature")
			writeRepoFile(t, root, filepath.Join(".git", "info", "attributes"), "*.go "+attribute+"\n")
			writeRepoFile(t, root, "committed.go", "package p\n\nvar committed int\n")
			runGit(t, root, "add", "committed.go")
			runGit(t, root, "commit", "-q", "-m", "committed")
			runGit(t, root, "mv", "moved.go", "renamed.go")
			writeRepoFile(t, root, "renamed.go", body+"\nvar d = 4\n")
			writeRepoFile(t, root, "staged.go", "package q\n\nvar staged int\n")
			writeRepoFile(t, root, "skipped.go", "package r\n\nvar skipped int\n")
			runGit(t, root, "add", "renamed.go", "staged.go", "skipped.go")
			writeRepoFile(t, root, "base.go", "package p\n\nfunc Base() int { return 2 }\n")
			res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, Include: func(path string) bool {
				return filepath.Base(path) != "skipped.go"
			}})
			if res.Degraded() {
				t.Fatalf("Resolve degraded: %s", res.Reason)
			}
			for _, rel := range []string{"committed.go", "staged.go", "renamed.go", "base.go"} {
				if !res.Set.ContainsLine(filepath.Join(root, rel), 3) {
					t.Errorf("the lines of %s are not in the set", rel)
				}
			}
			if res.Set.ContainsFile(filepath.Join(root, "skipped.go")) {
				t.Error("a file the filter refuses is in the set")
			}
		})
	}
}

// TestAChangedSubmoduleIsListedWhateverTheSettingSays pins that no setting that
// ignores a submodule takes a changed one out of the set, whether its commit or
// a file of it changed, and that a file nobody added in it changes nothing.
func TestAChangedSubmoduleIsListedWhateverTheSettingSays(t *testing.T) {
	t.Parallel()
	type change struct {
		apply   func(t *testing.T, sub string)
		changed bool
	}
	changes := map[string]change{
		"a new commit": {changed: true, apply: func(t *testing.T, sub string) {
			t.Helper()
			runGit(t, sub, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "moved")
		}},
		"an edited file": {changed: true, apply: func(t *testing.T, sub string) {
			t.Helper()
			writeRepoFile(t, sub, "base.go", "package p\n")
		}},
		"an untracked file": {apply: func(t *testing.T, sub string) {
			t.Helper()
			writeRepoFile(t, sub, "new.go", "package p\n")
		}},
	}
	for _, key := range []string{"", "diff.ignoreSubmodules", "submodule.mod.ignore"} {
		for name, c := range changes {
			t.Run(key+", "+name, func(t *testing.T) {
				t.Parallel()
				origin := initRepo(t)
				root := initRepo(t)
				runGit(t, root, "-c", "protocol.file.allow=always", "submodule", "add", "-q", origin, "mod")
				runGit(t, root, "commit", "-q", "-m", "submodule")
				//: added on the base branch, so only its later change can list it.
				runGit(t, root, "checkout", "-q", "-b", "feature")
				sub := filepath.Join(root, "mod")
				c.apply(t, sub)
				if key != "" {
					runGit(t, root, "config", key, "all")
				}
				res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
				if res.Degraded() {
					t.Fatalf("Resolve degraded: %s", res.Reason)
				}
				if got := res.Set.ContainsFile(sub); got != c.changed {
					t.Errorf("the submodule is in the set = %v, want %v", got, c.changed)
				}
				head, err := gitpkg.Head(t.Context(), root)
				if err != nil {
					t.Fatalf("Head() = %v", err)
				}
				if head.Modified != c.changed {
					t.Errorf("Head() Modified = %v, want %v", head.Modified, c.changed)
				}
			})
		}
	}
}

// TestABinaryFileWithNoContentOfItsOwnHasNoLine pins that a binary file renamed
// with its content, or deleted, is in the set without lines, whatever else
// changed, and that one renamed and changed keeps them.
func TestABinaryFileWithNoContentOfItsOwnHasNoLine(t *testing.T) {
	t.Parallel()
	// body is sixty lines of its own, so that git pairs a rename with its source.
	body := func(name string) (lines []string) {
		for i := range 60 {
			lines = append(lines, fmt.Sprintf("%s line %02d, long enough to be told apart\n", name, i))
		}
		return lines
	}
	root := initRepo(t)
	writeRepoFile(t, root, filepath.Join(".git", "info", "attributes"), "*.bin binary\n")
	for _, name := range []string{"pure", "changed", "reordered", "other", filepath.Join("gone", "committed"), "staged", "removed"} {
		writeRepoFile(t, root, name+".bin", strings.Join(body(name), ""))
	}
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-q", "-m", "binaries")
	runGit(t, root, "checkout", "-q", "-b", "feature")
	runGit(t, root, "rm", "-q", "gone/committed.bin")
	runGit(t, root, "commit", "-q", "-m", "gone")
	runGit(t, root, "mv", "pure.bin", "pure-moved.bin")
	runGit(t, root, "mv", "changed.bin", "changed-moved.bin")
	writeRepoFile(t, root, "changed-moved.bin", strings.Join(body("changed"), "")+"one more\n")
	runGit(t, root, "mv", "reordered.bin", "reordered-moved.bin")
	// The same lines in another order, which git scores as the same content.
	writeRepoFile(t, root, "reordered-moved.bin", strings.Join(append(body("reordered")[30:], body("reordered")[:30]...), ""))
	writeRepoFile(t, root, "other.bin", "other content\n")
	runGit(t, root, "add", "changed-moved.bin", "reordered-moved.bin", "other.bin")
	runGit(t, root, "rm", "-q", "staged.bin")
	if err := os.Remove(filepath.Join(root, "removed.bin")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	for _, rel := range []string{"pure-moved.bin", "gone/committed.bin", "staged.bin", "removed.bin"} {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if !res.Set.ContainsFile(path) || !res.Set.ContainsDir(filepath.Dir(path)) {
			t.Errorf("%s is not in the set", rel)
		}
		if res.Set.ContainsLine(path, 1) {
			t.Errorf("%s has lines in the set", rel)
		}
	}
	for _, rel := range []string{"changed-moved.bin", "reordered-moved.bin", "other.bin"} {
		if !res.Set.ContainsLine(filepath.Join(root, rel), 1) {
			t.Errorf("the lines of %s are not in the set", rel)
		}
	}
}

// TestABinaryFileBackSinceItWasListedKeepsItsLines pins that what has no line
// is read from the patch: a file listed as deleted, and there again when the
// patch is made, is in the set whole.
func TestABinaryFileBackSinceItWasListedKeepsItsLines(t *testing.T) {
	t.Parallel()
	root := initRepo(t)
	writeRepoFile(t, root, filepath.Join(".git", "info", "attributes"), "*.bin binary\n")
	writeRepoFile(t, root, "back.bin", "as committed\n")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-q", "-m", "binary")
	runGit(t, root, "checkout", "-q", "-b", "feature")
	path := filepath.Join(root, "back.bin")
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove: %v", err)
	}
	back := false
	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, Include: func(listed string) bool {
		//: the list of files is being read; the patch comes after.
		if !back && filepath.Base(listed) == "back.bin" {
			back = true
			writeRepoFile(t, root, "back.bin", "another content\n")
		}
		return true
	}})
	if res.Degraded() {
		t.Fatalf("Resolve degraded: %s", res.Reason)
	}
	if !back || !res.Set.ContainsLine(path, 1) {
		t.Errorf("back again = %v; the lines of back.bin are not in the set", back)
	}
}
