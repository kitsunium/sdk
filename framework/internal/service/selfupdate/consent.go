package selfupdate

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	coreupd "github.com/kitsunium/sdk/framework/internal/core/selfupdate"
)

// nullDevicePath is the well-known sink whose reads return EOF forever. It is a
// CHARACTER DEVICE, which is exactly why the mode test alone cannot exclude it.
const nullDevicePath string = "/dev/null"

// AutoUpgradeEnv authorises an upgrade the user did not explicitly request —
// the licence gate's mandatory update. Set it to 1/true/yes/on for CI images,
// devcontainers and hook-driven runs where no one can answer a prompt.
//
// Exported because the refusal message names it, and a refusal that does not

// AuthoriseUnattendedUpgrade reports whether a caller that did not ask to
// upgrade may nonetheless replace this binary.
//
// out receives the prompt; in supplies the answer; interactive says whether
// there is a human on the other end (the caller decides — see
// StdinIsTerminal — so a test does not need a pty). The environment is read
// here rather than passed so every call site honours the same variable.
//
// The order is: an explicit authorisation decides, in EITHER direction;
// otherwise a human is asked; otherwise the answer is no.
func (s SourceValue) AuthoriseUnattendedUpgrade(out io.Writer, in io.Reader, interactive bool) bool {
	granted, decided := consentFromEnv(os.Getenv(s.AutoUpgradeEnv()))
	//: An explicit value settles it without a prompt — that is the whole
	//: point of having one, for CI and devcontainers.
	if decided {
		//: Report the operator's standing answer.
		return granted
	}

	//: Nobody can answer, so nobody consented. Silence is not permission.
	if !interactive {
		//: Refuse; the caller prints the ways forward.
		return false
	}

	//: A human is watching — ask, rather than refusing a mandatory update
	//: they would obviously have accepted.
	return askUpgradeConsent(out, in)
}

// ExplainUpgradeRefusal prints every way to get the required update
// installed after consent was declined or could not be obtained.
//
// It is deliberately exhaustive, including the sudo opt-in, or on Windows,
// which has none, the administrator's terminal: the two
// authorisations are separate on purpose (one permits replacing the binary,
// the other permits doing it as root) and discovering the second one only
// after acting on the first is a bad afternoon.
func (s SourceValue) ExplainUpgradeRefusal(out io.Writer) {
	fmt.Fprintf(out, "%s does not download and replace its own binary without being asked.\n", s.Product)
	fmt.Fprintf(out, "  - run `%s upgrade` to install the required version now, or\n", s.Product)
	fmt.Fprintf(out, "  - set %s=1 to authorise updates that were not explicitly requested\n", s.AutoUpgradeEnv())
	fmt.Fprintf(out, "    (CI images, devcontainers, hook-driven runs — nothing there can answer a prompt)\n")
	//: Windows has no sudo to opt in to.
	if runtimeGOOS() == windowsGOOS {
		fmt.Fprintln(out, "  - a directory this user cannot write needs a terminal started as administrator")
		return
	}
	fmt.Fprintf(out, "  - installing into a directory this user cannot write additionally needs %s=1\n", s.SudoOptInEnv())
}

// ExplainUpgradeFailure prints what a refused upgrade means and what, if
// anything, resolves it. `action` names the operation that failed, so the
// same advice serves the gate ("cannot apply the required update") and the
// deliberate command ("upgrade failed").
//
// It exists because exit.Code's message parameter only reaches the structured
// --debug log (pkg/exit's logEvent is a no-op unless --debug is set): without
// this, an upgrade against a forged or unsigned release printed
// "Checking for updates..." and then nothing, exiting non-zero with no reason
// given. For a network blip that is merely poor; for an authenticity refusal
// it hides the one signal that must not be missed, and invites the user to
// go and install the bad release by hand.
//
// It prints THREE things, in descending order of how far they may travel: the
// error's public sentence, which is wire-safe and says what happened; its
// diagnostic half — fields and the cause's own words — which says where and
// why and is for this terminal and the log, never for a response body; and the
// advice, which is what to do about it.
func (s SourceValue) ExplainUpgradeFailure(out io.Writer, action string, err error) {
	fmt.Fprintf(out, "%s: %v\n", action, err)
	//: The public sentence names no path, no asset, no tag and not one word
	//: from the operating system — by design, because it is also what crosses
	//: a wire. The person who typed the command is on the other side of no
	//: wire at all, and "the update could not be staged" without "no space
	//: left on device" is a sentence they can do nothing with. So the
	//: diagnostic half is printed here and only here.
	if detail := diagnose(err); detail != "" {
		fmt.Fprintf(out, "  %s\n", detail)
	}
	//: Dispatch based on the variant to apply the correct logic.
	switch {
	//: A supply-chain signal. There is no retry that fixes this and no safe
	//: manual workaround, so say both.
	case errors.Is(err, coreupd.SignatureMissing), errors.Is(err, coreupd.SignatureInvalid):
		fmt.Fprintln(out, "  this release is not signed by the vendor key this build trusts.")
		fmt.Fprintln(out, "  do NOT install it by hand: a missing or wrong signature is exactly what a")
		fmt.Fprintln(out, "  substituted release looks like, and the checksum cannot tell the two apart.")
	//: The developer case: a local build has a compiler, not an update path.
	case errors.Is(err, coreupd.NoVendorKey):
		fmt.Fprintln(out, "  this binary was built from source and trusts no release signing key.")
		fmt.Fprintln(out, "  rebuild from source rather than self-updating.")
	//: Recoverable, but only through an opt-in the user has to know exists.
	case errors.Is(err, coreupd.ElevationNotAuthorised):
		fmt.Fprintf(out, "  set %s=1 to allow `sudo -n mv` into the install directory,\n", s.SudoOptInEnv())
		fmt.Fprintln(out, "  or re-run as the owner of that path.")
	//: Signed manifest, wrong bytes — ambiguous between corruption and
	//: tampering after signing, and the user cannot tell which. Say so.
	case errors.Is(err, coreupd.ChecksumMismatch), errors.Is(err, coreupd.ChecksumMissing):
		fmt.Fprintln(out, "  the archive does not match the signed manifest — a corrupted download,")
		fmt.Fprintln(out, "  or a release whose assets were changed after it was signed.")
	//: Everything else (the disk, the network, a 500).
	default:
		explainOtherFailure(out, err)
	}
}

// explainOtherFailure prints the advice for a failure that is no refusal of
// the release: what the disk needs on Windows, and a retry for the rest.
func explainOtherFailure(out io.Writer, err error) {
	//: Dispatch on what only the person at the terminal can settle.
	switch {
	//: Nothing has the program's name any more: that comes before any retry.
	case asideOf(err) != "":
		fmt.Fprintln(out, "  the installed program lost its name: rename the file set_aside names back to it.")
	//: No opt-in lifts this one on Windows, where nothing is ever elevated.
	case runtimeGOOS() == windowsGOOS && errors.Is(err, os.ErrPermission):
		fmt.Fprintln(out, "  this user may not write in the install directory, or another program holds the file.")
		fmt.Fprintln(out, "  run the command from a terminal started as administrator, or install the program")
		fmt.Fprintln(out, "  in a directory of yours.")
	//: Everything else (network, permissions, a 500) is worth retrying.
	default:
		fmt.Fprintln(out, "  retry once the problem is resolved.")
	}
}

// consentFromEnv reads the standing authorisation.
//
// The second result distinguishes "no answer recorded" from "the answer is
// no", which the caller needs: only the first falls through to a prompt.
// Unset and empty are the same thing — an exported variable set to nothing
// is not a decision.
func consentFromEnv(value string) (granted, decided bool) {
	//: Nothing recorded: fall through to asking.
	if strings.TrimSpace(value) == "" {
		//: No standing answer.
		return false, false
	}
	//: Anything set that is not an accepted "yes" is a NO, typos included.
	//: An opt-in that reads an unrecognised value as permission is not one.
	return truthyEnv(value), true
}

// askUpgradeConsent puts the question to the human at the keyboard.
//
// Default-no: a bare Enter, EOF, a closed stdin and an unreadable one all
// decline. The only accepted answers are an explicit yes.
func askUpgradeConsent(out io.Writer, in io.Reader) bool {
	//: An absent reader cannot answer; treat it as the absent human it is.
	if in == nil {
		//: Declined.
		return false
	}
	fmt.Fprint(out, "install it now, replacing this binary? [y/N]: ")

	answer, err := bufio.NewReader(in).ReadString('\n')
	//: A read that returned nothing at all (EOF on a closed stdin) is not an
	//: answer. A read that errored WITH data is one — ReadString reports EOF
	//: alongside the final unterminated line.
	if err != nil && answer == "" {
		fmt.Fprintln(out)
		//: Declined.
		return false
	}

	//: Dispatch based on the variant to apply the correct logic.
	switch strings.ToLower(strings.TrimSpace(answer)) {
	//: The only two spellings that mean yes.
	case "y", "yes":
		//: Authorised for this invocation only.
		return true
	//: Everything else, empty line included.
	default:
		//: Declined.
		return false
	}
}

// StdinIsTerminal reports whether a human could answer a prompt on this
// process's standard input.
//
// Callers pass the result to AuthoriseUnattendedUpgrade rather than letting it
// detect its own terminal, so the decision stays testable without a pty.
//
// # What this can and cannot tell apart
//
// A pipe, a regular file and a closed descriptor are excluded by the mode: none
// is a character device. The null device IS one, and is excluded by identity —
// os.SameFile against /dev/null, which is stdlib and portable, rather than a
// path comparison a redirect would defeat.
//
// What remains indistinguishable, without a cgo or x/sys ioctl this module
// cannot take (x/sys is banned SDK-wide), is one character device from another:
// stdin redirected from /dev/zero or /dev/random reads as a terminal here. Both
// answer a prompt with bytes nobody typed, so a caller in that position should
// set the unattended opt-in rather than rely on detection. Said out loud because
// the alternative is a comment claiming a precision this does not have.
func StdinIsTerminal() bool {
	info, err := os.Stdin.Stat()
	//: One refusal for the two ways stdin is decisively not a terminal: a stat
	//: we cannot read is not evidence of a human, and a pipe, a regular file or
	//: a closed descriptor is not a character device.
	if err != nil || !terminalLike(info.Mode()) {
		//: Assume unattended.
		return false
	}

	//: The null device passes the mode test and answers every prompt with EOF,
	//: so exclude it by identity rather than by name.
	return !isNullDevice(info)
}

// isNullDevice reports whether info describes the null device.
//
// os.SameFile compares what the filesystem says, so it holds through a symlink
// or a bind mount — a path comparison against the string "/dev/null" would not.
func isNullDevice(info os.FileInfo) bool {
	nullInfo, err := os.Stat(nullDevicePath)
	//: A platform with no /dev/null cannot have stdin pointing at it.
	if err != nil {
		//: Nothing to exclude.
		return false
	}

	//: Identity, not name.
	return os.SameFile(info, nullInfo)
}

// terminalLike reports whether a file mode is that of a character device.
//
// It excludes a pipe, a regular file and a closed descriptor. It does NOT
// exclude the null device, which is a character device too — StdinIsTerminal
// handles that separately, and this comment used to claim otherwise.
func terminalLike(mode os.FileMode) bool {
	//: A pipe (`echo x | tool run`) or a redirect to a file has no one behind it.
	return mode&os.ModeCharDevice != 0
}

// consentFromEnvironment is the operator's explicit answer, when there is one.
func (s SourceValue) consentFromEnvironment() (granted, decided bool) {
	//: the same reading AuthoriseUnattendedUpgrade makes first.
	return consentFromEnv(os.Getenv(s.AutoUpgradeEnv()))
}
