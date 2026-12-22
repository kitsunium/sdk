package transition_test

import (
	"testing"

	coretr "github.com/kitsunium/sdk/internal/core/transition"

	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// TestTriggersSpellAndParseBack pins the closed set: five names, each parsed
// back to its trigger, and nothing else — the zero value has no name and an
// unknown name is refused.
func TestTriggersSpellAndParseBack(t *testing.T) {
	t.Parallel()
	want := map[coretr.Trigger]string{
		coretr.TriggerStart: "start", coretr.TriggerEvent: "event", coretr.TriggerDelay: "delay",
		coretr.TriggerDeadline: "deadline", coretr.TriggerGuard: "guard",
	}
	for trigger, name := range want {
		if trigger.String() != name {
			t.Errorf("%d.String() = %q; want %q", trigger, trigger.String(), name)
		}
		parsed, err := coretr.ParseTrigger(name)
		if err != nil || parsed != trigger {
			t.Errorf("ParseTrigger(%q) = %v, %v", name, parsed, err)
		}
	}
	if s := coretr.Trigger(0).String(); s != "" {
		t.Errorf("the zero trigger is named %q", s)
	}
	if s := coretr.Trigger(99).String(); s != "" {
		t.Errorf("a trigger outside the set is named %q", s)
	}
	for _, name := range []string{"", "Start", "timer", "create"} {
		if _, err := coretr.ParseTrigger(name); !errs.HasCode(err, coretr.CodeTriggerUnknown) {
			t.Errorf("ParseTrigger(%q) = %v; want TRIGGER_UNKNOWN", name, err)
		}
	}
}
