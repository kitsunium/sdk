# internal/service/probe

Use the two-method registry for readiness and liveness. Preserve readiness-first ordering and the local-only liveness callback.

Change exported declarations in [design/probe.yaml](../../../design/probe.yaml) and regenerate with the pinned kit. See ADR 0267.
