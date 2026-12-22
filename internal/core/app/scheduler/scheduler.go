package scheduler

import (
	"context"

	corecal "github.com/kitsunium/sdk/internal/core/schedule"
)

// Job is the unit of work a [Scheduler] fires. It MUST honour ctx: the
// scheduler passes the context Run was called with, so cancelling that context
// is how a shutdown reaches a running job. A Job that ignores ctx delays Run's
// return by its own duration — the scheduler waits for it rather than
// abandoning it, because a job still running after the caller believes the
// scheduler stopped is worse than a slow shutdown.
//
// A Job's error is reported through [ResultValue] and is otherwise ignored: a
// failing job never stops the scheduler and never affects another entry.
type Job func(ctx context.Context) error

// Schedule selects the next due instant for a job.
type Schedule = corecal.Schedule
