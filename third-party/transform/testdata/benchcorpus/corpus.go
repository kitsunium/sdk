// Package benchcorpus supplies the same deterministic records to the codec
// benchmarks and the snapshot installation test.
package benchcorpus

import (
	"bytes"
	"fmt"
	"math/rand/v2"
)

// JSON renders at least n bytes of deterministic JSON records.
func JSON(n int) []byte {
	r := rand.New(rand.NewPCG(0x5EED, 0xC0FFEE))
	levels := []string{"debug", "info", "warn", "error"}
	svcs := []string{"api-gateway", "billing", "auth", "search", "notifier"}
	msgs := []string{
		"request completed", "cache miss, falling through to origin",
		"token verified", "retry scheduled after transient failure",
		"connection pool saturated, queuing",
	}
	var b bytes.Buffer
	b.Grow(n + 4096)
	ts := int64(1_756_000_000_000)
	for b.Len() < n {
		ts += int64(r.UintN(5000))
		fmt.Fprintf(&b,
			`{"ts":%d,"level":%q,"service":%q,"trace_id":"%032x","span_id":"%016x","msg":%q,"duration_ms":%d,"status":%d}`+"\n",
			ts, levels[r.IntN(len(levels))], svcs[r.IntN(len(svcs))],
			r.Uint64(), r.Uint64(), msgs[r.IntN(len(msgs))],
			r.IntN(2500), 200+r.IntN(5)*100)
	}
	return b.Bytes()
}
