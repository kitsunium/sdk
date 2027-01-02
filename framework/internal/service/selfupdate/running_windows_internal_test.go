//go:build windows

// What Windows lets be done to a program that is running, asked of Windows.
//
// The replacement in replace.go rests on these answers, and every one of them
// is about the kernel: a fake file system would only repeat what its author
// believed.
package selfupdate

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
// replacement depends on, in the order the replacement meets them.
func TestWhatWindowsAllowsOnARunningProgram(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	exe := filepath.Join(dir, "widget.exe")
	staged := filepath.Join(dir, "staged")
	kept := filepath.Join(dir, "widget.exe.prev")
	aside := filepath.Join(dir, "widget.exe.aside")
	installProgram(t, exe, "old")
	installProgram(t, staged, "new")
	program := startProgram(t, exe)

	type question struct {
		name string
		ask  func() error
		// refused is the answer ERROR_ACCESS_DENIED.
		refused bool
	}
	questions := []question{
		{name: "rename over a running program", ask: func() error { return os.Rename(staged, exe) }, refused: true},
		{name: "remove a running program", ask: func() error { return os.Remove(exe) }, refused: true},
		{name: "hard-link a running program", ask: func() error { return os.Link(exe, kept) }},
		{name: "rename over a running program that has a second name", ask: func() error { return os.Rename(staged, exe) }, refused: true},
		{name: "rename a running program aside", ask: func() error { return os.Rename(exe, aside) }},
		{name: "rename a file to the name it left", ask: func() error { return os.Rename(staged, exe) }},
		{name: "remove one of a running program's two names", ask: func() error { return os.Remove(aside) }},
		{name: "remove a running program's last name", ask: func() error { return os.Remove(kept) }, refused: true},
		{name: "rename a running program over one that does not run", ask: func() error { return os.Rename(kept, exe) }},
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
	err := os.Remove(exe)
	t.Logf("remove a program that ended: %v", err)
	if err != nil {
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
