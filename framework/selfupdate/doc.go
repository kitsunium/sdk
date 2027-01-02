// Package selfupdate replaces the running binary with a signed release: a newer
// one by itself, or the one its caller names.
//
// It is the framework's public package over framework/internal/service/selfupdate
// (ADR 0158): the value types and ports are aliases of the core selfupdate types
// and the functions delegate straight to the service implementation, which is
// built on pkg/v1 and nothing below it.
//
// # The order is the security property
//
// The hard part of a self-update is not the download. It is the order in which a
// candidate becomes trusted, and this package fixes it:
//
//  1. a detached ed25519 signature over the checksum manifest, verified against
//     the vendor key linked into the build;
//  2. the archive's SHA-256 against that now-authenticated manifest;
//  3. only then does anything touch the disk.
//
// A digest checked against an unauthenticated manifest proves nothing — an
// attacker who can substitute the archive can substitute the manifest beside it.
// Reversing steps 1 and 2 therefore turns the whole chain into decoration, which
// is why the order is asserted by the suite rather than left to a comment.
//
// A build with no vendor key installs NOTHING. That direction is deliberate: the
// alternative, skipping verification when no key is present, makes the security
// property depend on a build flag nobody checks.
//
// # Usage
//
//	src := selfupdate.Source{
//		Owner:      "acme",
//		StableRepo: "widget",
//		Product:    "widget",
//	}
//	svc := selfupdate.New(version, src).WithVendorKey(vendorKey)
//
//	info, err := svc.CheckForUpdate()
//	if err != nil { /* errs.HasCode(err, selfupdate.CodeDevBuild) … */ }
//	if info.Available {
//		_, err = svc.Upgrade()
//	}
//
// # Consent is separate from the upgrade, and escalation is separate again
//
// An explicit upgrade command is a deliberate act and needs no permission. An
// upgrade a caller did NOT ask for — a version floor enforced mid-run — does,
// and Source.AuthoriseUnattendedUpgrade is where that is decided: an explicit
// environment value settles it in either direction, otherwise a human is asked,
// otherwise the answer is no. Silence is not permission.
//
// Replacing a binary in a directory the user cannot write needs a SECOND opt-in.
// The two are deliberately different variables: opting into unattended upgrades
// must not silently grant privilege escalation.
//
// Both variable names are derived from Source.Product — `widget` yields
// WIDGET_AUTO_UPGRADE and WIDGET_ALLOW_SUDO — by uppercasing and folding
// punctuation to underscore.
//
// A product whose updates are silent by design builds its Service
// WithAutomaticConsent — its own consent, given at build, which
// Service.AuthoriseUnattendedUpgrade reads and an operator still overrules
// with <PREFIX>_AUTO_UPGRADE=0. It grants no escalation, and WithoutElevation
// forbids escalation outright, whatever <PREFIX>_ALLOW_SUDO says (ADR 0150).
//
// # Keys that rotate, a signature that names its release, a probe that rolls back
//
// Service.WithVendorKeys links several keys, in order, and a release verifies
// against any of them: a rotation publishes under the new key while builds that
// carry both accept it, and neither side has to be updated first (ADR 0150).
// Service.WithSignatureDomain makes each signature cover a domain — so a key
// that also signs other documents cannot have one read as a release — and makes
// the signed manifest say which tag it is and until when it may be installed
// ("# tag v1.4.0", "# expires 2026-12-31T00:00:00Z"): an older release replayed
// under a newer name, or a stale one, is refused. Service.WithProbe keeps the
// previous binary as <binary>.prev and runs the new one with the product's
// probe arguments; a probe that fails puts the previous one back
// (CodeProbeFailed).
//
// # Companions: a second executable from the same archive
//
// A product that ships more than one executable in its release archive — a
// thin client beside a daemon — declares the others with
// Service.WithCompanions. Each one installed beside the running binary is
// replaced from the archive that was already authenticated, as one set with
// the binary: every file staged, every previous one kept, then renamed, and a
// rename or a probe that fails puts back the files already replaced. One that
// is not installed is not created.
//
// # A named version, older ones included
//
// Service.Upgrade installs the latest release, and only when it is newer.
// Service.UpgradeTo installs the stable release the caller names, older or
// not, through the same key, signature and SHA-256 checks: going back is a
// decision, so nothing takes it by default. The function it takes runs once, after
// those checks and before the first rename, and its error stops the replacement
// and comes back as it is (ADR 0286).
//
// # Windows
//
// Windows neither removes the last name of a running program nor replaces it
// by a rename. So the previous file is first given a second name,
// <file>.old-<random>, by a hard link, and the rename then lands in one step:
// the program's name is never absent. What was running goes on running, from
// that second name; the next upgrade removes it once it has ended.
//
// On a volume without hard links (FAT, exFAT), the previous file is renamed
// aside and the new one renamed in, and between those two steps the name does not
// exist. A program started in that instant is not found, and a machine that
// stops there leaves the previous file under its <file>.old-<random> name, to be
// renamed back by hand. A second step that is refused puts the previous file
// back; when even that is refused, the error's set_aside field, which
// Source.ExplainUpgradeFailure prints, says where it is.
//
// A scanner may hold a new file for a moment: a refusal is tried again for
// a little over a second. Nothing is ever elevated on Windows: a directory the
// user cannot write refuses the upgrade (CodeStagingFailed), and the advice is
// an administrator's terminal or a directory of the user's own.
//
// # A limit a caller must know before relying on this
//
// **Without a signature domain, a compromised release host can serve an OLDER
// signed release.** The historical manifest is signed but carries no release
// tag, so a host that answers a request for v2 with v1's manifest, signature
// and archive passes every check and installs v1. WithSignatureDomain closes it
// by putting the tag and an expiry INSIDE the signed document; a product that
// has not adopted the format keeps the gap.
//
// It is recorded in ADR 0077 §Deferred rather than left to be discovered.
//
// # What this package does not do
//
// It does not roll back on its own. The replacement is atomic (temp file,
// chmod, rename) so there is no window where the binary is half-written, and
// without WithProbe the previous version is not kept once the rename lands; with a
// probe it is kept as <binary>.prev and put back when the probe fails.
package selfupdate
