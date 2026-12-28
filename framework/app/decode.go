package app

import (
	"time"

	iapp "github.com/kitsunium/sdk/framework/internal/app"
)

// DefaultMaxBody is the largest request body an endpoint reads, unless the
// endpoint says otherwise with [MaxBody].
const DefaultMaxBody int64 = iapp.DefaultMaxBody

// DefaultBodyTimeout is how long an endpoint with a [Bulkhead] waits for a whole
// request body, unless the endpoint says otherwise with [BodyTimeout].
const DefaultBodyTimeout time.Duration = iapp.DefaultBodyTimeout
