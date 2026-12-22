package statsbridge

// ForwardStatsValue holds the two gauges and six counters read at collection time.
// Read all fields from the same snapshot to keep their values consistent.
type ForwardStatsValue struct {
	// PendingBytes counts the bytes waiting for delivery.
	PendingBytes int64
	// Pending counts the batches waiting for delivery.
	Pending int
	// Enqueued counts batches accepted for delivery.
	Enqueued uint64
	// Sent counts batches delivered successfully.
	Sent uint64
	// Retries counts repeated delivery attempts.
	Retries uint64
	// Dropped counts batches discarded by the forwarder.
	Dropped uint64
	// Expired counts batches that expired before delivery.
	Expired uint64
	// DeadLettered counts batches diverted after a failed delivery.
	DeadLettered uint64
}
