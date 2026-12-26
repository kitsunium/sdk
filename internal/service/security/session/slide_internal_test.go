package session

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/kitsunium/sdk/internal/kernel/clock"
	"github.com/kitsunium/sdk/internal/kernel/errs"

	coresession "github.com/kitsunium/sdk/internal/core/security/session"
)

// slideOrigin is the instant every session in this file is minted at.
var slideOrigin = time.Date(2031, 3, 7, 4, 5, 6, 0, time.UTC)

// slidingStore opens a file store on dir with the given idle window, skipping
// where the file store honestly refuses to exist. Its flushes go through rec:
// one flush is one record written.
func slidingStore(t *testing.T, clk clock.Timed, dir string, idle time.Duration, rec *flushRecorder) *fileStore {
	t.Helper()
	store, err := NewFileStore(FileConfig{
		IdleTimeout: idle, AbsoluteTimeout: 100 * time.Hour, Clock: clk, Dir: dir, Key: internalKey(t),
	})
	if errs.HasReason(err, "UNSUPPORTED_PLATFORM") {
		t.Skip("file store has no native mechanic on this platform")
	}
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	concrete, ok := store.(*fileStore)
	if !ok {
		t.Fatalf("NewFileStore returned %T, want *fileStore", store)
	}
	concrete.syncDir = func() error { return rec.flush(concrete.dir) }
	return concrete
}

// mintSliding mints a session and forgets the write that did it.
func mintSliding(t *testing.T, store *fileStore, rec *flushRecorder) coresession.ID {
	t.Helper()
	fresh, err := store.New(context.Background())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rec.reset()
	return fresh.ID()
}

// loadSliding loads id, and fails unless it is live, expires at want and cost
// exactly writes records written.
func loadSliding(t *testing.T, store *fileStore, rec *flushRecorder, id coresession.ID, want time.Time, writes int) {
	t.Helper()
	at := store.win.clk.Now().Sub(slideOrigin)
	loaded, err := store.Load(context.Background(), id)
	if err != nil {
		t.Fatalf("Load at +%v: %v", at, err)
	}
	if !loaded.ExpiresAt().Equal(want) {
		t.Errorf("Load at +%v: ExpiresAt = +%v, want +%v", at, loaded.ExpiresAt().Sub(slideOrigin), want.Sub(slideOrigin))
	}
	if got := len(rec.take()); got != writes {
		t.Errorf("Load at +%v wrote %d records, want %d", at, got, writes)
	}
}

// TestALoadRecordsTheSlideOncePerStep pins when Load writes: not while the
// window would barely move, and as soon as it moves by a step. The value it
// returns always carries the deadline the store holds, and that deadline is
// the one the session dies at.
func TestALoadRecordsTheSlideOncePerStep(t *testing.T) {
	t.Parallel()
	const idle time.Duration = 30 * time.Minute
	manual := clock.NewManualClock(slideOrigin)
	rec := &flushRecorder{}
	store := slidingStore(t, manual, filepath.Join(t.TempDir(), "sessions"), idle, rec)
	id := mintSliding(t, store, rec)

	//: two reads close together: the deadline is still the minting's.
	loadSliding(t, store, rec, id, slideOrigin.Add(idle), 0)
	manual.Advance(time.Minute - time.Nanosecond)
	loadSliding(t, store, rec, id, slideOrigin.Add(idle), 0)
	//: a full step since the last recorded slide: this one is recorded.
	manual.Advance(time.Nanosecond)
	loadSliding(t, store, rec, id, slideOrigin.Add(time.Minute+idle), 1)
	//: read again half a minute later, then left alone: it dies at the
	//: deadline that read returned, half a minute before now+idle.
	manual.Advance(30 * time.Second)
	loadSliding(t, store, rec, id, slideOrigin.Add(time.Minute+idle), 0)
	manual.Advance(idle - 30*time.Second)
	if _, err := store.Load(context.Background(), id); !errs.HasCode(err, coresession.CodeExpired) {
		t.Errorf("Load at the recorded deadline = %v, want CodeExpired", err)
	}
}

// TestAShortWindowStaysAliveWhileItIsRead pins that the step follows the
// window: with one shorter than a minute, a fixed step would let a session
// expire between two reads that are well inside its window.
func TestAShortWindowStaysAliveWhileItIsRead(t *testing.T) {
	t.Parallel()
	for _, idle := range []time.Duration{20 * time.Second, 5 * time.Nanosecond} {
		t.Run(idle.String(), func(t *testing.T) {
			t.Parallel()
			manual := clock.NewManualClock(slideOrigin)
			rec := &flushRecorder{}
			store := slidingStore(t, manual, filepath.Join(t.TempDir(), "sessions"), idle, rec)
			id := mintSliding(t, store, rec)
			//: a read every fifth of the window, over ten windows.
			for range 50 {
				manual.Advance(idle / 5)
				loadSliding(t, store, rec, id, manual.Now().Add(idle), 1)
			}
		})
	}
}

// TestAClockSetBackStillMovesTheDeadlineBack pins the other direction: a read
// at an earlier instant than the recorded one is recorded at once, so skipping
// a write never leaves a session a later deadline than its last read gives it.
func TestAClockSetBackStillMovesTheDeadlineBack(t *testing.T) {
	t.Parallel()
	const idle time.Duration = 30 * time.Minute
	dir := filepath.Join(t.TempDir(), "sessions")
	rec := &flushRecorder{}
	store := slidingStore(t, clock.NewManualClock(slideOrigin), dir, idle, rec)
	id := mintSliding(t, store, rec)
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	earlier := slideOrigin.Add(-10 * time.Second)
	reopened := slidingStore(t, clock.NewManualClock(earlier), dir, idle, rec)
	loadSliding(t, reopened, rec, id, earlier.Add(idle), 1)
}

// TestARecordedSlideSurvivesAReopen pins that a recorded slide is on disk: a
// second store over the same directory finds the session alive past the
// deadline it was minted with, and dead at the recorded one.
func TestARecordedSlideSurvivesAReopen(t *testing.T) {
	t.Parallel()
	const idle time.Duration = 30 * time.Minute
	manual := clock.NewManualClock(slideOrigin)
	dir := filepath.Join(t.TempDir(), "sessions")
	rec := &flushRecorder{}
	store := slidingStore(t, manual, dir, idle, rec)
	id := mintSliding(t, store, rec)
	manual.Advance(20 * time.Minute)
	recorded := slideOrigin.Add(20*time.Minute + idle)
	loadSliding(t, store, rec, id, recorded, 1)
	manual.Advance(30 * time.Second)
	loadSliding(t, store, rec, id, recorded, 0)
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened := slidingStore(t, manual, dir, idle, rec)
	manual.Advance(29 * time.Minute)
	loadSliding(t, reopened, rec, id, manual.Now().Add(idle), 1)
	manual.Advance(idle)
	if _, err := reopened.Load(context.Background(), id); !errs.HasCode(err, coresession.CodeExpired) {
		t.Errorf("Load at the recorded deadline = %v, want CodeExpired", err)
	}
}
