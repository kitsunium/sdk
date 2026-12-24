package entitlement

import "bytes"

// LastVerifiedBundle returns the signed roster bundle this Service last accepted,
// byte for byte as it was published, so a caller can hand it to a process that
// verifies it for itself. ok is false, and raw nil, until one has been accepted.
//
// Accepted means authenticated under an accepted anchor, inside its window at
// the instant Verify was given, and not refused as older than one already known.
// It says nothing about the grant: a roster that refuses this machine is kept
// too, because it is the one a second verifier must read. The bytes come from an
// origin or, when none answers, from the cache; a cache that cannot be written
// does not empty them.
//
// They never go back to an earlier roster, and the window is not checked again
// here: whoever receives them runs the whole verification. The slice is a copy
// the caller owns. Safe for concurrent use, beside Verify included.
func (s *Service) LastVerifiedBundle() (raw []byte, ok bool) {
	s.verifiedMu.Lock()
	//: Released at the point it was acquired.
	defer s.verifiedMu.Unlock()
	//: Nothing accepted yet in this process.
	if s.verifiedRaw == nil {
		//: No bundle to hand on.
		return nil, false
	}
	//: A copy, so a caller writing into it cannot change what the next one reads.
	return bytes.Clone(s.verifiedRaw), true
}

// keepVerifiedBundle records the bytes of a roster that was just accepted.
//
// Its two callers, rosterFrom and cachedRoster, reach it after every refusal
// they can raise, so bytes merely received never arrive here. It takes ownership
// of raw, which neither of them writes to afterwards.
//
// judgeMark decides, against the mark of the bundle held: a newer roster
// replaces, an older one does not, and at an equal instant only the same
// statement does, possibly signed again under a new key. Both of those last cases
// happen: two verifications can finish in the opposite order to the one they were
// judged in, and the offline fallback can read a cache that differs from what
// this process fetched but could not install.
func (s *Service) keepVerifiedBundle(raw []byte) {
	//: Read before the lock, so a reader never waits for a signature check.
	offered := bundleMarkAnyAnchor(raw, s.anchors)
	s.verifiedMu.Lock()
	//: Released at the point it was acquired.
	defer s.verifiedMu.Unlock()
	//: Older, or another statement at the same instant.
	if !judgeMark(offered, s.verifiedMark).install {
		//: Keep the one already held.
		return
	}
	s.verifiedRaw, s.verifiedMark = raw, offered
}
