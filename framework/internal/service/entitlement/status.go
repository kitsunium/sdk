package entitlement

import (
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/kitsunium/sdk/internal/kernel/errs"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

// readCacheStage names the cache read in the stage field of the two refusals
// below, as the readers in cache.go spell it.
const readCacheStage string = "read_cache"

// CachedStatus reports what the last roster this machine cached says of the key it
// names, for a caller that shows a license rather than gates on it.
//
// The service itself makes no request, creates or modifies no file, and asks for no
// possession proof. It does call the Identity it was given: Discover, Fingerprint
// and, when that one offers another key, OfferPrevious. What those do is their
// author's: one that reads the network or uses a private key does so here too.
//
// The roster is checked on every call as Verify checks it: its signature against
// the same anchors, its window, the local clock against the newest signed instant
// already known, then the subject's term and the fingerprint. The network time
// servers are not asked.
//
// A status authorises nothing. It does not say this machine holds the key, a
// revocation newer than the cached roster is not in it, and a version below
// RequiredVersion is reported rather than refused. Verify stays the only gate.
//
// Errors come with a zero status: ErrRosterNotCached when nothing is cached,
// ErrRosterCacheUnreadable when what is there is not a readable roster,
// ErrRosterUnsigned, ErrRosterStale or ErrClockRegressed when it cannot be
// trusted now, ErrRevoked, ErrLicenseExpired or ErrKeyMismatch when it does not
// cover this machine, and ErrNoLicense or ErrAmbiguousLicense when this machine
// names no single key. Never ErrNoPossession, since nothing is proven, nor
// ErrRosterUnreachable, since no origin is asked.
func (s *Service) CachedStatus(now time.Time) (status coreent.StatusValue, err error) {
	subject, discoverErr := s.identity.Discover()
	//: No single key means no subject to look up. A CI seat could answer in
	//: Verify, and needs the network to do it.
	if discoverErr != nil {
		//: Propagate the absent or ambiguous key.
		return coreent.StatusValue{}, discoverErr
	}
	raw, readErr := s.readForStatus()
	//: Nothing cached, or nothing readable.
	if readErr != nil {
		//: Propagate which of the two.
		return coreent.StatusValue{}, readErr
	}
	//: Before any date is compared, as in Verify, and against the same evidence.
	if clockErr := judgeClock(s.newestMark(bundleMarkAnyAnchor(raw, s.anchors)), now); clockErr != nil {
		//: Every date reported would be read against a wrong clock.
		return coreent.StatusValue{}, clockErr
	}
	roster, parseErr := parseBundleAnyAnchor(raw, s.anchors, now)
	//: Forged, stale, or not a bundle at all.
	if parseErr != nil {
		//: Propagate the first two, and say the third of the file.
		return coreent.StatusValue{}, cacheRefusal(parseErr)
	}
	match, matchErr := s.identify(roster, subject, now)
	//: Refused by the roster; no proof is asked for either way.
	if matchErr != nil {
		//: Propagate the revocation, the closed term or the mismatch.
		return coreent.StatusValue{}, matchErr
	}
	//: What the roster says, and nothing this machine has proven.
	return coreent.StatusValue{
		Subject:         subject,
		ExpiresAt:       match.term.ExpiresAt,
		GraceEndsAt:     match.term.GraceEndsAt,
		State:           match.term.State(now, s.expiryNotice),
		RosterIssuedAt:  roster.IssuedAt,
		RosterExpiresAt: roster.ExpiresAt,
		RequiredVersion: roster.RequiredVersion,
	}, nil
}

// readForStatus reads the cached bundle's bytes with no exclusion.
//
// holdCacheForRead takes the cache lock on Windows, which can create the lock
// file and wait for its holder. A status promises to do neither, and pays for it
// there with a refresh that may have to be tried again.
func (s *Service) readForStatus() (raw []byte, err error) {
	//: No directory was configured, so nothing was ever kept.
	if s.cacheDir == "" {
		//: Never read a relative path from the working directory instead.
		return nil, refuse(coreent.ErrRosterNotCached,
			errs.String("stage", readCacheStage),
			errs.String("condition", "no cache directory configured, so there is nowhere to look"))
	}
	path := cachedBundlePath(s.cacheDir)
	raw, readErr := readCappedFile(path)
	//: The bytes, still entirely untrusted.
	if readErr == nil {
		//: The caller authenticates them.
		return raw, nil
	}
	//: Asked after the failure, so a file that can be read is opened once and
	//: looked at once. Absent is the ordinary first run; anything else is a
	//: file somebody has to look at.
	if _, statErr := os.Stat(path); errors.Is(statErr, fs.ErrNotExist) {
		//: Nothing has been cached here yet.
		return nil, refuse(coreent.ErrRosterNotCached,
			errs.String("stage", readCacheStage),
			errs.String("path", path))
	}
	//: Present, and not readable as a roster.
	return nil, cacheRefusal(readErr)
}

// cacheRefusal words a refusal for a caller that asked no origin anything.
//
// The readers it shares with Verify report bytes that are no roster as
// ErrRosterUnreachable, which says an origin could not be reached. About a local
// file that sentence is false, so it is replaced and its particulars are kept.
// Any other refusal is already about the document and passes unchanged.
func cacheRefusal(cause error) error {
	//: Forged, stale or superseded: true of these bytes wherever they came from.
	if !errors.Is(cause, coreent.ErrRosterUnreachable) {
		//: Nothing to reword.
		return cause
	}
	//: refuse and not classify: wrapping would keep the origin's own code.
	return refuse(coreent.ErrRosterCacheUnreadable,
		errs.String("stage", readCacheStage),
		errs.String("detail", particulars(cause)))
}
