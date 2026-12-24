// External tests for Config.BaseRef: the caller naming the reference a branch
// is compared with, instead of the default branch the resolver finds.
package git_test

import (
	"os"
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

	type tc struct {
		name string
		cfg  func(root string) gitpkg.Config
	}
	runCase := func(t *testing.T, c tc) {
		t.Helper()
		root := initStackedRepo(t)
		res := gitpkg.Resolve(t.Context(), c.cfg(root))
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
		plain := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root})
		//: The empty string is the zero value, not a request.
		if plain.BaseSHA != res.BaseSHA || plain.BaseRef != res.BaseRef {
			t.Errorf("answers differ: %+v vs %+v", plain, res)
		}
	}
	cases := []tc{
		{"field left unset", func(root string) gitpkg.Config { return gitpkg.Config{Root: root} }},
		{"field set to the empty string", func(root string) gitpkg.Config { return gitpkg.Config{Root: root, BaseRef: ""} }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// TestResolveBaseRefExcludesWhatTheReferenceAlreadyHolds is the point of the
// field: against develop, develop's own commit is not part of the change.
func TestResolveBaseRefExcludesWhatTheReferenceAlreadyHolds(t *testing.T) {
	t.Parallel()

	type tc struct {
		name   string
		ref    string
		setup  func(t *testing.T, root string)
		wantIn []string
		wantNo []string
	}
	runCase := func(t *testing.T, c tc) {
		t.Helper()
		root := initStackedRepo(t)
		//: Some cases add refs of their own around the stack.
		if c.setup != nil {
			c.setup(t, root)
		}
		res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, BaseRef: c.ref})
		//: The reference resolves, so this is a real answer and not a degrade.
		if res.FullFallback || res.Set == nil {
			t.Fatalf("unexpected fallback: %s", res.Reason)
		}
		//: The resolution reports the reference as the caller spelled it.
		if res.BaseRef != c.ref {
			t.Errorf("BaseRef = %q, want %q", res.BaseRef, c.ref)
		}
		for _, f := range c.wantIn {
			//: The branch's own commit is the change.
			if !res.Set.ContainsFile(filepath.Join(root, f)) {
				t.Errorf("%s missing from the set against %s", f, c.ref)
			}
		}
		for _, f := range c.wantNo {
			//: What the reference already holds is not.
			if res.Set.ContainsFile(filepath.Join(root, f)) {
				t.Errorf("%s reported as changed against %s", f, c.ref)
			}
		}
	}
	cases := []tc{
		{name: "local branch", ref: "develop", wantIn: []string{"feat.go"}, wantNo: []string{"dev.go"}},
		{
			name: "remote-tracking branch",
			ref:  "origin/develop",
			setup: func(t *testing.T, root string) {
				t.Helper()
				runGit(t, root, "update-ref", "refs/remotes/origin/develop", "develop")
			},
			wantIn: []string{"feat.go"}, wantNo: []string{"dev.go"},
		},
		{
			name: "tag",
			ref:  "v1",
			setup: func(t *testing.T, root string) {
				t.Helper()
				runGit(t, root, "tag", "v1", "develop")
			},
			wantIn: []string{"feat.go"}, wantNo: []string{"dev.go"},
		},
		{
			name: "a tag of the same name does not shadow the branch",
			ref:  "develop",
			setup: func(t *testing.T, root string) {
				t.Helper()
				//: A tag on the feature tip: read first, it would make the set empty.
				runGit(t, root, "tag", "develop", "HEAD")
			},
			wantIn: []string{"feat.go"}, wantNo: []string{"dev.go"},
		},
		{
			name: "a tag spelled like another namespace's ref does not shadow it",
			ref:  "origin/develop",
			setup: func(t *testing.T, root string) {
				t.Helper()
				runGit(t, root, "update-ref", "refs/remotes/origin/develop", "develop")
				//: refs/tags/refs/heads/origin/develop: git's name expansion would
				//: find it for the candidate refs/heads/origin/develop, ahead of the
				//: real remote-tracking ref, and the set would be empty.
				runGit(t, root, "tag", "refs/heads/origin/develop", "HEAD")
			},
			wantIn: []string{"feat.go"}, wantNo: []string{"dev.go"},
		},
		{name: "fully spelled reference", ref: "refs/heads/develop", wantIn: []string{"feat.go"}, wantNo: []string{"dev.go"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// TestResolveBaseRefUnresolvedDegradesWithoutFallingBackToMain: a named
// reference that does not exist must not be replaced by the default, which
// would answer a question the caller did not ask.
func TestResolveBaseRefUnresolvedDegradesWithoutFallingBackToMain(t *testing.T) {
	t.Parallel()

	type tc struct {
		name string
		ref  string
		// sha replaces ref with develop's full commit id.
		sha bool
	}
	runCase := func(t *testing.T, c tc) {
		t.Helper()
		root := initStackedRepo(t)
		//: A commit id is a revision, not a reference name (ADR 0254).
		if c.sha {
			c.ref = runGit(t, root, "rev-parse", "develop")
		}
		res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, BaseRef: c.ref})
		//: No such ref: a loud degrade, never a set computed against main.
		if !res.FullFallback || res.Set != nil {
			t.Fatalf("expected a degraded resolution, got %+v", res)
		}
		//: The reason names the reference, so the caller can tell which one.
		if !strings.Contains(res.Reason, c.ref) {
			t.Errorf("reason does not name the reference: %q", res.Reason)
		}
	}
	cases := []tc{
		{"remote branch that was never fetched", "origin/develop", false},
		{"branch that does not exist", "nope", false},
		{"HEAD is no named reference", "HEAD", false},
		{"commit id", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// TestResolveBaseRefRefusesWhatGitCouldReadAsAnOption: a value that is not a
// ref name degrades before any git invocation sees it.
func TestResolveBaseRefRefusesWhatGitCouldReadAsAnOption(t *testing.T) {
	t.Parallel()

	type tc struct {
		name string
		ref  string
	}
	runCase := func(t *testing.T, c tc) {
		t.Helper()
		root := initStackedRepo(t)
		res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, BaseRef: c.ref})
		//: Refused as a degraded resolution with a reason.
		if !res.FullFallback || res.Set != nil || res.Reason == "" {
			t.Fatalf("expected a degraded resolution, got %+v", res)
		}
		//: The reason says the value was refused, not that a ref was missing.
		if !strings.Contains(res.Reason, "refused") {
			t.Errorf("reason does not say refused: %q", res.Reason)
		}
	}
	cases := []tc{
		{"short option", "-x"},
		{"long option", "--help"},
		{"option with a value", "--output=out"},
		{"two arguments", "develop --all"},
		{"newline", "dev\nelop"},
		{"NUL", "dev\x00elop"},
		{"leading space", " develop"},
		{"DEL", "dev\x7felop"},
		{"ancestor of HEAD", "HEAD~0"},
		{"peeled revision", "HEAD^{commit}"},
		{"parent revision", "develop^"},
		{"at sign alone", "@"},
		{"reflog revision", "HEAD@{0}"},
		{"range", "main..develop"},
		{"path in a tree", "develop:base.go"},
		{"glob", "dev*"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// TestResolveBaseRefIsJudgedBeforeTheRepository: the shape of a named reference
// is checked first, so a value that is not a name is told so wherever Resolve
// stands, and not answered with the repository's own reason.
func TestResolveBaseRefIsJudgedBeforeTheRepository(t *testing.T) {
	t.Parallel()

	type tc struct {
		name  string
		ref   string
		setup func(t *testing.T) string
		want  string
	}
	runCase := func(t *testing.T, c tc) {
		t.Helper()
		res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: c.setup(t), BaseRef: c.ref})
		//: Always a degrade, with the reason of the stage that judged it.
		if !res.FullFallback || !strings.Contains(res.Reason, c.want) {
			t.Fatalf("reason %q does not contain %q", res.Reason, c.want)
		}
	}
	notRepo := func(t *testing.T) string { t.Helper(); return t.TempDir() }
	shallow := func(t *testing.T) string {
		t.Helper()
		src := initStackedRepo(t)
		dst := filepath.Join(t.TempDir(), "clone")
		runGit(t, src, "clone", "-q", "--depth", "1", "file://"+src, dst)
		return dst
	}
	cases := []tc{
		{"expression outside a repository", "HEAD~0", notRepo, `base ref "HEAD~0" refused`},
		{"expression in a shallow clone", "HEAD^{commit}", shallow, `base ref "HEAD^{commit}" refused`},
		{"a name outside a repository keeps the repository's reason", "develop", notRepo, "not a git repository"},
		{"no name in a shallow clone keeps the repository's reason", "", shallow, "shallow clone"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// TestResolveBaseRefPresentButUnusableDoesNotYieldToALowerNamespace: a name
// found in a higher-priority namespace that git cannot read as a commit is a
// failed probe, not an absent one. Moving on to the tag of the same name would
// answer for a reference the caller did not mean, and a tag on HEAD empties the
// set without degrading.
//
// Every fixture goes through git itself (update-ref, commit-tree), never a
// ref file under .git/refs and never a hard-coded object id, so it holds in a
// SHA-256 repository and in a reftable one alike.
func TestResolveBaseRefPresentButUnusableDoesNotYieldToALowerNamespace(t *testing.T) {
	t.Parallel()

	type tc struct {
		name string
		// ref is the name the caller asks for, and the name of the tag on HEAD.
		ref   string
		setup func(t *testing.T, root string)
	}
	runCase := func(t *testing.T, c tc) {
		t.Helper()
		root := initStackedRepo(t)
		c.setup(t, root)
		//: A tag of the same name on HEAD: chosen by mistake, it empties the set.
		runGit(t, root, "tag", c.ref, "HEAD")
		res := gitpkg.Resolve(t.Context(), gitpkg.Config{Root: root, BaseRef: c.ref})
		//: Never the tag: the name was found first and cannot be used.
		if !res.FullFallback || res.Set != nil {
			t.Fatalf("expected a degraded resolution, got %+v", res)
		}
		//: The reason names the reference the caller asked for.
		if !strings.Contains(res.Reason, c.ref) {
			t.Errorf("reason does not name the reference: %q", res.Reason)
		}
	}
	cases := []tc{
		{"branch pointing at a missing object", "develop", func(t *testing.T, root string) {
			t.Helper()
			//: A real commit, in the repository's own hash format, then its
			//: loose object removed: the ref is valid and its target is gone.
			sha := runGit(t, root, "commit-tree", "-m", "orphan", "HEAD^{tree}")
			runGit(t, root, "update-ref", "refs/heads/develop", sha)
			gitDir := runGit(t, root, "rev-parse", "--absolute-git-dir")
			obj := filepath.Join(gitDir, "objects", sha[:2], sha[2:])
			//: Not removable means the fixture is not what it claims to be.
			if err := os.Remove(obj); err != nil {
				t.Fatalf("remove the loose object: %v", err)
			}
		}},
		{"remote-tracking branch pointing at a blob", "origin/develop", func(t *testing.T, root string) {
			t.Helper()
			//: update-ref refuses a blob only under refs/heads, so the
			//: remote-tracking namespace carries the non-commit.
			blob := runGit(t, root, "hash-object", "-w", "--no-filters", "base.go")
			runGit(t, root, "update-ref", "refs/remotes/origin/develop", blob)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}
