//go:build !linux

package server

import (
	stdnet "net"

	coreproc "github.com/kitsunium/sdk/internal/core/proc"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// attachSteer has no equivalent off Linux: SO_ATTACH_REUSEPORT_CBPF is
// Linux's, and the row then reads absent.
func attachSteer(sockets []stdnet.PacketConn) error {
	//: one socket or none: nothing to steer anywhere.
	if len(sockets) <= 1 {
		//: nothing to attach.
		return nil
	}
	//: the SDK's one answer for a mechanic the platform lacks.
	return errs.Wrap(coreproc.UnsupportedPlatform, errs.WrapParams{}, errs.String("option", "steer"))
}

// boundHashAttaches says the platform has no reuseport program to bound a
// sharded group with (#1629): a socket of the same user that joins the port
// after the shards takes its share there.
const boundHashAttaches bool = false

// attachBound has nothing to attach off Linux; probeSteer never calls it there.
func attachBound(sockets []stdnet.PacketConn) error {
	//: the same refusal attachSteer gives.
	return attachSteer(sockets)
}

// detachProgram has nothing to detach off Linux, where nothing is attached.
func detachProgram(stdnet.PacketConn) {}
