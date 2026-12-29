//go:build !windows

// Tests of an index that cannot be read to its end.
package git_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	gitpkg "github.com/kitsunium/sdk/framework/internal/service/git"
)

// TestResolveDegradesOnAnIndexThatIsAPipe pins that only a regular file is
// copied: a pipe in the index's place is refused at once, not waited on.
func TestResolveDegradesOnAnIndexThatIsAPipe(t *testing.T) {
	t.Parallel()
	root := initRepoOnFeature(t)
	index := filepath.Join(root, ".git", "index")
	if err := os.Remove(index); err != nil {
		t.Fatalf("remove the index: %v", err)
	}
	if out, err := exec.CommandContext(t.Context(), "mkfifo", index).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo: %v: %s", err, out)
	}
	t.Cleanup(func() {
		//: ends a read still waiting for a writer; with none it fails at once.
		if writer, err := os.OpenFile(index, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			if err := writer.Close(); err != nil {
				t.Errorf("close the pipe: %v", err)
			}
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	done := make(chan bool, 1)
	go func() {
		res := gitpkg.Resolve(ctx, gitpkg.Config{Root: root})
		done <- res.Degraded()
	}()
	select {
	case degraded := <-done:
		if !degraded || ctx.Err() != nil {
			t.Errorf("degraded = %v, context = %v; want a refusal before the deadline", degraded, ctx.Err())
		}
	case <-time.After(30 * time.Second):
		t.Error("Resolve is still reading the pipe")
	}
}
