// White-box tests of the private copy of an index.
package git

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Test_privateIndex_isNotWritten pins that git leaves the copy it is given as it
// found it, though a stale stat asks it to refresh and write it.
func Test_privateIndex_isNotWritten(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	file := filepath.Join(root, "a.txt")
	if err := os.WriteFile(file, []byte("a\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "a.txt"}} {
		if _, err := runGitOutput(t.Context(), root, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(file, later, later); err != nil {
		t.Fatalf("touch: %v", err)
	}
	opts, release, err := privateIndex(t.Context(), root, filepath.Join(".git", "index"))
	if err != nil {
		t.Fatalf("privateIndex: %v", err)
	}
	t.Cleanup(func() {
		if err := release(); err != nil {
			t.Errorf("release() = %v", err)
		}
	})
	var copied string
	for _, entry := range opts.env {
		if path, found := strings.CutPrefix(entry, "GIT_INDEX_FILE="); found {
			copied = path
		}
	}
	before, err := os.ReadFile(copied)
	if err != nil {
		t.Fatalf("read the copy: %v", err)
	}
	if _, err := runGitWith(t.Context(), root, opts, "diff", "--name-status"); err != nil {
		t.Fatalf("diff: %v", err)
	}
	after, err := os.ReadFile(copied)
	if err != nil {
		t.Fatalf("read the copy again: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Error("git wrote the copy of the index")
	}
}

// Test_copyKeepingModTime_stopsWithItsContext pins that a copy asked under a
// context already done writes nothing and says so.
func Test_copyKeepingModTime_stopsWithItsContext(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	source := filepath.Join(dir, "index")
	if err := os.WriteFile(source, []byte("index"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	target := filepath.Join(dir, "copy")
	if err := copyKeepingModTime(ctx, source, target); !errors.Is(err, context.Canceled) {
		t.Errorf("copyKeepingModTime() = %v, want context.Canceled", err)
	}
	if got, err := os.ReadFile(target); err != nil || len(got) != 0 {
		t.Errorf("the copy holds %q, %v; want nothing", got, err)
	}
}
