// Package git_test measures a whole resolution, git processes included.
package git_test

import (
	"fmt"
	"testing"
)

// BenchmarkResolveProcesses is what a caller of Resolve waits for: the git
// processes against a repository on disk, plus the parsing BenchmarkGitResolve
// measures alone. The processes are counted by git itself, once, after the timed
// loop, so the tracing is not in the time.
func BenchmarkResolveProcesses(b *testing.B) {
	//: A small branch and a busy one.
	for _, files := range []int{10, 64} {
		b.Run(fmt.Sprintf("files=%d", files), func(b *testing.B) {
			isolateGit(b)
			root := changedRepo(b, files, true)
			b.ReportAllocs()
			for b.Loop() {
				resolveChanged(b.Context(), b, root)
			}
			b.ReportMetric(float64(countGitProcesses(b, root)), "git-processes/op")
		})
	}
}
