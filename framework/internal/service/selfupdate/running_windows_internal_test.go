//go:build windows

// What Windows lets be done to a program that is running, asked of Windows.
//
// The replacement in replace.go rests on these answers, and every one of them
// is about the kernel: a fake file system would only repeat what its author
// believed. The upgrades below then replace programs that really run.
package selfupdate

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// holdEnv tells a copy of this test binary to stay alive until its standard
// input closes: it is then a program running from the file under test.
const holdEnv string = "SELFUPDATE_TEST_HOLD"

// runningProgram is a copy of this test binary, running from its own file.
type runningProgram struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	done  chan error
}

// TestHoldProgram is the body of a runningProgram. In an ordinary run of the
// suite nothing asks for it, and it returns at once.
func TestHoldProgram(t *testing.T) {
	t.Parallel()
	//: only a copy started by startProgram holds.
	if os.Getenv(holdEnv) == "" {
		return
	}
	//: the line startProgram waits for: the image is mapped and running.
	if _, err := os.Stdout.WriteString("holding\n"); err != nil {
		t.Fatal(err)
	}
	//: until the parent closes the pipe, or dies and the system closes it.
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
}

// installProgram writes a runnable copy of this test binary at path. tail is
// appended to it: Windows runs the image all the same, and two copies can then
// be told apart on disk.
func installProgram(t *testing.T, path, tail string) {
	t.Helper()
	if err := os.WriteFile(path, programBytes(t, tail), 0o755); err != nil {
		t.Fatal(err)
	}
}

// programBytes is a runnable image that ends with tail.
func programBytes(t *testing.T, tail string) []byte {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	return append(image, tail...)
}

// startProgram runs the program installed at path and returns once it runs.
func startProgram(t *testing.T, path string) *runningProgram {
	t.Helper()
	cmd := exec.Command(path, "-test.run=^TestHoldProgram$")
	cmd.Env = append(os.Environ(), holdEnv+"=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", path, err)
	}
	p := &runningProgram{cmd: cmd, stdin: stdin, done: make(chan error, 1)}
	line, readErr := bufio.NewReader(stdout).ReadString('\n')
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(func() { p.stop(t) })
	if readErr != nil || strings.TrimSpace(line) != "holding" {
		t.Fatalf("%s said %q (%v), want it holding", path, line, readErr)
	}
	return p
}

// alive reports whether the program still runs.
func (p *runningProgram) alive() bool {
	select {
	case err := <-p.done:
		p.done <- err
		return false
	default:
		return true
	}
}

// stop ends the program and waits until Windows has let go of its file.
func (p *runningProgram) stop(t *testing.T) {
	t.Helper()
	//: closing an already closed pipe is the second stop of a test, not a fault.
	if err := p.stdin.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		t.Errorf("close the program's input: %v", err)
	}
	select {
	case err := <-p.done:
		p.done <- err
	case <-time.After(30 * time.Second):
		t.Error("the program did not end")
	}
}

// TestWhatWindowsAllowsOnARunningProgram asks the kernel each question the
// replacement depends on.
//
// The one that decides its shape is the fourth: a rename over a running
// program is refused while the file has one name and accepted once it has two,
// so a hard link aside is enough for the program's own name never to be
// absent.
func TestWhatWindowsAllowsOnARunningProgram(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exe := filepath.Join(dir, "widget.exe")
	first, second := filepath.Join(dir, "first"), filepath.Join(dir, "second")
	kept, aside := filepath.Join(dir, "widget.exe.prev"), filepath.Join(dir, "widget.exe.aside")
	installProgram(t, exe, "old")
	installProgram(t, first, "new")
	installProgram(t, second, "newer")
	program := startProgram(t, exe)

	type question struct {
		name string
		ask  func() error
		// refused is the answer ERROR_ACCESS_DENIED.
		refused bool
	}
	questions := []question{
		{name: "rename over a running program", ask: func() error { return os.Rename(first, exe) }, refused: true},
		{name: "remove a running program", ask: func() error { return os.Remove(exe) }, refused: true},
		{name: "hard-link a running program", ask: func() error { return os.Link(exe, kept) }},
		{name: "rename over a running program that has a second name", ask: func() error { return os.Rename(first, exe) }},
		{name: "remove a running program's last name", ask: func() error { return os.Remove(kept) }, refused: true},
		{name: "rename a running program over one that does not run", ask: func() error { return os.Rename(kept, exe) }},
		{name: "hard-link it again", ask: func() error { return os.Link(exe, kept) }},
		{name: "remove one of a running program's two names", ask: func() error { return os.Remove(kept) }},
		{name: "rename a running program aside", ask: func() error { return os.Rename(exe, aside) }},
		{name: "rename a file to the name it left", ask: func() error { return os.Rename(second, exe) }},
	}
	for _, q := range questions {
		err := q.ask()
		t.Logf("%s: %v", q.name, err)
		if q.refused != errors.Is(err, syscall.ERROR_ACCESS_DENIED) || (!q.refused && err != nil) {
			t.Errorf("%s = %v, want refused=%v", q.name, err, q.refused)
		}
		if !program.alive() {
			t.Fatalf("%s: the program no longer runs", q.name)
		}
	}
	program.stop(t)
	if err := os.Remove(aside); err != nil {
		t.Errorf("remove a program that ended = %v, want it gone", err)
	}
}

// openWithoutDelete opens path the way a scanner that shares reading alone
// does: until it is closed, nobody may rename or remove the file.
func openWithoutDelete(t *testing.T, path string) *os.File {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return os.NewFile(uintptr(h), path)
}

// TestWhatWindowsAnswersWhileAScannerHoldsAFile pins the answers a brief new
// attempt is for.
func TestWhatWindowsAnswersWhileAScannerHoldsAFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	staged, target := filepath.Join(dir, "staged"), filepath.Join(dir, "target")
	for _, path := range []string{staged, target} {
		if err := os.WriteFile(path, []byte(path), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	scanner := openWithoutDelete(t, staged)
	err := os.Rename(staged, target)
	t.Logf("rename a file a scanner holds: %v", err)
	if !errors.Is(err, syscall.Errno(32)) {
		t.Errorf("rename a held file = %v, want a sharing violation", err)
	}
	if err := scanner.Close(); err != nil {
		t.Fatal(err)
	}
	scanner = openWithoutDelete(t, target)
	err = os.Rename(staged, target)
	t.Logf("rename over a file a scanner holds: %v", err)
	if !errors.Is(err, syscall.ERROR_ACCESS_DENIED) && !errors.Is(err, syscall.Errno(32)) {
		t.Errorf("rename over a held file = %v, want a refusal", err)
	}
	if err := scanner.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(staged, target); err != nil {
		t.Errorf("rename once the scanner let go = %v, want it done", err)
	}
}

// endsWith reports whether the program installed at path is the one tail was
// appended to.
func endsWith(t *testing.T, path, tail string) bool {
	t.Helper()
	image, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("read the program: %v", err)
		return false
	}
	return bytes.HasSuffix(image, []byte(tail))
}

// watchName looks for path until the function it returns is called, which
// reports how often it looked and how often nothing had that name.
func watchName(path string) (stop func() (looked, absent int64)) {
	var looked, absent atomic.Int64
	done, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-done:
				return
			default:
			}
			if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
				absent.Add(1)
			}
			looked.Add(1)
		}
	}()
	return func() (int64, int64) {
		close(done)
		<-ended
		return looked.Load(), absent.Load()
	}
}

// TestAnUpgradeReplacesTheProgramThatRuns replaces, through the whole signed
// flow, a program and its companion while both run. What is asked of each
// case: the new program is in place and runs, the old processes live on, the
// program's name was never absent where the volume has links, what is left
// over is exactly what still runs, and the next upgrade sweeps it once it has
// ended.
func TestAnUpgradeReplacesTheProgramThatRuns(t *testing.T) {
	t.Parallel()
	passes, fails := []string{"-test.run=^$"}, []string{"-no-such-flag"}
	type tc struct {
		name       string
		companion  bool
		junction   bool
		unlinkable bool
		probe      []string
		wantErr    error
		wantTail   string
		wantKept   bool
		wantLeft   int
	}
	tests := []tc{
		{name: "alone", wantTail: "new", wantLeft: 1},
		{name: "through a junction", junction: true, wantTail: "new", wantLeft: 1},
		{name: "with its companion", companion: true, wantTail: "new", wantLeft: 2},
		{name: "with its companion through a junction", companion: true, junction: true, wantTail: "new", wantLeft: 2},
		{name: "with a probe that passes", probe: passes, wantTail: "new", wantKept: true},
		{name: "with a probe that fails", probe: fails, wantErr: ProbeFailed, wantTail: "old"},
		{name: "with its companion and a probe that fails", companion: true, probe: fails, wantErr: ProbeFailed, wantTail: "old"},
		{name: "on a volume without links", unlinkable: true, wantTail: "new", wantLeft: 1},
	}
	runCase := func(t *testing.T, c tc) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		real := filepath.Join(dir, "v1")
		if err := os.Mkdir(real, 0o700); err != nil {
			t.Fatal(err)
		}
		seen := real
		if c.junction {
			seen = filepath.Join(dir, "current")
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", seen, real).CombinedOutput(); err != nil {
				t.Fatalf("mklink /J: %v: %s", err, out)
			}
		}
		exe, hook := filepath.Join(seen, testSource.Product+".exe"), filepath.Join(seen, companionName+".exe")
		running := make([]*runningProgram, 0, 2)
		installProgram(t, exe, "old")
		running = append(running, startProgram(t, exe))
		if c.companion {
			installProgram(t, hook, "old")
			running = append(running, startProgram(t, hook))
		}
		image := string(programBytes(t, "new"))
		release := windowsRelease(t, [2]string{filepath.Base(exe), image}, [2]string{filepath.Base(hook), image})
		var disk FileSystem = setFS{exe: exe}
		if c.unlinkable {
			disk = unlinkableFS{FileSystem: disk, lister: osFileSystem{}}
		}
		upgrade := func() error {
			svc := windowsService(t, release, disk).WithCompanions(companionName)
			if c.probe != nil {
				svc.WithProbe(c.probe, time.Minute)
			}
			return svc.downloadAndReplace("v2.0.0", nil)
		}

		stop := watchName(exe)
		err = upgrade()
		looked, absent := stop()

		if !errors.Is(err, c.wantErr) {
			t.Fatalf("downloadAndReplace() = %v (%s), want %v", err, diagnose(err), c.wantErr)
		}
		t.Logf("looked for the program %d times, absent %d times; directory: %q", looked, absent, dirEntries(t, real))
		if absent != 0 && !c.unlinkable {
			t.Errorf("the program had no name %d times out of %d", absent, looked)
		}
		if !endsWith(t, exe, c.wantTail) || c.companion && !endsWith(t, hook, c.wantTail) {
			t.Errorf("the programs installed are not the %s ones", c.wantTail)
		}
		for _, program := range running {
			if !program.alive() {
				t.Error("a program that ran during the upgrade ended")
			}
		}
		if out, err := exec.Command(exe, passes...).CombinedOutput(); err != nil {
			t.Errorf("the program in place does not run: %v: %s", err, out)
		}
		if kept := slices.Contains(dirEntries(t, real), filepath.Base(exe)+prevSuffix); kept != c.wantKept {
			t.Errorf("%s kept = %v, want %v", prevSuffix, kept, c.wantKept)
		}
		if left := leftOvers(t, real); len(left) != c.wantLeft {
			t.Errorf("left over: %q, want %d", left, c.wantLeft)
		}

		for _, program := range running {
			program.stop(t)
		}
		if err := upgrade(); !errors.Is(err, c.wantErr) {
			t.Fatalf("the next downloadAndReplace() = %v (%s), want %v", err, diagnose(err), c.wantErr)
		}
		if left := leftOvers(t, real); len(left) != 0 {
			t.Errorf("left over after the next upgrade: %q, want none", left)
		}
	}
	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}

// TestAnUpgradeOutlastsAScanner replaces a file while a handle that shares
// neither its removal nor its renaming is open on it, or on the staged one,
// and is closed a moment later.
func TestAnUpgradeOutlastsAScanner(t *testing.T) {
	t.Parallel()
	for _, held := range []string{"staged", "widget.exe"} {
		t.Run(held, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for _, name := range []string{"staged", "widget.exe"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			scanner := openWithoutDelete(t, filepath.Join(dir, held))
			closed := make(chan error, 1)
			time.AfterFunc(100*time.Millisecond, func() { closed <- scanner.Close() })
			exe := filepath.Join(dir, "widget.exe")
			svc := &Service{goos: windowsGOOS, fs: osFileSystem{}}

			_, err := svc.replaceFile(filepath.Join(dir, "staged"), exe)

			if closeErr := <-closed; closeErr != nil {
				t.Fatal(closeErr)
			}
			if got := readOr(t, exe); err != nil || got != "staged" {
				t.Errorf("replaceFile() = %v with %q in place, want the staged file", err, got)
			}
		})
	}
}

// TestAPathThroughAJunctionIsResolved asks Windows what filepath.EvalSymlinks
// answers for a junction in the middle of a path, and pins that the Service
// names the file all the same, absent ones included.
func TestAPathThroughAJunctionIsResolved(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, junction := filepath.Join(dir, "v1"), filepath.Join(dir, "current")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "widget.exe"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", junction, real).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, out)
	}
	if got, err := filepath.EvalSymlinks(filepath.Join(junction, "widget.exe")); err == nil {
		t.Errorf("filepath.EvalSymlinks crossed the junction to %q: throughJunctions has no reason left", got)
	}
	got, err := osFileSystem{}.EvalSymlinks(filepath.Join(junction, "WIDGET.exe"))
	if want := filepath.Join(real, "widget.exe"); err != nil || got != want {
		t.Errorf("EvalSymlinks through a junction = %q, %v, want %q", got, err, want)
	}
	if got, err := (osFileSystem{}).EvalSymlinks(filepath.Join(junction, "none.exe")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("EvalSymlinks of an absent file through a junction = %q, %v, want it absent", got, err)
	}
}
