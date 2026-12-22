package statsbridge_test

import (
	"testing"

	coremetrics "github.com/kitsunium/sdk/internal/core/observe/metrics"
	svcmetrics "github.com/kitsunium/sdk/internal/service/observe/metrics"
)

// countingObserver counts its Observe calls and reports two statistics, one
// with no kind.
type countingObserver struct{ calls int }

// Observe reports a counter, a gauge, and a kind-less statistic.
func (o *countingObserver) Observe(report coremetrics.ReportStat) {
	o.calls++
	report("x.count", coremetrics.StatCounter, "{x}", int64(o.calls))
	report("x.level", coremetrics.StatGauge, "", 7)
	report("x.nothing", 0, "", 1)
}

// TestAnObserverIsReadOncePerCollection: the registration reads it once,
// each collection once more whatever it reports; a statistic with no kind
// is dropped; the unit is bound.
func TestAnObserverIsReadOncePerCollection(t *testing.T) {
	t.Parallel()
	m := svcmetrics.NewMeter()
	o := &countingObserver{}
	svcmetrics.RegisterObservers(m, svcmetrics.ObserverConfig{}, o)
	if o.calls != 1 {
		t.Fatalf("the registration read the observer %d times, want 1", o.calls)
	}
	m.Collect()
	snap := m.Collect()
	if o.calls != 3 {
		t.Fatalf("two collections read the observer %d times in all, want 3", o.calls)
	}
	if got := snap.Sums["x.count"]; got.Points[0].Value != 3 || got.Unit != "{x}" || !got.Monotonic {
		t.Errorf("x.count = %+v", got)
	}
	if _, ok := snap.Sums["x.nothing"]; ok {
		t.Error("a statistic with no kind reached the meter")
	}
	if snap.Sums["x.level"].Points[0].Value != 7 || snap.Sums["x.level"].Monotonic {
		t.Errorf("x.level = %+v", snap.Sums["x.level"])
	}
}
