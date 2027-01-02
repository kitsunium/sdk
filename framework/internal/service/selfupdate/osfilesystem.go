package selfupdate

import (
	"os"
	"path/filepath"
	"runtime"
)

// osFileSystem implements FileSystem using standard os package.
type osFileSystem struct{}

// Executable returns the path of the current executable.
func (osFileSystem) Executable() (path string, execErr error) {
	//: Use standard library to retrieve current executable path.
	return os.Executable()
}

// EvalSymlinks resolves symlinks in the given path.
func (osFileSystem) EvalSymlinks(path string) (resolved string, evalErr error) {
	//: Follow symlinks to find the real executable location.
	resolved, evalErr = filepath.EvalSymlinks(path)
	//: Resolved, or a platform with nothing EvalSymlinks refuses to cross.
	if evalErr == nil || runtime.GOOS != windowsGOOS {
		//: The standard library's answer.
		return resolved, evalErr
	}
	//: A junction in the middle of the path, which it does not cross.
	return throughJunctions(path)
}

// CreateTemp creates a temporary file.
func (osFileSystem) CreateTemp(dir, pattern string) (tmpFile *os.File, createErr error) {
	//: Create secure temporary file for binary download.
	return os.CreateTemp(dir, pattern)
}

// Chmod changes file permissions.
func (osFileSystem) Chmod(name string, mode os.FileMode) error {
	//: Set executable permissions before binary replacement.
	return os.Chmod(name, mode)
}

// Rename renames a file.
func (osFileSystem) Rename(oldpath, newpath string) error {
	//: Atomically replace old binary with downloaded version.
	return os.Rename(oldpath, newpath)
}

// Remove removes a file.
func (osFileSystem) Remove(name string) error {
	//: Clean up temporary file on error.
	return os.Remove(name)
}

// Link makes newpath a hard link to oldpath: how the previous binary is kept as
// <binary>.prev without a moment where the binary's own name is absent
// (probe.go). It is a sibling of the FileSystem port, found by type assertion,
// so a FileSystem a caller wrote without it still satisfies the port.
func (osFileSystem) Link(oldpath, newpath string) error {
	return os.Link(oldpath, newpath)
}

// List names the regular files of dir: what sweepAside looks through
// for the files an earlier replacement left. A link, a junction and a
// directory are none, whatever they are called. Like Link, it is a sibling of
// the port found by type assertion.
func (osFileSystem) List(dir string) (names []string, err error) {
	entries, err := os.ReadDir(dir)
	//: An unreadable directory has no answer.
	if err != nil {
		//: The caller removes nothing.
		return nil, err
	}
	//: The type comes with the entry and is the entry's own, never a target's.
	for _, entry := range entries {
		//: Only what a plain removal removes whole.
		if entry.Type().IsRegular() {
			names = append(names, entry.Name())
		}
	}
	//: Possibly none.
	return names, nil
}
