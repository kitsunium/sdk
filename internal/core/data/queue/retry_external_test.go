package queue_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/kitsunium/sdk/internal/kernel/errs"

	corequeue "github.com/kitsunium/sdk/internal/core/data/queue"
)

// TestAGrowingRetryDelayNeedsARealCeiling pins MaxRetryDelay's refusals and
// its one accepted zero (ADR 0151). Zero is the policy every caller had before
// the field existed — a constant delay — and each refusal is a ceiling that is
// not one: negative, unrecordable, above nothing to grow from, or below the
// first step, which would silently shorten every wait the caller asked for.
func TestAGrowingRetryDelayNeedsARealCeiling(t *testing.T) {
	t.Parallel()
	base := corequeue.PolicyValue{VisibilityTimeout: usableTimeout, MaxDeliveries: 5, RetryDelay: time.Second}
	with := func(retry, ceiling time.Duration) corequeue.PolicyValue {
		policy := base
		policy.RetryDelay, policy.MaxRetryDelay = retry, ceiling
		return policy
	}
	cases := []struct {
		name    string
		problem string // empty: accepted
		policy  corequeue.PolicyValue
	}{
		{"no ceiling keeps the delay constant", "", with(time.Second, 0)},
		{"no ceiling and no delay", "", with(0, 0)},
		{"a ceiling above the delay", "", with(time.Second, time.Minute)},
		{"a ceiling equal to the delay", "", with(time.Second, time.Second)},
		{"a ceiling at MaxDeadlineOffset", "", with(time.Second, corequeue.MaxDeadlineOffset)},
		{"a negative ceiling", "negative", with(time.Second, -time.Second)},
		{"a ceiling past MaxDeadlineOffset", "past MaxDeadlineOffset", with(time.Second, corequeue.MaxDeadlineOffset+1)},
		{"a ceiling over a zero delay", "no RetryDelay to grow from", with(0, time.Minute)},
		{"a ceiling over a negative delay", "no RetryDelay to grow from", with(-time.Second, time.Minute)},
		{"a ceiling below the delay", "below RetryDelay", with(time.Minute, time.Second)},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			err := testCase.policy.Validate()
			if testCase.problem == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if !errs.HasCode(err, corequeue.CodeQueueMisconfigured) {
				t.Fatalf("Validate() = %v, want CodeQueueMisconfigured", err)
			}
			if got := fieldNamed(err); got != "MaxRetryDelay" {
				t.Errorf("Validate() names field %q, want MaxRetryDelay", got)
			}
			if got := fieldValue(err, "problem"); got != testCase.problem {
				t.Errorf("problem = %q, want %q", got, testCase.problem)
			}
		})
	}
}

// fieldValue returns the value of the field named key, or "".
func fieldValue(err error, key string) string {
	for _, field := range errs.FieldsOf(err) {
		if field.Key() == key {
			return field.StringValue()
		}
	}
	return ""
}

// TestDoNotRetryMarksTheFailureAndKeepsTheCauseItsOrigin pins the handler
// half of immediate dead-lettering (ADR 0151): the mark is what the consumer
// engine looks for, and it must never displace what a dead letter records.
// An SDK cause keeps its own reason, code and public words — origin wins —
// while a cause that has none of its own, or no cause at all, is recorded as
// NOT_RETRYABLE, whose public words say what happened.
func TestDoNotRetryMarksTheFailureAndKeepsTheCauseItsOrigin(t *testing.T) {
	t.Parallel()
	sdkCause := errs.Define(0x00_02_17_FE, "ORDER_UNDECODABLE", "the order does not decode", "private half")
	cases := []struct {
		cause      error
		name       string
		wantReason string
		wantPublic string
		wantCode   errs.Code
	}{
		{sdkCause, "an SDK cause", "ORDER_UNDECODABLE", "the order does not decode", 0x00_02_17_FE},
		{errors.New("unexpected end of JSON input"), "a stdlib cause", "NOT_RETRYABLE", //nolint:err113 // a foreign error is the case
			corequeue.NotRetryable.Public(), corequeue.CodeNotRetryable},
		{nil, "no cause", "NOT_RETRYABLE", corequeue.NotRetryable.Public(), corequeue.CodeNotRetryable},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			marked := corequeue.DoNotRetry(testCase.cause)
			if !errs.HasCode(marked, corequeue.CodeNotRetryable) {
				t.Fatalf("DoNotRetry(%v) does not carry CodeNotRetryable: %v", testCase.cause, marked)
			}
			if reason, _ := errs.ReasonOf(marked); reason != testCase.wantReason {
				t.Errorf("reason = %q, want %q", reason, testCase.wantReason)
			}
			if public, _ := errs.PublicOf(marked); public != testCase.wantPublic {
				t.Errorf("public = %q, want %q", public, testCase.wantPublic)
			}
			if code, _ := errs.CodeOf(marked); code != testCase.wantCode {
				t.Errorf("code = %v, want %v", code, testCase.wantCode)
			}
			if testCase.cause != nil && !errors.Is(marked, testCase.cause) {
				t.Errorf("errors.Is(DoNotRetry(cause), cause) = false; the cause must stay in the chain")
			}
		})
	}
	//: a failure nobody marked is not one — the engine would retry it.
	if errs.HasCode(sdkCause, corequeue.CodeNotRetryable) {
		t.Fatal("an unmarked cause carries CodeNotRetryable")
	}
	//: and the bare sentinel is its own mark.
	if !errs.HasCode(corequeue.NotRetryable, corequeue.CodeNotRetryable) {
		t.Fatal("NotRetryable does not carry its own code")
	}
}

// TestRetryAfterMarksTheFailureWithItsDelayAndKeepsTheCauseItsOrigin pins the
// handler half of a delayed retry (ADR 0183), as DoNotRetry's is pinned: the
// mark and its delay are what the consumer engine reads back, an SDK cause
// keeps its own reason, code and public words, and a cause with none of its
// own, or none at all, is recorded as RETRY_REQUESTED.
func TestRetryAfterMarksTheFailureWithItsDelayAndKeepsTheCauseItsOrigin(t *testing.T) {
	t.Parallel()
	sdkCause := errs.Define(0x00_02_17_FD, "DOWNSTREAM_THROTTLED", "the downstream asked to slow down", "private half")
	cases := []struct {
		cause      error
		name       string
		wantReason string
		wantCode   errs.Code
	}{
		{sdkCause, "an SDK cause", "DOWNSTREAM_THROTTLED", 0x00_02_17_FD},
		{errors.New("429 Too Many Requests"), "a stdlib cause", "RETRY_REQUESTED", corequeue.CodeRetryRequested}, //nolint:err113 // a foreign error is the case
		{nil, "no cause", "RETRY_REQUESTED", corequeue.CodeRetryRequested},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			marked := corequeue.RetryAfter(testCase.cause, 90*time.Second)
			if delay, ok := corequeue.RetryAfterOf(marked); !ok || delay != 90*time.Second {
				t.Fatalf("RetryAfterOf(RetryAfter(cause, 90s)) = (%v, %v), want (1m30s, true)", delay, ok)
			}
			if reason, _ := errs.ReasonOf(marked); reason != testCase.wantReason {
				t.Errorf("reason = %q, want %q", reason, testCase.wantReason)
			}
			if code, _ := errs.CodeOf(marked); code != testCase.wantCode {
				t.Errorf("code = %v, want %v", code, testCase.wantCode)
			}
			if testCase.cause != nil && !errors.Is(marked, testCase.cause) {
				t.Errorf("errors.Is(RetryAfter(cause), cause) = false; the cause must stay in the chain")
			}
		})
	}
	if code, _ := errs.CodeOf(corequeue.RetryAfter(nil, 0)); errs.ExitCodeOf(corequeue.RetryAfter(nil, 0)) != corequeue.RetryRequested.ExitCode() || code != corequeue.RetryRequested.Code() {
		t.Error("RetryAfter(nil) is not recorded as RetryRequested, its code and exit code")
	}
}

// TestRetryAfterReadsItsDelayBack pins the readings RetryAfterOf gives: no mark
// is no delay, a negative delay is now, one past MaxDeadlineOffset is held
// there, the outermost of two marks wins, and a mark wrapped further — by
// errs.Wrap or by DoNotRetry — still carries its delay.
func TestRetryAfterReadsItsDelayBack(t *testing.T) {
	t.Parallel()
	if _, ok := corequeue.RetryAfterOf(errors.New("plain")); ok { //nolint:err113 // a foreign error is the case
		t.Fatal("RetryAfterOf(an unmarked error) reported a mark")
	}
	if _, ok := corequeue.RetryAfterOf(nil); ok {
		t.Fatal("RetryAfterOf(nil) reported a mark")
	}
	cases := []struct {
		err  error
		name string
		want time.Duration
	}{
		{corequeue.RetryAfter(nil, -time.Minute), "a negative delay", 0},
		{corequeue.RetryAfter(nil, time.Duration(1<<62)), "past MaxDeadlineOffset", corequeue.MaxDeadlineOffset},
		{corequeue.RetryAfter(corequeue.RetryAfter(nil, time.Second), time.Hour), "two marks", time.Hour},
		{errs.Wrap(corequeue.RetryAfter(nil, time.Minute), errs.WrapParams{}, errs.String("step", "send")), "wrapped further", time.Minute},
		{corequeue.DoNotRetry(corequeue.RetryAfter(nil, time.Minute)), "under DoNotRetry", time.Minute},
	}
	for _, testCase := range cases {
		if got, ok := corequeue.RetryAfterOf(testCase.err); !ok || got != testCase.want {
			t.Errorf("%s: RetryAfterOf = (%v, %v), want (%v, true)", testCase.name, got, ok, testCase.want)
		}
	}
}

// TestTheQueueSiblingsKeepTheirMethodCounts pins the shapes ADR 0039 freezes
// once published: Broker at four methods, and each capability sibling at the
// count it shipped with. A method added to any of them breaks every downstream
// implementation at compile time; a new capability is a new sibling.
func TestTheQueueSiblingsKeepTheirMethodCounts(t *testing.T) {
	t.Parallel()
	cases := []struct {
		typ  reflect.Type
		want int
	}{
		{reflect.TypeFor[corequeue.Broker](), 4},
		{reflect.TypeFor[corequeue.DeadLetterReader](), 1},
		{reflect.TypeFor[corequeue.LeaseExtender](), 1},
		{reflect.TypeFor[corequeue.Waker](), 1},
		{reflect.TypeFor[corequeue.Rejecter](), 1},
		{reflect.TypeFor[corequeue.Releaser](), 1},
		{reflect.TypeFor[corequeue.DelayedNacker](), 1},
		{reflect.TypeFor[corequeue.DelayedPublisher](), 1},
		{reflect.TypeFor[corequeue.OncePublisher](), 1},
		{reflect.TypeFor[corequeue.DeadLetterManager](), 2},
		{reflect.TypeFor[corequeue.DeadLetterWriter](), 1},
		{reflect.TypeFor[corequeue.MessageReader](), 1},
		{reflect.TypeFor[corequeue.MessageWriter](), 1},
		{reflect.TypeFor[corequeue.MessageLister](), 1},
		{reflect.TypeFor[corequeue.Counter](), 1},
		{reflect.TypeFor[corequeue.Purger](), 1},
		{reflect.TypeFor[corequeue.DeadLetterPager](), 1},
		{reflect.TypeFor[corequeue.DeadLetterBulkManager](), 2},
		{reflect.TypeFor[corequeue.BatchPublisher](), 1},
		{reflect.TypeFor[corequeue.Acker](), 1},
		{reflect.TypeFor[corequeue.PriorityPublisher](), 1},
	}
	for _, testCase := range cases {
		if got := testCase.typ.NumMethod(); got != testCase.want {
			t.Errorf("%v has %d methods, want %d — a published port grows by siblings (ADR 0039)",
				testCase.typ, got, testCase.want)
		}
	}
}

// TestThePrioritiesAreAClosedSetAroundTheZero pins the levels ADR 0054's
// 2026-11-03 amendment closed: five, consecutive, the zero the normal one —
// the level every message written before priorities existed reads as.
func TestThePrioritiesAreAClosedSetAroundTheZero(t *testing.T) {
	t.Parallel()
	levels := []corequeue.Priority{
		corequeue.PriorityLowest, corequeue.PriorityLow, corequeue.PriorityNormal,
		corequeue.PriorityHigh, corequeue.PriorityHighest,
	}
	for index, level := range levels {
		if want := corequeue.Priority(index - 2); level != want {
			t.Errorf("level %d = %d, want %d", index, level, want)
		}
	}
	var zero corequeue.Priority
	if zero != corequeue.PriorityNormal {
		t.Fatalf("the zero Priority = %d, want PriorityNormal", zero)
	}
}
