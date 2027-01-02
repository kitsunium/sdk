package selfupdate

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// maxLinks bounds the links one path may go through, as filepath.EvalSymlinks
// bounds them: a loop of links has no end to resolve to.
const maxLinks int = 255

// volumePrefix opens the name of a volume that has no drive letter.
const volumePrefix string = `\\?\Volume{`

// throughJunctions resolves a path filepath.EvalSymlinks refused.
//
// Since Go 1.23 a Windows junction is not a symbolic link to the os package,
// and EvalSymlinks stops at one in the middle of a path as if it were a file:
// an account moved to another disk, or the "current" directory of a package
// manager, and the running program could not be named. Every component that
// os.Readlink can read, junction or link, is followed here; one it cannot is
// kept, since Windows itself goes through it. The path that comes out has no
// junction left, so EvalSymlinks gives it the spelling it gives every other,
// and two ways to one file still compare equal.
func throughJunctions(path string) (resolved string, err error) {
	real := followLinks(filepath.Clean(path), new(0))
	resolved, err = filepath.EvalSymlinks(real)
	//: Resolved, or the file is not there: the caller tells the two apart.
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		//: The ordinary spelling, or the ordinary absence.
		return resolved, err
	}
	//: A component nobody can read, a mounted volume for one: the path reaches
	//: the file through it, if there is a file.
	if _, statErr := os.Stat(real); statErr != nil {
		//: Nothing is there, or nothing may be asked about it.
		return "", statErr
	}
	//: The file, under a name that reaches it.
	return real, nil
}

// followLinks follows every link of path it can read, from the root down.
// links counts them over the whole resolution.
func followLinks(path string, links *int) string {
	parent := filepath.Dir(path)
	//: The root of a volume, or a path with nothing above it.
	if parent == path {
		//: Nothing to follow.
		return path
	}
	parent = followLinks(parent, links)
	here := filepath.Join(parent, filepath.Base(path))
	target, err := os.Readlink(here)
	//: An ordinary file or directory, a loop, or a volume mounted in a
	//: directory, which has no path of its own to go on with.
	if err != nil || target == "" || *links >= maxLinks || strings.HasPrefix(target, volumePrefix) {
		//: Kept as it is: Windows goes through it from here.
		return here
	}
	*links++
	//: A link may leave out its drive, or start from the directory that really
	//: holds it.
	switch {
	//: Whole already.
	case filepath.IsAbs(target):
	//: From the root of the drive the link is on.
	case os.IsPathSeparator(target[0]):
		target = filepath.VolumeName(here) + target
	//: From its own directory.
	default:
		target = filepath.Join(parent, target)
	}
	//: The target may be reached through links too.
	return followLinks(filepath.Clean(target), links)
}
