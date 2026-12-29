package git

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	coregit "github.com/kitsunium/sdk/framework/internal/core/git"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

const (
	// copyDirPrefix opens the name of the directory a copy of an index lies in.
	copyDirPrefix string = "git-index-"
	// copyName names the copy of an index in its own directory.
	copyName string = "index"
	// lockSuffix names the file git creates beside an index before writing it.
	lockSuffix string = ".lock"
	// copyChunk is how much of an index is copied between two looks at the
	// context.
	copyChunk int64 = 1 << 20
)

// privateIndex copies the index the tree at root uses, which git names as
// path, into a directory of its own, and returns the options that make git read
// the copy, and release, which removes it.
//
// A git command comparing the working tree with the index refreshes the stat
// data it finds stale and writes the index back. git offers no switch for that
// which leaves the answer alone: --no-optional-locks does not stop `git diff`,
// and diff.autoRefreshIndex=false reports every stale entry as modified. So
// git is given a copy to write.
//
// git reads the copy and writes nothing: an empty lock file beside it makes git
// give up each write. A write of an index can run a hook, and not every hook is
// under core.hooksPath.
//
// Three things make the copy read as the original does, and keep a write away
// from the repository:
//
//   - it keeps the original's modification time, which git compares with an
//     entry's to decide that only the content can tell whether it changed;
//   - core.splitIndex=false, so that no write of an index made this way puts a
//     shared index into the repository;
//   - GIT_OPTIONAL_LOCKS=0, which git hands to the status it runs inside a
//     submodule, whose own index is then left alone too.
//
// The index is the one git would use: GIT_INDEX_FILE is honoured, and a linked
// worktree has its own. A tree with no index gets none, and git reads it the
// same way. One that is not a regular file is refused, and the copy stops with
// ctx.
func privateIndex(ctx context.Context, root, path string) (opts runOptions, release func() error, err error) {
	//: git answers relative to the directory it was asked from.
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	dir, err := os.MkdirTemp("", copyDirPrefix+"*")
	//: nowhere to put a copy.
	if err != nil {
		//: CommandFailed: the command that needs the copy cannot run.
		return runOptions{}, nil, indexFailure(err)
	}
	release = func() error {
		//: the copy and whatever git left beside it.
		return os.RemoveAll(dir)
	}
	//: TMPDIR may be relative, and git would look for the copy from its own
	//: directory, find none, and report that nothing changed.
	absolute, err := filepath.Abs(dir)
	//: a copy git cannot be sent to is none.
	if err != nil {
		//: CommandFailed.
		return runOptions{}, nil, indexFailure(errors.Join(err, release()))
	}
	copied := filepath.Join(absolute, copyName)
	//: the copy, or none where there is no index.
	if err := copyKeepingModTime(ctx, path, copied); err != nil {
		//: CommandFailed.
		return runOptions{}, nil, indexFailure(errors.Join(err, release()))
	}
	//: the lock git takes before it writes an index, already taken.
	if err := os.WriteFile(copied+lockSuffix, nil, privateFileMode); err != nil {
		//: CommandFailed: a copy git may write is not one to hand it.
		return runOptions{}, nil, indexFailure(errors.Join(err, release()))
	}
	//: git reads the copy.
	return runOptions{
		config:  []string{"-c", "core.splitIndex=false"},
		env:     []string{"GIT_INDEX_FILE=" + copied, "GIT_OPTIONAL_LOCKS=0"},
		copyDir: absolute,
	}, release, nil
}

// copyKeepingModTime copies source to target and gives target source's
// modification time. An absent source copies nothing, one that is not a regular
// file is refused, and the copy stops with ctx.
//
// The time is read from the open file, so it belongs to the bytes read even if
// git renames a new index over the path meanwhile.
func copyKeepingModTime(ctx context.Context, source, target string) error {
	//: asked before the open, which on a pipe waits for a writer. A link is
	//: followed, as git follows it.
	named, err := os.Stat(source)
	//: no copy to make, or none that can be made.
	if err != nil {
		//: no index yet: git treats a missing GIT_INDEX_FILE the same way.
		if errors.Is(err, fs.ErrNotExist) {
			//: nothing to copy.
			return nil
		}
		//: unreadable; the caller types it.
		return err
	}
	//: a pipe or a device has no end to read to.
	if err := regularFile(source, named); err != nil {
		//: the caller types it.
		return err
	}
	from, err := os.Open(source)
	//: gone or closed to us since.
	if err != nil {
		//: the caller types it.
		return err
	}
	//: read only: its Close has nothing to report.
	defer func() { _ = from.Close() }()
	info, err := from.Stat()
	//: without the time the copy would not read as the original.
	if err != nil {
		//: the caller types it.
		return err
	}
	//: the file that was opened, should the path name another by now.
	if err := regularFile(source, info); err != nil {
		//: the caller types it.
		return err
	}
	//: a short write surfaces on the copy or on its Close.
	if err := writeNewFile(ctx, target, from); err != nil {
		//: the caller types it.
		return err
	}
	//: after the last write, which would move it.
	return os.Chtimes(target, info.ModTime(), info.ModTime())
}

// regularFile refuses an index at path that info says is no regular file.
func regularFile(path string, info fs.FileInfo) error {
	//: the one kind an index is.
	if info.Mode().IsRegular() {
		//: it can be read to its end.
		return nil
	}
	//: the standard error of a path that cannot be used as asked.
	return &fs.PathError{Op: "copy", Path: path, Err: fs.ErrInvalid}
}

// writeNewFile creates path, which must not exist, with the mode of a private
// copy, holding what content does, as long as ctx lasts.
func writeNewFile(ctx context.Context, path string, content io.Reader) (err error) {
	into, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateFileMode)
	//: the fresh directory refused a file.
	if err != nil {
		//: the caller types it.
		return err
	}
	//: a written file's Close can be where the write fails.
	defer func() { err = errors.Join(err, into.Close()) }()
	//: one chunk at a time, until the content ends or ctx does.
	for ctx.Err() == nil {
		//: the last chunk ends with EOF.
		if _, err := io.CopyN(into, content, copyChunk); err != nil {
			//: every byte.
			if errors.Is(err, io.EOF) {
				//: done.
				return nil
			}
			//: the reason.
			return err
		}
	}
	//: recognisable by errors.Is.
	return ctx.Err()
}

// indexFailure types a failure to copy the index.
func indexFailure(cause error) error {
	//: CommandFailed: the git command could not be run as it must be.
	return errs.Wrap(cause, errs.WrapParams{
		Code:    coregit.CodeCommandFailed,
		Reason:  "COMMAND_FAILED",
		Public:  "the version-control command failed",
		Private: "service/git: the index could not be copied for a read",
	})
}
