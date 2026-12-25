package entitlement

import (
	"bytes"
	"encoding/hex"
	"log"
	"path/filepath"
)

// keptAnswerName is the file of the last answer about subject, beside the roster's.
//
// One per subject, because the identities of one user share the cache, and an answer to
// the second must not take away the refusal of the first. The subject is there as a
// digest: a name somebody else chose is not put in a path.
func keptAnswerName(subject string) string {
	digest := payloadDigest([]byte(subject))
	//: Hexadecimal, so it is the same name where case does not count.
	return "grant." + hex.EncodeToString(digest[:]) + ".signed.json"
}

// keepAnswer remembers an answer that decided, in the process and in the cache.
//
// The bytes are kept as they came, so that reading them back authenticates them
// again. A cache that cannot be written costs a log line, as for a roster: the process
// still has the answer, and the next one asks. A refusal that was not written does not
// outlive the process.
func (s *Service) keepAnswer(raw []byte, answer *endpointAnswer, subject string) {
	s.keptMu.Lock()
	//: One that ended after a later one does not replace it.
	if answer.supersedes(s.reopenAnswer(s.keptRaw[subject], subject)) {
		//: Made on the first answer, since most verifiers never have one.
		if s.keptRaw == nil {
			s.keptRaw = map[string][]byte{}
		}
		s.keptRaw[subject] = bytes.Clone(raw)
	}
	s.keptMu.Unlock()
	//: No cache, so the process alone remembers.
	if s.cacheDir == "" {
		//: Nothing to write.
		return
	}
	s.holdCacheForWrite(func() {
		//: Compared and replaced under one guard, as the roster is.
		if !answer.supersedes(s.answerOnDisk(subject)) {
			//: Another process has the later one.
			return
		}
		//: Best effort, and said.
		if writeErr := installCacheFile(s.cacheDir, keptAnswerName(subject), raw); writeErr != nil {
			log.Printf("cannot keep the access point's answer (%v: %s); the next start will have to ask", writeErr, diagnose(writeErr))
		}
	})
}

// heldAnswer returns the last answer about subject this machine kept, or nil: the
// later of the process's and the cache's.
func (s *Service) heldAnswer(subject string) *endpointAnswer {
	s.keptMu.Lock()
	inProcess := s.reopenAnswer(s.keptRaw[subject], subject)
	s.keptMu.Unlock()
	//: The process is the only memory there is.
	if s.cacheDir == "" {
		//: Nil when it never had an answer.
		return inProcess
	}
	var onDisk *endpointAnswer
	s.holdCacheForRead(func() { onDisk = s.answerOnDisk(subject) })
	//: Another process may have asked since.
	if onDisk != nil && onDisk.supersedes(inProcess) {
		//: The later one.
		return onDisk
	}
	//: The process's, or none.
	return inProcess
}

// answerOnDisk reads the cache's answer. Its caller holds the cache's guard.
func (s *Service) answerOnDisk(subject string) *endpointAnswer {
	raw, readErr := readCappedFile(filepath.Join(s.cacheDir, keptAnswerName(subject)))
	//: Absent is the ordinary case, and an unreadable file says nothing more.
	if readErr != nil {
		//: No answer kept.
		return nil
	}
	//: A file is believed for its signature alone.
	return s.reopenAnswer(raw, subject)
}

// reopenAnswer authenticates bytes that were kept, and returns nil for none, for ones
// that no key signs any more, and for another machine's.
func (s *Service) reopenAnswer(raw []byte, subject string) *endpointAnswer {
	//: Never filled.
	if raw == nil {
		//: No answer kept.
		return nil
	}
	answer, openErr := s.openAnswer(raw, subject)
	//: Not usable is not kept.
	if openErr != nil {
		//: The next answer replaces it.
		return nil
	}
	//: As good as the day it came, but for the clock.
	return answer
}
