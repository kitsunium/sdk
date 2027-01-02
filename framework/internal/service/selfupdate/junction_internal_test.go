// White-box tests for the path of a program reached through links, on every
// host; running_windows_internal_test.go has the junctions only Windows makes.
package selfupdate

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFollowLinksReachesTheRealFile pins the walk on links every host has: a
// relative one starts from the directory that holds it, a loop ends, and a
// path without links is left alone.
func TestFollowLinksReachesTheRealFile(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "disk", "v2", "widget.exe")
	if err := os.MkdirAll(filepath.Dir(real), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "disk", "v1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte("program"), 0o755); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		filepath.Join(root, "current"):                  filepath.Join(root, "disk", "v1"),
		filepath.Join(root, "disk", "v1", "widget.exe"): filepath.Join("..", "v2", "widget.exe"),
		filepath.Join(root, "loop"):                     filepath.Join(root, "loop"),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	type tc struct{ name, path, want string }
	tests := []tc{
		{name: "no link", path: real, want: real},
		{name: "a relative link behind a linked directory", path: filepath.Join(root, "current", "widget.exe"), want: real},
		{name: "a file that is not there", path: filepath.Join(root, "current", "none"), want: filepath.Join(root, "disk", "v1", "none")},
		{name: "a loop", path: filepath.Join(root, "loop"), want: filepath.Join(root, "loop")},
	}
	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := followLinks(c.path, new(0)); got != c.want {
				t.Errorf("followLinks(%q) = %q, want %q", c.path, got, c.want)
			}
		})
	}
}
