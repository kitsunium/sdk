package consumer_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kitsunium/sdk/pkg/v1/backoff"
	"github.com/kitsunium/sdk/pkg/v1/events"
	"github.com/kitsunium/sdk/pkg/v1/id"
	"github.com/kitsunium/sdk/pkg/v1/lock"
	"github.com/kitsunium/sdk/pkg/v1/net/server"
	"github.com/kitsunium/sdk/pkg/v1/observe/metrics"
	"github.com/kitsunium/sdk/pkg/v1/observe/metrics/statsbridge"
	"github.com/kitsunium/sdk/pkg/v1/probe"
	"github.com/kitsunium/sdk/pkg/v1/schedule"
	"github.com/kitsunium/sdk/pkg/v1/transition"
	"github.com/kitsunium/sdk/pkg/v1/validation"
)

// registry deliberately implements only the two consumer methods.
type registry struct {
	ready       probe.ReadinessCheck
	live        probe.LivenessCheck
	refuseReady error
	refuseLive  error
}

func (r *registry) AddReadiness(c probe.ReadinessCheck) error {
	r.ready = c
	return r.refuseReady
}

func (r *registry) AddLiveness(c probe.LivenessCheck) error {
	r.live = c
	return r.refuseLive
}

func TestInjectProbe(t *testing.T) {
	srv := server.New()
	var reg registry
	if err := srv.RegisterHealth(&reg); err != nil {
		t.Fatal(err)
	}
	if reg.ready.Name != "net/server" || reg.live.Name != reg.ready.Name || reg.ready.Check == nil || reg.live.Check == nil {
		t.Fatal("missing or mismatched checks")
	}
	if err := reg.ready.Check(context.Background()); err == nil {
		t.Fatal("a new server reported ready")
	}
	if err := reg.live.Check(); err != nil {
		t.Fatal(err)
	}
	if err := srv.RegisterHealth(nil); !errors.Is(err, probe.InvalidCheck) {
		t.Fatalf("nil registry: %v", err)
	}
	refusal := errors.New("refused")
	r := &registry{refuseReady: refusal}
	if err := srv.RegisterHealth(r); err != refusal || r.live.Check != nil {
		t.Fatalf("readiness refusal: %v", err)
	}
	r = &registry{refuseLive: refusal}
	if err := srv.RegisterHealth(r); err != refusal || r.ready.Check == nil {
		t.Fatalf("liveness refusal: %v", err)
	}
}

func TestCustomForwardStats(t *testing.T) {
	m := metrics.NewMeter()
	s := statsbridge.ForwardStats{Pending: 1, PendingBytes: 2, Enqueued: 3, Sent: 4, Retries: 5, Dropped: 6, Expired: 7, DeadLettered: 8}
	var calls int
	observer := statsbridge.Forward("custom", func() statsbridge.ForwardStats { calls++; return s })
	metrics.RegisterObservers(m, metrics.ObserverConfig{}, observer)
	for i := range 2 {
		snap := m.Collect()
		for j, name := range []string{"pending", "pending_bytes", "enqueued", "sent", "retries", "dropped", "expired", "dead_lettered"} {
			stat, ok := snap.Sums["kitsunium.forward."+name]
			unit := "{batch}"
			if name == "pending_bytes" {
				unit = "By"
			}
			want := int64(j + 1)
			if name == "pending" {
				want += int64(i)
			}
			if !ok || len(stat.Points) != 1 || stat.Points[0].Value != want || stat.Monotonic != (j >= 2) || stat.Unit != unit {
				t.Errorf("%s collection %d: %+v", name, i, stat)
			}
		}
		s.Pending++
	}
	if calls != 3 {
		t.Fatalf("got %d calls for registration and two collections", calls)
	}
}

func TestTimeAndTransition(t *testing.T) {
	start := time.Date(2032, 2, 28, 23, 59, 0, 0, time.UTC)
	cron, err := schedule.Parse("0 0 29 2 *")
	if err != nil {
		t.Fatal(err)
	}
	next, ok := cron(start)
	if !ok || !next.Equal(start.Add(time.Minute)) {
		t.Fatalf("calendar next: %v %v", next, ok)
	}
	if _, err := schedule.Every(0); !errors.Is(err, schedule.InvalidInterval) {
		t.Fatalf("interval: %v", err)
	}
	trigger, err := transition.ParseTrigger("event")
	if err != nil {
		t.Fatal(err)
	}
	step := transition.Step[string]{Event: "pay", From: "open", To: "paid", Trigger: trigger}
	if step.Trigger != transition.TriggerEvent || step.Trigger.String() != "event" {
		t.Fatalf("trigger: %+v", step)
	}
	if _, err := transition.ParseTrigger("other"); !errors.Is(err, transition.TriggerUnknown) {
		t.Fatalf("bad trigger: %v", err)
	}
	curve := backoff.Backoff{BaseDelay: time.Second, MaxDelay: 3 * time.Second, Multiplier: 2}
	if wait := curve.Delay(10); wait != 3*time.Second {
		t.Fatalf("capped delay: %v", wait)
	}
	if _, found := backoff.RetryAfter(nil); found {
		t.Fatal("unexpected retry hint")
	}
}

func TestTypedEvent(t *testing.T) {
	type created struct{ Key string }
	key, err := id.New(id.UUIDv4Scheme)
	if err != nil {
		t.Fatal(err)
	}
	if err := validation.Check(key, validation.Required[string]()); err != nil {
		t.Fatal(err)
	}
	if err := validation.Check("", validation.Required[string]()); !errors.Is(err, validation.Failed) {
		t.Fatalf("required: %v", err)
	}
	bus := events.New()
	var got string
	err = events.On(bus, events.Handler[created]{Name: "capture", Handle: func(_ context.Context, msg created) error { got = msg.Key; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bus.Publish(t.Context(), created{Key: key}); err != nil || got != key {
		t.Fatalf("delivery: %q, %v", got, err)
	}
}

func TestFence(t *testing.T) {
	locker, err := lock.NewMemory(lock.MemoryConfig{TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	var last uint64
	for range 2 {
		lease, err := locker.Acquire(t.Context(), "owner")
		if err != nil {
			t.Fatal(err)
		}
		fence := uint64(lease.Fence())
		if err := lease.Release(t.Context()); err != nil {
			t.Fatal(err)
		}
		if fence <= last {
			t.Fatalf("non-increasing fence: %d after %d", fence, last)
		}
		last = fence
	}
}
