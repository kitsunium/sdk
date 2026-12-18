package net

// SteerValue names how a Steer group spreads its datagrams over its shards. The
// zero value, SteerHash, is a keyed hash of the source on Linux (#1629), the
// kernel's SO_REUSEPORT 4-tuple hash where no program is attached.
type SteerValue uint8

const (
	// SteerHash spreads a group's datagrams by their source address and port: on
	// Linux, a hash keyed at each attach that only ever names one of the group's
	// own shards (#1629); the kernel's 4-tuple hash wherever no program is attached.
	SteerHash SteerValue = iota
	// SteerCPU hands each datagram to shard cpu mod n, the softirq's CPU
	// (SO_ATTACH_REUSEPORT_CBPF, Linux 4.5).
	SteerCPU
)
