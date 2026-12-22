package backoff_test

import (
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	corebackoff "github.com/kitsunium/sdk/internal/core/backoff"
	kerrs "github.com/kitsunium/sdk/internal/kernel/errs"
)

func throttled(fields ...kerrs.FieldValue) error {
	_, err := kerrs.ParseCode("invalid")
	return kerrs.Wrap(err, kerrs.WrapParams{}, fields...)
}

// TestRetryAfter pins what the helper reads: the retry_after_seconds field of
// the outermost *errs.Error, whole or fractional seconds, the outer word over
// an inner one, and nothing for a field that is absent, zero, negative or not
// a finite number.
func TestRetryAfter(t *testing.T) {
	t.Parallel()
	type tc struct {
		name   string
		err    error
		want   time.Duration
		wantOK bool
	}
	tests := []tc{
		{name: "nil", err: nil},
		{name: "a plain error", err: errors.New("down")},
		{name: "an errs error without the field", err: throttled(kerrs.Int("status", 503))},
		{name: "whole seconds", err: throttled(kerrs.Int("retry_after_seconds", 7)), want: 7 * time.Second, wantOK: true},
		{name: "fractional seconds", err: throttled(kerrs.Float("retry_after_seconds", 0.25)), want: 250 * time.Millisecond, wantOK: true},
		{name: "a sub-nanosecond delay is not zero", err: throttled(kerrs.Float("retry_after_seconds", 1e-12)), want: time.Nanosecond, wantOK: true},
		{name: "zero is no hint", err: throttled(kerrs.Int("retry_after_seconds", 0))},
		{name: "a negative delay is no hint", err: throttled(kerrs.Int("retry_after_seconds", -1))},
		{name: "NaN is no hint", err: throttled(kerrs.Float("retry_after_seconds", math.NaN()))},
		{name: "+Inf is no hint", err: throttled(kerrs.Float("retry_after_seconds", math.Inf(1)))},
		{name: "text is no hint", err: throttled(kerrs.String("retry_after_seconds", "soon"))},
		{name: "past a Duration is the longest one", err: throttled(kerrs.Float("retry_after_seconds", 1e300)), want: math.MaxInt64, wantOK: true},
		{
			name: "the outer word wins",
			err: kerrs.Wrap(throttled(kerrs.Int("retry_after_seconds", 7)), kerrs.WrapParams{},
				kerrs.Int("retry_after_seconds", 3)),
			want: 3 * time.Second, wantOK: true,
		},
		{
			name: "under a stdlib wrapper",
			err:  fmt.Errorf("call: %w", throttled(kerrs.Int("retry_after_seconds", 2))),
			want: 2 * time.Second, wantOK: true,
		},
	}
	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, ok := corebackoff.RetryAfter(c.err)
			if ok != c.wantOK || got != c.want {
				t.Fatalf("RetryAfter = %v, %v; want %v, %v", got, ok, c.want, c.wantOK)
			}
		})
	}
}
