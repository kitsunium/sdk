package statemachine_test

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	coretr "github.com/kitsunium/sdk/internal/core/transition"

	corestm "github.com/kitsunium/sdk/internal/core/app/statemachine"
)

// TestARecordRoundTripsThroughJSON pins that a record survives the encoding a
// file journal would use — the trigger as its stable number.
func TestARecordRoundTripsThroughJSON(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 9, 26, 12, 0, 0, 0, time.UTC)
	rec := corestm.RecordValue[string]{Key: "o-1", State: "paid", Entered: at, History: []corestm.StepValue[string]{
		{Event: corestm.CreateEvent, To: "pending", Trigger: coretr.TriggerStart, Actor: "api", At: at.Add(-time.Hour)},
		{Event: "pay", From: "pending", To: "paid", Trigger: coretr.TriggerEvent, At: at},
	}}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	var back corestm.RecordValue[string]
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, rec) {
		t.Fatalf("round trip:\n%+v\nwant\n%+v", back, rec)
	}
}
