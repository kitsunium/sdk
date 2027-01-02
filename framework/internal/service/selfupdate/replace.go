package selfupdate

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/pkg/v1/clock"
)

// windowsGOOS is the one platform whose kernel protects a running program's
// file from a rename over it.
const windowsGOOS string = "windows"

// asideMark separates a file's name from the random part of the name its
// previous version is set aside under: <file>.old-<26 letters and digits>.
const asideMark string = ".old-"

// asideRandomLen and asideAlphabet are the form of crypto/rand.Text, the
// random part: 130 bits, so the name is new and replaces nothing. A release of
// Go that lengthened it would make sweepAside leave files behind, which
// TestAnAsideNameIsRecognised would say.
const (
	asideRandomLen int    = 26
	asideAlphabet  string = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
)

// setAsideField names, in an error, the file that holds the previous program
// when its own name could not be given back.
const setAsideField string = "set_aside"

// sharingViolation is Windows' ERROR_SHARING_VIOLATION: another program, a
// scanner most often, has the file open and does not share its removal. It is
// only compared on a Service built for Windows; the same number is another
// error elsewhere.
const sharingViolation syscall.Errno = 32

// heldWaits are the pauses between two attempts at a file Windows refuses to
// let go of. A scanner holds a file it has just seen for some milliseconds;
// 1.3 s in all outlasts that, and a refusal that is there to stay is reported
// before the person who typed the command wonders.
var heldWaits = [...]time.Duration{
	10 * time.Millisecond, 20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond,
	160 * time.Millisecond, 320 * time.Millisecond, 640 * time.Millisecond,
}

// lister is the FileSystem sibling that finds what an earlier replacement had
// to leave behind: the names of dir's regular files, links excluded. Without
// it those files stay, and nothing else changes.
type lister interface {
	List(dir string) (names []string, err error)
}

// replaceFile gives the file at from the name to, in place of the file that
// has it. It is the one way this package replaces an installed file, forward
// or back.
//
// Everywhere but on Windows it is the rename, and nothing else. There the
// file of a running program is protected, and replaceOnWindows goes round it.
//
// aside is empty unless the name to could be given neither to the new file nor
// back to the previous one: it is then where the previous one is.
func (u *Service) replaceFile(from, to string) (aside string, err error) {
	//: a rename replaces a running program's name and leaves its image alone.
	if u.goos != windowsGOOS {
		//: the port's own answer, untouched.
		return "", u.fs.Rename(from, to)
	}
	//: the same outcome, by the steps Windows accepts.
	return u.replaceOnWindows(from, to)
}

// replaceOnWindows replaces to, which may be the file of a running program.
//
// Windows refuses to remove the last name of a running image, and a rename
// over it is such a removal. It accepts it once the image has a second name.
// So the previous file is first linked aside, and the rename then lands in one
// step: the name to is never absent.
//
// Where the file system has no hard links, or that is refused as well, the
// previous file is renamed aside and the new one renamed in: two steps,
// between which the name does not exist.
func (u *Service) replaceOnWindows(from, to string) (aside string, err error) {
	linkable := true
	err = u.whileHeld(func() (settled bool, stepErr error) {
		linkable, stepErr = u.replaceLinked(from, to)
		//: no pause gives a volume the links it does not have.
		return !linkable, stepErr
	})
	//: in place, or a refusal the second way would meet too.
	if err == nil || (linkable && !heldByWindows(err)) {
		//: the name to was never absent.
		return "", err
	}
	err = u.whileHeld(func() (settled bool, stepErr error) {
		aside, stepErr = u.replaceMoved(from, to)
		//: the pauses were already spent when links are at hand; and once the
		//: previous file could not be put back, there is none at to to move.
		return linkable || aside != "", stepErr
	})
	//: aside is where the previous file is, when to has no file any more.
	return aside, err
}

// replaceLinked renames from over to, giving the previous file a second name
// first when Windows protects it. linkable is false when the file system
// cannot give one.
func (u *Service) replaceLinked(from, to string) (linkable bool, err error) {
	err = u.fs.Rename(from, to)
	//: done, or refused for a reason a second name does not lift.
	if err == nil || !heldByWindows(err) {
		//: linkable is not in question.
		return true, err
	}
	l, ok := u.fs.(linker)
	//: a file system written without the sibling.
	if !ok {
		//: the caller's other way.
		return false, err
	}
	aside := asideName(to)
	//: a refusal to link is either a scanner's, worth another attempt, or the
	//: file system's own.
	if linkErr := l.Link(to, aside); linkErr != nil {
		//: both refusals, so a report names the two.
		return heldByWindows(linkErr), errors.Join(err, linkErr)
	}
	err = u.fs.Rename(from, to)
	//: not the running image after all: the second name served nothing.
	if err != nil {
		u.fs.Remove(aside)
	}
	//: when it landed, aside is what is left of the previous file.
	return true, err
}

// replaceMoved renames the previous file aside and from into its place, and
// puts the previous file back when that second rename is refused. Between the
// two the name to does not exist, so nothing else is done there.
func (u *Service) replaceMoved(from, to string) (aside string, err error) {
	moved := asideName(to)
	//: refused with the previous file where it was.
	if err := u.fs.Rename(to, moved); err != nil {
		//: nothing to put back.
		return "", err
	}
	err = u.fs.Rename(from, to)
	//: in place.
	if err == nil {
		//: moved is swept once its program has ended.
		return "", nil
	}
	backErr := u.whileHeld(func() (bool, error) { return false, u.fs.Rename(moved, to) })
	//: the one outcome that leaves no program under its name.
	if backErr != nil {
		//: the caller reports where it is.
		return moved, errors.Join(err, backErr)
	}
	//: back as it was.
	return "", err
}

// discard removes path, a name this package gave the previous version of
// target. On Windows the last name of a program still running cannot be
// removed: path then takes an aside name of target, which a later replacement
// sweeps, and the name asked for is free all the same.
func (u *Service) discard(path, target string) error {
	err := u.fs.Remove(path)
	//: gone, never there, or a platform whose refusal is final.
	if err == nil || errors.Is(err, os.ErrNotExist) || u.goos != windowsGOOS {
		//: the port's own answer.
		return err
	}
	//: a running program's file may be renamed.
	return u.whileHeld(func() (bool, error) { return false, u.fs.Rename(path, asideName(target)) })
}

// sweepAside removes what replacements of target left beside it: the previous
// versions that were still running. One that still runs is refused by Windows
// and stays for the next time, which is not a failure.
//
// It removes regular files of the exact form asideName gives, in target's own
// directory, and removing a name never follows a link. It removes nothing
// while target itself is missing: a file set aside is then the only copy.
func (u *Service) sweepAside(target string) {
	l, ok := u.fs.(lister)
	//: only Windows makes a replacement leave anything.
	if u.goos != windowsGOOS || !ok {
		return
	}
	dir, base := filepath.Split(target)
	names, err := l.List(filepath.Clean(dir))
	//: unreadable: nothing is removed on a guess.
	if err != nil {
		return
	}
	left := make([]string, 0, 1)
	installed := false
	//: one pass says both what is left over and whether target is there.
	for _, name := range names {
		//: Windows compares names without their case.
		if strings.EqualFold(name, base) {
			installed = true
		}
		//: nothing but what this package named.
		if isAsideOf(name, base) {
			left = append(left, name)
		}
	}
	//: the previous version may be all there is.
	if !installed {
		return
	}
	//: a refusal leaves the file to the next replacement.
	for _, name := range left {
		u.fs.Remove(filepath.Join(dir, name))
	}
}

// whileHeld runs attempt again, after a pause, while it fails because Windows
// will not let go of a file. Any other answer is returned at once, and so is
// one attempt calls settled.
func (u *Service) whileHeld(attempt func() (settled bool, err error)) error {
	settled, err := attempt()
	//: one more attempt after each pause, and no pause after the last.
	for _, wait := range heldWaits {
		//: success, or a refusal time does not change.
		if settled || err == nil || !heldByWindows(err) {
			//: the answer.
			return err
		}
		u.pause(wait)
		settled, err = attempt()
	}
	//: the last answer.
	return err
}

// pause waits between two attempts.
func (u *Service) pause(d time.Duration) {
	//: nobody injected a waiter.
	if u.waiter == nil {
		clock.System.Sleep(d)
		return
	}
	u.waiter.Sleep(d)
}

// heldByWindows reports whether err is one of Windows' two answers for a file
// something else holds: access denied, or a sharing violation.
func heldByWindows(err error) bool {
	//: the two, and no other, are worth a second attempt.
	return errors.Is(err, os.ErrPermission) || errors.Is(err, sharingViolation)
}

// asideName is a new name, beside target, for target's previous version.
func asideName(target string) string {
	//: in the same directory, so the rename never leaves the volume.
	return target + asideMark + rand.Text()
}

// isAsideOf reports whether name is one asideName gives a file named base.
func isAsideOf(name, base string) bool {
	//: shorter or longer than the form is somebody else's file.
	if len(name) != len(base)+len(asideMark)+asideRandomLen {
		//: not ours.
		return false
	}
	random := name[len(base)+len(asideMark):]
	//: every part must match, the random one included.
	return strings.EqualFold(name[:len(base)], base) &&
		name[len(base):len(base)+len(asideMark)] == asideMark &&
		strings.Trim(random, asideAlphabet) == ""
}

// asideOf is the field withAside added to err, or the empty string.
func asideOf(err error) string {
	//: at most one of them in an error.
	for _, field := range errs.FieldsOf(err) {
		//: the file that holds the previous program.
		if field.Key() == setAsideField {
			//: its path.
			return field.StringValue()
		}
	}
	//: the program has its name.
	return ""
}

// withAside adds to fields where the previous file is, when it is not under
// its own name.
func withAside(aside string, fields ...errs.FieldValue) []errs.FieldValue {
	//: the ordinary case, and the only one off Windows.
	if aside == "" {
		//: nothing to add.
		return fields
	}
	//: what an operator needs to put it back by hand.
	return append(fields, errs.String(setAsideField, aside))
}
