package schedule

import "time"

// Schedule reports the first instant STRICTLY after `after` at which a job is
// due, and whether such an instant exists at all. A false second return means
// the schedule will never fire again; the scheduler disarms that entry and
// keeps running the others.
//
// Implementations MUST be pure — the same `after` always yields the same
// answer — and MUST be safe for concurrent use. The scheduler calls Next
// repeatedly, including several times in one pass when fires were missed, and
// a Schedule returning a value that is not strictly after its argument would
// make that loop spin forever.
type Schedule func(after time.Time) (next time.Time, ok bool)
