package health

import coreprobe "github.com/kitsunium/sdk/internal/core/probe"

// Check is the shared Check contract.
type Check = coreprobe.Check

// SelfCheck is the shared SelfCheck contract.
type SelfCheck = coreprobe.SelfCheck

// ReadinessCheckValue is the shared ReadinessCheckValue contract.
type ReadinessCheckValue = coreprobe.ReadinessCheckValue

// LivenessCheckValue is the shared LivenessCheckValue contract.
type LivenessCheckValue = coreprobe.LivenessCheckValue
