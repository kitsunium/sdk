// White-box tests for the replacement of a file on a Windows target, run on
// every host: a real directory under the rules Windows was measured to hold a
// running program to (running_windows_internal_test.go asks Windows itself).
package selfupdate

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/pkg/v1/clock"
)

// windowsFS is the real file system under Windows' rule for a running program:
// its file may be renamed and linked, and its last name can be neither removed
// nor renamed over.
type windowsFS struct {
	osFileSystem
	exe string
	// refuse, when it answers an error for an operation, is obeyed first.
	refuse func(op, oldpath, newpath string) error

	mu      sync.Mutex
	running []os.FileInfo
	steps   []string
	gaps    int
}

// run marks the file now at path as the image of a running program.
func (w *windowsFS) run(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.running = append(w.running, info)
}

// end stops every program.
func (w *windowsFS) end() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.running = nil
}

// Executable names the installed program rather than the test process.
func (w *windowsFS) Executable() (string, error) {
	return w.exe, nil
}

// Rename refuses to replace the last name of a running program.
func (w *windowsFS) Rename(oldpath, newpath string) error {
	return w.step("rename", oldpath, newpath, newpath, os.Rename)
}

// Link gives a file a second name, a running program's included.
func (w *windowsFS) Link(oldpath, newpath string) error {
	return w.step("link", oldpath, newpath, "", os.Link)
}

// Remove refuses to remove the last name of a running program.
func (w *windowsFS) Remove(name string) error {
	return w.step("remove", name, "", name, func(string, string) error { return os.Remove(name) })
}

// step records one operation, applies the rule to the name it would take
// away, and counts the operations after which the program had no name.
func (w *windowsFS) step(op, oldpath, newpath, taken string, do func(oldpath, newpath string) error) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.steps = append(w.steps, strings.TrimSpace(op+" "+plainName(oldpath)+" "+plainName(newpath)))
	if w.refuse != nil {
		if err := w.refuse(op, plainName(oldpath), plainName(newpath)); err != nil {
			return &os.LinkError{Op: op, Old: oldpath, New: newpath, Err: err}
		}
	}
	if taken != "" && w.isLastNameOfRunning(taken) {
		return &os.LinkError{Op: op, Old: oldpath, New: newpath, Err: os.ErrPermission}
	}
	err := do(oldpath, newpath)
	if _, statErr := os.Lstat(w.exe); errors.Is(statErr, fs.ErrNotExist) {
		w.gaps++
	}
	return err
}

// isLastNameOfRunning applies the rule to path.
func (w *windowsFS) isLastNameOfRunning(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !slices.ContainsFunc(w.running, func(r os.FileInfo) bool { return os.SameFile(r, info) }) {
		return false
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return true
	}
	names := 0
	for _, entry := range entries {
		if other, err := entry.Info(); err == nil && os.SameFile(other, info) {
			names++
		}
	}
	return names < 2
}

// plainName is a path's base name, its random parts told by what they are.
func plainName(path string) string {
	base := filepath.Base(path)
	switch {
	case path == "":
		return ""
	case strings.Contains(base, "-update-"):
		return "staged"
	case strings.Contains(base, asideMark):
		return base[:strings.Index(base, asideMark)] + asideMark + "*"
	default:
		return base
	}
}

// unlinkableFS hides the Link sibling: a volume without hard links.
type unlinkableFS struct {
	FileSystem
	lister
}

// recordingWaiter waits for nothing and keeps what it was asked.
type recordingWaiter struct {
	clock.Waiter
	waits []time.Duration
}

// Sleep implements the one method replace.go calls.
func (r *recordingWaiter) Sleep(d time.Duration) { r.waits = append(r.waits, d) }

// refuseTimes refuses, with err, the first times operations named step.
func refuseTimes(step string, times int, err error) func(op, oldpath, newpath string) error {
	return func(op, oldpath, newpath string) error {
		if times > 0 && strings.TrimSpace(op+" "+oldpath+" "+newpath) == step {
			times--
			return err
		}
		return nil
	}
}

// TestReplaceFileStepByStep pins the order of the steps on a file already
// staged: what Windows accepts at once stays one rename, a running program is
// linked aside first and never loses its name, and only a volume without links
// goes through the moment without one — from which a refused rename comes
// back.
func TestReplaceFileStepByStep(t *testing.T) {
	t.Parallel()
	const old, fresh = "old program", "new program"
	type tc struct {
		name         string
		goos         string
		running      bool
		unlinkable   bool
		refuse       func(op, oldpath, newpath string) error
		wantErrIs    error
		wantAside    bool
		wantSteps    []string
		wantWaits    int
		wantGaps     int
		wantProgram  string
		wantLeftOver int
	}
	all := len(heldWaits)
	last := errors.New("the disk is gone")
	inTwo := []string{"rename staged widget.exe", "rename widget.exe widget.exe.old-*", "rename staged widget.exe"}
	tests := []tc{
		{
			name: "elsewhere it is the rename and nothing else", goos: "linux",
			wantSteps: []string{"rename staged widget.exe"}, wantProgram: fresh,
		},
		{
			name: "elsewhere a refusal is final", goos: "linux",
			refuse:    refuseTimes("rename staged widget.exe", 1, os.ErrPermission),
			wantErrIs: os.ErrPermission, wantSteps: []string{"rename staged widget.exe"}, wantProgram: old,
		},
		{
			name: "a program that does not run", goos: "windows",
			wantSteps: []string{"rename staged widget.exe"}, wantProgram: fresh,
		},
		{
			name: "a running program keeps its name throughout", goos: "windows", running: true,
			wantSteps:   []string{"rename staged widget.exe", "link widget.exe widget.exe.old-*", "rename staged widget.exe"},
			wantProgram: fresh, wantLeftOver: 1,
		},
		{
			name: "a scanner lets go of the staged file", goos: "windows",
			refuse: refuseTimes("rename staged widget.exe", 4, sharingViolation),
			wantSteps: []string{
				"rename staged widget.exe", "link widget.exe widget.exe.old-*", "rename staged widget.exe", "remove widget.exe.old-*",
				"rename staged widget.exe", "link widget.exe widget.exe.old-*", "rename staged widget.exe", "remove widget.exe.old-*",
				"rename staged widget.exe",
			},
			wantWaits: 2, wantProgram: fresh,
		},
		{
			name: "a refusal time does not lift is not tried twice", goos: "windows",
			refuse:    refuseTimes("rename staged widget.exe", 1, last),
			wantErrIs: last, wantSteps: []string{"rename staged widget.exe"}, wantProgram: old,
		},
		{
			name: "a volume without links renames aside", goos: "windows", running: true, unlinkable: true,
			wantSteps: inTwo, wantGaps: 1, wantProgram: fresh, wantLeftOver: 1,
		},
		{
			name: "a link the volume refuses renames aside", goos: "windows", running: true,
			refuse:    refuseTimes("link widget.exe widget.exe.old-*", 1, errors.ErrUnsupported),
			wantSteps: []string{inTwo[0], "link widget.exe widget.exe.old-*", inTwo[1], inTwo[2]}, wantGaps: 1, wantProgram: fresh, wantLeftOver: 1,
		},
		{
			name: "the previous program comes back when the new one cannot go in", goos: "windows", running: true, unlinkable: true,
			refuse:    refuseAfter("rename staged widget.exe", 1, last),
			wantErrIs: last, wantSteps: append(slices.Clone(inTwo), "rename widget.exe.old-* widget.exe"), wantGaps: 1, wantProgram: old,
		},
		{
			name: "a program that cannot come back is named", goos: "windows", running: true, unlinkable: true,
			refuse: func(op, oldpath, newpath string) error {
				if op == "rename" && newpath == "widget.exe" {
					return os.ErrPermission
				}
				return nil
			},
			wantErrIs: os.ErrPermission, wantAside: true, wantWaits: all, wantProgram: "<absent>", wantLeftOver: 1,
		},
	}
	runCase := func(t *testing.T, c tc) {
		dir := t.TempDir()
		exe, staged := filepath.Join(dir, "widget.exe"), filepath.Join(dir, "widget-update-1")
		for path, content := range map[string]string{exe: old, staged: fresh} {
			if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		disk := &windowsFS{exe: exe, refuse: c.refuse}
		if c.running {
			disk.run(t, exe)
		}
		waiter := &recordingWaiter{}
		svc := &Service{goos: c.goos, fs: disk, waiter: waiter}
		if c.unlinkable {
			svc.fs = unlinkableFS{FileSystem: disk, lister: disk}
		}

		aside, err := svc.replaceFile(staged, exe)

		if c.wantErrIs == nil && err != nil || c.wantErrIs != nil && !errors.Is(err, c.wantErrIs) {
			t.Fatalf("replaceFile() = %v, want %v", err, c.wantErrIs)
		}
		if (aside != "") != c.wantAside || aside != "" && readOr(t, aside) != old {
			t.Errorf("aside = %q, want one=%v and the previous program in it", aside, c.wantAside)
		}
		//: the steps of a name that is lost are the two above, and the attempts.
		if !c.wantAside && !slices.Equal(disk.steps, c.wantSteps) {
			t.Errorf("steps = %q, want %q", disk.steps, c.wantSteps)
		}
		if len(waiter.waits) != c.wantWaits || !slices.Equal(waiter.waits, heldWaits[:c.wantWaits]) {
			t.Errorf("waited %v, want the first %d of %v", waiter.waits, c.wantWaits, heldWaits)
		}
		if !c.wantAside && disk.gaps != c.wantGaps {
			t.Errorf("the program had no name after %d steps, want %d", disk.gaps, c.wantGaps)
		}
		if got := readOr(t, exe); got != c.wantProgram {
			t.Errorf("program = %q, want %q", got, c.wantProgram)
		}
		if left := leftOvers(t, dir); len(left) != c.wantLeftOver {
			t.Errorf("left over: %q, want %d", left, c.wantLeftOver)
		}
	}
	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// refuseAfter lets the first pass operations named step through, and refuses
// the next with err.
func refuseAfter(step string, pass int, err error) func(op, oldpath, newpath string) error {
	return func(op, oldpath, newpath string) error {
		if strings.TrimSpace(op+" "+oldpath+" "+newpath) != step {
			return nil
		}
		pass--
		if pass < 0 {
			return err
		}
		return nil
	}
}

// leftOvers names the files of dir set aside by a replacement.
func leftOvers(t *testing.T, dir string) []string {
	t.Helper()
	var left []string
	for _, name := range dirEntries(t, dir) {
		if strings.Contains(name, asideMark) {
			left = append(left, name)
		}
	}
	return left
}

// windowsRelease signs a zip holding members under the Windows asset name.
func windowsRelease(t *testing.T, members ...[2]string) releaseFixture {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, m := range members {
		f, err := zw.Create(m[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(m[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	pub, priv := vendorKeypair(t)
	sum := sha256.Sum256(buf.Bytes())
	asset := (&Service{goos: windowsGOOS, goarch: runtimeGOARCH(), src: testSource}).getBinaryName()
	manifest := []byte(hex.EncodeToString(sum[:]) + "  " + asset + "\n")
	return releaseFixture{pub: pub, priv: priv, archive: buf.Bytes(), manifest: manifest, sig: signManifest(priv, manifest)}
}

// windowsService is a Service built for Windows over fsys, serving release. An
// escalation fails the test: Windows has none.
func windowsService(t *testing.T, release releaseFixture, fsys FileSystem) *Service {
	t.Helper()
	svc := signedServiceFor(t, release.pub, fsys, serveFixture(t, &release))
	svc.goos = windowsGOOS
	svc.elevate = func(_, execPath string) error {
		t.Errorf("an escalation was asked for %s", execPath)
		return errors.New("no sudo")
	}
	return svc
}

// installWindowsSet writes an old program, and its companion, in a new
// directory.
func installWindowsSet(t *testing.T, companion bool) (exe, hook string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe, hook = filepath.Join(dir, testSource.Product+".exe"), filepath.Join(dir, companionName+".exe")
	if err := os.WriteFile(exe, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if companion {
		if err := os.WriteFile(hook, []byte("old companion"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return exe, hook
}

// TestAWindowsUpgradeReplacesARunningProgram runs the whole flow, download to
// probe, on programs that run: what is installed, what is kept, and what is
// left for the next time.
func TestAWindowsUpgradeReplacesARunningProgram(t *testing.T) {
	t.Parallel()
	crashed := errors.New("the new binary crashed")
	type tc struct {
		name      string
		companion bool
		probe     bool
		verdict   error
		// stuck refuses the companion's replacement.
		stuck      bool
		wantErr    *errs.Error
		wantExe    string
		wantHook   string
		wantKept   string
		wantLeft   int
		wantFields string
	}
	tests := []tc{
		{name: "the program alone", wantExe: "new binary", wantHook: "<absent>", wantKept: "<absent>", wantLeft: 1},
		{name: "with its companion", companion: true, wantExe: "new binary", wantHook: "new companion", wantKept: "<absent>", wantLeft: 2},
		{name: "a probe that passes keeps the previous one", probe: true, wantExe: "new binary", wantHook: "<absent>", wantKept: "old binary"},
		{
			name: "a probe that fails puts it back", probe: true, verdict: crashed, wantErr: ProbeFailed,
			wantExe: "old binary", wantHook: "<absent>", wantKept: "<absent>", wantFields: "rolled_back=true",
		},
		{
			name: "a probe that fails puts the set back", companion: true, probe: true, verdict: crashed, wantErr: ProbeFailed,
			wantExe: "old binary", wantHook: "old companion", wantKept: "<absent>", wantFields: "rolled_back=true",
		},
		{
			name: "a companion that cannot be replaced puts the program back", companion: true, stuck: true, wantErr: ReplacementFailed,
			wantExe: "old binary", wantHook: "old companion", wantKept: "<absent>", wantFields: "rolled_back=true",
		},
	}
	runCase := func(t *testing.T, c tc) {
		exe, hook := installWindowsSet(t, c.companion)
		disk := &windowsFS{exe: exe}
		disk.run(t, exe)
		if c.companion {
			disk.run(t, hook)
		}
		if c.stuck {
			disk.refuse = refuseAfter("rename staged "+filepath.Base(hook), 0, os.ErrInvalid)
		}
		release := windowsRelease(t, [2]string{filepath.Base(exe), "new binary"}, [2]string{filepath.Base(hook), "new companion"})
		svc := windowsService(t, release, disk).WithCompanions(companionName)
		if c.probe {
			svc.WithProbe([]string{"version"}, time.Second)
			svc.probe.run = func(context.Context, string, []string) error { return c.verdict }
		}

		err := svc.downloadAndReplace("v2.0.0", nil)

		if c.wantErr == nil && err != nil || c.wantErr != nil && !errors.Is(err, c.wantErr) {
			t.Fatalf("downloadAndReplace() = %v (%s), want %v", err, diagnose(err), c.wantErr)
		}
		if !strings.Contains(diagnose(err), c.wantFields) {
			t.Errorf("diagnose() = %q, want %q in it", diagnose(err), c.wantFields)
		}
		if got := readOr(t, exe); got != c.wantExe {
			t.Errorf("program = %q, want %q", got, c.wantExe)
		}
		if got := readOr(t, hook); got != c.wantHook {
			t.Errorf("companion = %q, want %q", got, c.wantHook)
		}
		if got := readOr(t, exe+prevSuffix); got != c.wantKept {
			t.Errorf("kept = %q, want %q", got, c.wantKept)
		}
		if left := leftOvers(t, filepath.Dir(exe)); len(left) != c.wantLeft {
			t.Errorf("left over: %q, want %d", left, c.wantLeft)
		}
		if disk.gaps != 0 {
			t.Errorf("the program had no name after %d steps", disk.gaps)
		}
	}
	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// TestALaterWindowsUpgradeSweepsWhatOneLeft pins what may be removed: the
// previous versions of this program once they have ended, in its directory,
// and nothing that only looks like one.
func TestALaterWindowsUpgradeSweepsWhatOneLeft(t *testing.T) {
	t.Parallel()
	exe, _ := installWindowsSet(t, false)
	dir := filepath.Dir(exe)
	disk := &windowsFS{exe: exe}
	release := windowsRelease(t, [2]string{filepath.Base(exe), "new binary"})
	upgrade := func() {
		t.Helper()
		disk.run(t, exe)
		if err := windowsService(t, release, disk).downloadAndReplace("v2.0.0", nil); err != nil {
			t.Fatalf("downloadAndReplace() = %v (%s)", err, diagnose(err))
		}
	}
	//: one version still runs at each upgrade, and both stay.
	upgrade()
	upgrade()
	if left := leftOvers(t, dir); len(left) != 2 {
		t.Fatalf("left over while they run: %q, want 2", left)
	}

	random := strings.Repeat("A", asideRandomLen)
	outside := filepath.Join(t.TempDir(), "precious")
	foreign := []string{
		filepath.Join(dir, "other.exe"+asideMark+random),
		filepath.Join(dir, "my"+filepath.Base(exe)+asideMark+random),
		exe + asideMark + random + "A",
		exe + asideMark + strings.ToLower(random),
		exe + asideMark + random[1:] + "1",
		exe + asideMark + "backup",
		outside,
	}
	for _, path := range foreign {
		if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link, folder := exe+asideMark+strings.Repeat("B", asideRandomLen), exe+asideMark+strings.Repeat("C", asideRandomLen)
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}

	disk.end()
	if err := windowsService(t, release, disk).downloadAndReplace("v2.0.0", nil); err != nil {
		t.Fatalf("downloadAndReplace() = %v (%s)", err, diagnose(err))
	}

	want := []string{filepath.Base(exe), filepath.Base(link), filepath.Base(folder)}
	for _, path := range foreign[:len(foreign)-1] {
		want = append(want, filepath.Base(path))
	}
	slices.Sort(want)
	if got := dirEntries(t, dir); !slices.Equal(got, want) {
		t.Errorf("directory = %q, want %q", got, want)
	}
	if got := readOr(t, outside); got != "keep" {
		t.Errorf("the file a link reaches = %q, want it untouched", got)
	}
}

// TestASweepKeepsTheOnlyCopy pins the one case where a file set aside is the
// program itself: its name is missing.
func TestASweepKeepsTheOnlyCopy(t *testing.T) {
	t.Parallel()
	target := filepath.Join(t.TempDir(), "widget.exe")
	only := asideName(target)
	if err := os.WriteFile(only, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc := &Service{goos: windowsGOOS, fs: osFileSystem{}}
	svc.sweepAside(target)
	if got := readOr(t, only); got != "old binary" {
		t.Fatalf("the only copy = %q, want it kept", got)
	}
	//: the control: the same file goes once the program has its name.
	if err := os.WriteFile(target, []byte("new binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc.sweepAside(target)
	if got := readOr(t, only); got != "<absent>" {
		t.Errorf("the previous version = %q, want it swept", got)
	}
}

// TestAnotherUpgradeFreesAKeptProgramThatStillRuns pins WithProbe's promise
// across two upgrades of a program that has not been restarted: the second
// keeps the binary it replaces, although the first's still runs.
func TestAnotherUpgradeFreesAKeptProgramThatStillRuns(t *testing.T) {
	t.Parallel()
	exe, _ := installWindowsSet(t, false)
	disk := &windowsFS{exe: exe}
	for _, version := range []string{"second", "third"} {
		disk.run(t, exe)
		svc := windowsService(t, windowsRelease(t, [2]string{filepath.Base(exe), version}), disk).WithProbe([]string{"version"}, time.Second)
		svc.probe.run = func(context.Context, string, []string) error { return nil }
		if err := svc.downloadAndReplace("v2.0.0", nil); err != nil {
			t.Fatalf("downloadAndReplace() = %v (%s)", err, diagnose(err))
		}
	}
	if got := readOr(t, exe+prevSuffix); got != "second" {
		t.Errorf("kept = %q, want the program the last upgrade replaced", got)
	}
	if left := leftOvers(t, filepath.Dir(exe)); len(left) != 1 {
		t.Errorf("left over: %q, want the first program alone", left)
	}
}

// TestAWindowsDirectoryThatRefusesTheFileRefusesTheUpdate pins that nothing is
// staged elsewhere and nothing elevated, and that the advice is Windows' own.
// It reads the platform ExplainUpgradeFailure answers for, so it is not
// parallel.
func TestAWindowsDirectoryThatRefusesTheFileRefusesTheUpdate(t *testing.T) {
	built := runtimeGOOS
	t.Cleanup(func() { runtimeGOOS = built })
	runtimeGOOS = func() string { return windowsGOOS }
	var asked []string
	fsys := untouchedFS(t)
	fsys.createTempFunc = func(dir, _ string) (*os.File, error) {
		asked = append(asked, dir)
		return nil, &os.PathError{Op: "open", Path: dir, Err: os.ErrPermission}
	}
	fsys.executableFunc = func() (string, error) { return filepath.Join("apps", "widget.exe"), nil }
	svc := windowsService(t, windowsRelease(t, [2]string{"widget.exe", "new binary"}), fsys)

	err := svc.downloadAndReplace("v2.0.0", nil)

	if !errors.Is(err, StagingFailed) || !slices.Equal(asked, []string{"apps"}) {
		t.Fatalf("downloadAndReplace() = %v after asking %q, want StagingFailed after the install directory alone", err, asked)
	}
	var said bytes.Buffer
	testSource.ExplainUpgradeFailure(&said, "upgrade failed", err)
	testSource.ExplainUpgradeRefusal(&said)
	if !strings.Contains(said.String(), "started as administrator") || strings.Contains(strings.ToLower(said.String()), "sudo") {
		t.Errorf("the advice is %q, want an administrator's terminal and no sudo", said.String())
	}
}

// TestALostNameIsExplained pins the one failure that leaves no program under
// its name: the error says where it is and the advice says what to do.
func TestALostNameIsExplained(t *testing.T) {
	t.Parallel()
	exe, _ := installWindowsSet(t, false)
	disk := &windowsFS{exe: exe, refuse: func(op, _, newpath string) error {
		if op == "rename" && newpath == "widget.exe" {
			return os.ErrPermission
		}
		return nil
	}}
	svc := windowsService(t, windowsRelease(t, [2]string{"widget.exe", "new binary"}), unlinkableFS{FileSystem: disk, lister: disk})
	svc.waiter = &recordingWaiter{}

	err := svc.downloadAndReplace("v2.0.0", nil)

	left := leftOvers(t, filepath.Dir(exe))
	if !errors.Is(err, ReplacementFailed) || len(left) != 1 || asideOf(err) != filepath.Join(filepath.Dir(exe), left[0]) {
		t.Fatalf("downloadAndReplace() = %v (%s), left %q; want the error to name the file left", err, diagnose(err), left)
	}
	var said bytes.Buffer
	testSource.ExplainUpgradeFailure(&said, "upgrade failed", err)
	if !strings.Contains(said.String(), "lost its name") || !strings.Contains(said.String(), left[0]) {
		t.Errorf("the advice is %q, want it to name %s", said.String(), left[0])
	}
}

// TestALostNameInASetComesBackFromTheKeptLink pins the set's second chance:
// the kept link still holds a file whose name was lost.
func TestALostNameInASetComesBackFromTheKeptLink(t *testing.T) {
	t.Parallel()
	exe, hook := installWindowsSet(t, true)
	disk := &windowsFS{exe: exe}
	disk.run(t, hook)
	//: the kept link makes two names, so only a refusal that outlasts every
	//: attempt leads to the rename aside and its refused way back.
	disk.refuse = func(op, oldpath, newpath string) error {
		if newpath == filepath.Base(hook) && op == "rename" && !strings.HasSuffix(oldpath, prevSuffix) {
			return os.ErrPermission
		}
		return nil
	}
	release := windowsRelease(t, [2]string{filepath.Base(exe), "new binary"}, [2]string{filepath.Base(hook), "new companion"})
	svc := windowsService(t, release, disk).WithCompanions(companionName)
	svc.waiter = &recordingWaiter{}

	err := svc.downloadAndReplace("v2.0.0", nil)

	if !errors.Is(err, ReplacementFailed) || !strings.Contains(diagnose(err), "rolled_back=true") || asideOf(err) != "" {
		t.Errorf("downloadAndReplace() = %v (%s), want the set rolled back", err, diagnose(err))
	}
	if gotExe, gotHook := readOr(t, exe), readOr(t, hook); gotExe != "old binary" || gotHook != "old companion" {
		t.Errorf("program = %q, companion = %q, want both old", gotExe, gotHook)
	}
}

// TestAnAsideNameIsRecognised pins that the sweep knows every name the
// replacement gives: a change of crypto/rand.Text would part them.
func TestAnAsideNameIsRecognised(t *testing.T) {
	t.Parallel()
	for range 100 {
		name := filepath.Base(asideName(filepath.Join("apps", "widget.exe")))
		if !isAsideOf(name, "widget.exe") || !isAsideOf(name, "WIDGET.EXE") || isAsideOf(name, "gadget.exe") {
			t.Fatalf("%q is not recognised as widget.exe's alone", name)
		}
	}
}
