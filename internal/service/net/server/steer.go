package server

import (
	stdnet "net"
	"sync"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// classCode is class A-code: opt-in, what a loop group's rows call it.
const classCode string = "a-code"

// unixgramShardsRefusal refuses an explicit Shards above one on a Unix datagram
// socket: SO_REUSEPORT is an IP-socket option, and a count the socket cannot
// honour is refused rather than quietly one.
func unixgramShardsRefusal(shim *StreamGroup) error {
	//: no shard count above one was asked for.
	if !shim.kinds.has(corenet.OptionShards) || shim.limits.Shards <= 1 {
		//: nothing to refuse.
		return nil
	}
	//: every address of the group.
	for _, addr := range shim.addrs {
		//: a family with no SO_REUSEPORT.
		if !shardable(addr.Network) {
			//: refused by name.
			return errs.Wrap(corenet.PacketOptionUnsupported, errs.WrapParams{},
				errs.String("group", shim.name), errs.String("option", corenet.OptionShards.String()))
		}
	}
	//: every address can share its port.
	return nil
}

// steerProbe is what the datagram groups said of their reuseport program, the
// steering one or the bounding one (#1629): the first reason one could not
// attach, and how many did.
type steerProbe struct {
	// mu guards the fields.
	mu sync.Mutex
	// asked and on count the groups asked and those attached.
	asked, on int
	// why is the first failure's reason.
	why string
	// attached holds one socket of each reuseport group a program was attached
	// to, the one it was attached through: closing detaches it there (#1629).
	attached []stdnet.PacketConn
}

// probeSteer attaches the group's program to an address's sockets, unless the
// operator switched reuseport-cbpf off, and records how that went for the row.
// SteerCPU attaches the CPU's program, whatever else the group asked. Without
// it, a group of several shards of its own attaches the bounding program
// (#1629), so a socket of the same user that joins the port after the shards
// is never chosen: not with ShareAddress, whose sharing with another process
// is wanted, and whose program would starve that process's sockets; not off
// Linux, which has no such program; not with one socket, nothing to bound. A
// refused attach leaves the kernel's hash serving and the row absent.
func (s *Server) probeSteer(steer corenet.SteerValue, share bool, sockets []stdnet.PacketConn) {
	//: switched off by name: the kernel's hash, nothing attached.
	if s.operator.kernelDisabled(corenet.CapabilityReuseportCBPF) {
		return
	}
	attach := attachSteer
	//: no SteerCPU: the bound, where it applies.
	if steer != corenet.SteerCPU {
		//: shared on purpose, no program to attach, or one socket alone.
		if share || !boundHashAttaches || len(sockets) <= 1 {
			return
		}
		attach = attachBound
	}
	s.steer.mu.Lock()
	defer s.steer.mu.Unlock()
	s.steer.asked++
	err := attach(sockets)
	//: taken; one socket alone attached nothing.
	if err == nil {
		s.steer.on++
		if len(sockets) > 1 {
			s.steer.attached = append(s.steer.attached, sockets[0])
		}
		return
	}
	//: the first refusal explains the row.
	if s.steer.why == "" {
		s.steer.why = err.Error()
	}
}

// detachPrograms removes every program the groups attached, before their
// shards close (#1629): the program belongs to the kernel's reuseport group,
// which outlives the shards while another socket stays in it — a successor's
// under a progressive restart — and would keep answering an index among the
// closed shards to the sockets left. A program another member attached in
// place of ours is removed too: the kernel keeps one per group. Close and
// Shutdown both call it; the bound already does not hold once the first shard
// closes, so detaching first takes nothing from it.
func (s *Server) detachPrograms() {
	s.steer.mu.Lock()
	attached := s.steer.attached
	s.steer.attached = nil
	s.steer.mu.Unlock()
	//: one socket of each group that took a program, still open.
	for _, pc := range attached {
		detachProgram(pc)
	}
}

// steerCapability is the reuseport-cbpf row, or none while no group asked.
func (s *Server) steerCapability() []corenet.CapabilityValue {
	row := corenet.CapabilityValue{Name: corenet.CapabilityReuseportCBPF, Class: classCode}
	//: switched off: the row says so whatever groups exist.
	if s.operator.kernelDisabled(corenet.CapabilityReuseportCBPF) {
		_, row.Reason = s.operator.kernelSwitches()
		row.Status = statusDisabled
		//: disabled.
		return []corenet.CapabilityValue{row}
	}
	s.steer.mu.Lock()
	defer s.steer.mu.Unlock()
	switch {
	//: no group asked.
	case s.steer.asked == 0:
		//: no row.
		return nil
	//: attached.
	case s.steer.on > 0:
		row.Status = statusOn
	//: every group refused: the kernel's hash still spreads them.
	default:
		row.Status, row.Reason = statusAbsent, s.steer.why
	}
	//: the row.
	return []corenet.CapabilityValue{row}
}
