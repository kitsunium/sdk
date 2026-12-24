package oidc

import "time"

const (
	// DefaultFlowTTL is how long a sign-in may take when a config leaves TTL at
	// zero: long enough for a second factor, short enough for a code left in a
	// browser's history.
	DefaultFlowTTL time.Duration = 10 * time.Minute
	// MaxFlowTTL is the longest a sign-in may be configured to take.
	MaxFlowTTL time.Duration = time.Hour
)

// FlowConfig configures a Flow. The zero value is usable.
type FlowConfig struct {
	// TTL is how long after Start a callback is accepted, at most one hour. Zero
	// means DefaultFlowTTL. The session store's own timeouts apply as well.
	TTL time.Duration
}
