package transition

import (
	"time"

	corestm "github.com/kitsunium/sdk/internal/core/transition"
)

// StepValue describes a declared change of state and the trigger that fires it.
// The caller owns the current state and decides when to apply the change.
type StepValue[S comparable] struct {
	// Event is the transition's name.
	Event string
	// From is the state it leaves.
	From S
	// To is the state it enters.
	To S
	// Trigger says how it fires: an event, a delay, a deadline or a guard.
	Trigger corestm.Trigger
	// Delay is After's duration; zero for every other trigger.
	Delay time.Duration
}
