package probe

import (
	coreprobe "github.com/kitsunium/sdk/internal/core/probe"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// Register attaches readiness first, then liveness under the same name.
// A refusal stops registration. A readiness check already accepted by
// the registry stays registered if it refuses liveness.
func Register(registry coreprobe.Registry, name string, ready coreprobe.Check, live coreprobe.SelfCheck) error {
	//: no registry to register on.
	if registry == nil {
		//: refused by the registry's own sentinel.
		return errs.Wrap(coreprobe.InvalidCheck, errs.WrapParams{}, errs.String("check", name))
	}
	//: readiness first: it is the one an orchestrator routes on.
	if err := registry.AddReadiness(coreprobe.ReadinessCheckValue{Name: name, Check: ready}); err != nil {
		//: a duplicate, typically.
		return err
	}
	//: then liveness, process-local evidence only.
	return registry.AddLiveness(coreprobe.LivenessCheckValue{Name: name, Check: live})
}
