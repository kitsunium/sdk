// External tests for Config.BaseRef: the caller naming the reference a branch
// is compared with, instead of the default branch the resolver finds.
package git_test

import (
	"path/filepath"
	"strings"
	"testing"

	gitpkg "github.com/kitsunium/sdk/framework/internal/service/git"
)

// initStackedRepo builds main <- develop (one commit ahead) <- feature (one more
// commit), checked out on feature, and returns the top level. develop is ahead
// of main by dev.go; feature adds feat.go on top of develop.
func initStackedRepo(t *testing.T) string {
	t.Helper()
	root := initRepo(t)
	runGit(t, root, "checkout", "-b", "develop")
	writeRepoFile(t, root, "dev.go", "package p\n\nfunc Dev() int { return 2 }\n")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-m", "dev")
	runGit(t, root, "checkout", "-b", "feature")
	writeRepoFile(t, root, "feat.go", "package p\n\nfunc Feat() int { return 3 }\n")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-m", "feat")
	return root
}

// TestResolveBaseRefEmptyKeepsTheDefault pins the zero value: an empty BaseRef
// is today's behaviour, the default branch found by the resolver, so a stack
// whose develop is ahead of main still counts develop's commit as changed.
func TestResolveBaseRefEmptyKeepsTheDefault(t *testing.T) {
	t.Parallel()
	root := initStackedRepo(t)

	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
	//: The default reference is main, as before the field existed.
	if res.FullFallback || res.BaseRef != "main" {
		t.Fatalf("expected a resolution against main, got %+v", res)
	}
	//: Both commits are ahead of main.
	for _, f := range []string{"dev.go", "feat.go"} {
		//: Each file of the stack is in the set.
		if !res.Set.ContainsFile(filepath.Join(root, f)) {
			t.Errorf("%s missing from the set against main", f)
		}
	}
	explicit := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, BaseRef: ""})
	//: Naming the empty string is the zero value, not a request.
	if explicit.BaseSHA != res.BaseSHA || explicit.BaseRef != res.BaseRef {
		t.Errorf("empty BaseRef changed the answer: %+v vs %+v", explicit, res)
	}
}

// TestResolveBaseRefExcludesWhatTheReferenceAlreadyHolds is the point of the
// field: against develop, develop's own commit is not part of the change.
func TestResolveBaseRefExcludesWhatTheReferenceAlreadyHolds(t *testing.T) {
	t.Parallel()
	root := initStackedRepo(t)

	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, BaseRef: "develop"})
	//: develop resolves, so this is a real answer and not a degrade.
	if res.FullFallback || res.Set == nil {
		t.Fatalf("unexpected fallback: %s", res.Reason)
	}
	//: The resolution reports the reference the caller named.
	if res.BaseRef != "develop" {
		t.Errorf("BaseRef = %q, want develop", res.BaseRef)
	}
	//: feature's own commit is the change.
	if !res.Set.ContainsFile(filepath.Join(root, "feat.go")) {
		t.Error("feat.go missing from the set against develop")
	}
	//: develop's commit is already in the reference — a different list from main's.
	if res.Set.ContainsFile(filepath.Join(root, "dev.go")) {
		t.Error("dev.go reported as changed against develop")
	}
}

// TestResolveBaseRefUnresolvedDegradesWithoutFallingBackToMain: a named
// reference that does not exist must not be replaced by the default, which
// would answer a question the caller did not ask.
func TestResolveBaseRefUnresolvedDegradesWithoutFallingBackToMain(t *testing.T) {
	t.Parallel()
	root := initStackedRepo(t)

	res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, BaseRef: "origin/develop"})
	//: No such ref: a loud degrade, never a set computed against main.
	if !res.FullFallback || res.Set != nil {
		t.Fatalf("expected a degraded resolution, got %+v", res)
	}
	//: The reason names the reference, so the caller can tell which one.
	if !strings.Contains(res.Reason, "origin/develop") {
		t.Errorf("reason does not name the reference: %q", res.Reason)
	}
}

// TestResolveBaseRefRefusesWhatGitCouldReadAsAnOption: a value that is not a
// ref name degrades before any git invocation sees it.
func TestResolveBaseRefRefusesWhatGitCouldReadAsAnOption(t *testing.T) {
	t.Parallel()
	root := initStackedRepo(t)

	for _, ref := range []string{"-x", "--help", "--output=out", "develop --all", "dev\nelop", "dev\x00elop", " develop"} {
		res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, BaseRef: ref})
		//: Every one is refused as a degraded resolution with a reason.
		if !res.FullFallback || res.Set != nil || res.Reason == "" {
			t.Errorf("BaseRef %q: expected a degraded resolution, got %+v", ref, res)
		}
		//: The reason says the value was refused, not that a ref was missing.
		if !strings.Contains(res.Reason, "refused") {
			t.Errorf("BaseRef %q: reason does not say refused: %q", ref, res.Reason)
		}
	}
}
