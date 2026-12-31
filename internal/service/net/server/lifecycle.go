package server

import (
	"context"
	"errors"
	stdnet "net"
	"slices"
	"time"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	kbackoff "github.com/kitsunium/sdk/internal/kernel/backoff"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// drainPollInterval is how often the drain re-checks the in-flight count.
const drainPollInterval time.Duration = 10 * time.Millisecond

// Start binds every group's listeners and begins accepting.
//
// It returns once every listener is bound, so a caller that gets a nil error
// knows the ports are open — which is what makes a test able to dial
// immediately, and a supervisor able to report readiness honestly.
// A context already cancelled prevents binding and allows a retry. After
// startup, use Shutdown to drain or Serve to follow cancellation.
func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	//: a second Start would bind a second set of listeners on the same ports.
	if corenet.Phase(s.phase.Load()) != corenet.PhaseNew {
		s.mu.Unlock()
		//: report rather than silently double-bind.
		return errs.Wrap(corenet.AlreadyStarted, errs.WrapParams{})
	}
	//: a declaration error is reported here rather than at the call that made
	//: it, so the declaration chain stays free of error checks.
	if s.declErr != nil {
		s.mu.Unlock()
		//: surface the first recorded declaration mistake.
		return s.declErr
	}
	bindCtx, abort := context.WithCancel(ctx)
	defer abort()
	done := make(chan struct{})
	s.startup = startupState{done: done, abort: abort}
	defer s.endStartup(done)
	//: the run context outlives the caller's ctx so cancelling the caller does
	//: not tear down handlers before the drain has had its budget.
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.runCtx = corenet.WithDrainSignal(runCtx, s.draining)
	s.stop = cancel
	s.phase.Store(uint32(corenet.PhaseStarting))
	groups := slices.Clone(s.groups)
	packetGroups := slices.Clone(s.packetGroups)
	s.mu.Unlock()
	//: a group's own declaration mistake — a second handler — is reported
	//: before anything is bound, in declaration order. Judged outside the
	//: lock: a loop middleware is the consumer's, and may stop the server.
	err := groupDeclErr(groups)
	//: a cancelled owner must not acquire even a numeric loopback address.
	if err == nil {
		err = ctx.Err()
	}
	//: no bind was attempted, so this instance may be started again.
	if err != nil {
		s.withdrawStart()
		//: the first group's recorded mistake, or the context's end.
		return err
	}
	//: only this goroutine opens sockets.
	return s.startListeners(bindCtx, groups, packetGroups)
}

// startListeners starts the declared groups and either publishes the complete
// result or closes what no stop has closed already.
func (s *Server) startListeners(bindCtx context.Context, groups []*StreamGroup, packetGroups []*PacketGroup) error {
	err := s.bindEverything(bindCtx, groups, packetGroups)
	//: everything is bound: serve, unless a stop came first.
	if err == nil {
		err = s.publish(bindCtx)
	}
	//: a failed bind must not leave earlier listeners open.
	if err != nil {
		s.closeNow()
	}
	//: every listener is bound, or startup has rolled back.
	return err
}

// groupDeclErr returns the first declaration error recorded on a group, or the
// first option a group cannot honour, in declaration order, or nil when every
// group was declared cleanly. It runs before anything is bound.
func groupDeclErr(groups []*StreamGroup) error {
	//: declaration order, so the error reported is reproducible.
	for _, group := range groups {
		//: the first group's refusal is the one reported.
		if err := group.startRefusal(); err != nil {
			//: refused before anything is bound.
			return err
		}
	}
	//: no group recorded a mistake.
	return nil
}

// startRefusal is one group's judgement at Start: its first declaration
// error, then the options that constrain its engine (ADR 0187), then the
// options a loop group cannot honour or Loop on a goroutine group (ADR 0186
// §D1). A group with no handler is left to bindAll, whose HandlerMissing wins
// over an option's refusal because it explains it.
func (g *StreamGroup) startRefusal() error {
	//: the group's first mistake explains the rest of it.
	if g.declErr != nil {
		//: the first one recorded is the one reported.
		return g.declErr
	}
	//: no handler: bindAll reports it.
	if g.loopHandler == nil && g.handler == nil {
		//: nothing judged here.
		return nil
	}
	//: the options that constrain the engine, against each other and the
	//: handler's type.
	if err := g.engineRefusal(); err != nil {
		//: refused by name.
		return err
	}
	//: an HTTP group says TLS or Plaintext (ADR 0187 §D7).
	if err := g.plaintextRefusal(); err != nil {
		//: refused by name.
		return err
	}
	//: a stream group, goroutine or loop, has no datagram replies to batch,
	//: whatever a loop handler claims to honour.
	if g.kinds.has(corenet.OptionBatchReplies) {
		//: refuse rather than ignore a configuration the group cannot apply.
		return errs.Wrap(corenet.LoopOptionUnsupported, errs.WrapParams{},
			errs.String("group", g.name), errs.String("option", corenet.OptionBatchReplies.String()))
	}
	//: ShareAddress where the platform or a Unix socket cannot share (#1330),
	//: on either engine.
	if err := shareRefusal(g, corenet.LoopOptionUnsupported); err != nil {
		//: refused by name.
		return err
	}
	//: nor is a stream's accept queue steered by this option (#857 is the
	//: loop's to build).
	if g.kinds.has(corenet.OptionSteer) {
		//: refuse rather than ignore a configuration the group cannot apply.
		return errs.Wrap(corenet.LoopOptionUnsupported, errs.WrapParams{},
			errs.String("group", g.name), errs.String("option", corenet.OptionSteer.String()))
	}
	//: a loop group judges every option it was given against the engine and
	//: its handler.
	if g.loopHandler != nil {
		//: the first option nobody honours, or none.
		return g.loopRefusal()
	}
	//: a goroutine group cannot apply the Loop option.
	if g.loopSet {
		//: refuse rather than ignore a configuration the group cannot apply.
		return errs.Wrap(corenet.LoopOptionUnsupported, errs.WrapParams{},
			errs.String("group", g.name), errs.String("option", "Loop"))
	}
	//: nor a loop middleware, which has no loop handler to wrap.
	if g.kinds.has(corenet.OptionLoopMiddleware) {
		//: refused rather than dropped (R6).
		return errs.Wrap(corenet.LoopOptionUnsupported, errs.WrapParams{},
			errs.String("group", g.name), errs.String("option", corenet.OptionLoopMiddleware.String()))
	}
	//: every option's value in range.
	if err := g.valueRefusal(); err != nil {
		//: refused by name.
		return err
	}
	//: the HTTP versions it serves, computed once (ADR 0195).
	return g.protocolsRefusal()
}

// bindEverything binds both natures, streams first so a mixed server's ports
// come up in declaration order.
func (s *Server) bindEverything(ctx context.Context, groups []*StreamGroup, packetGroups []*PacketGroup) error {
	//: streams first, then datagrams.
	if err := s.bindAll(ctx, groups); err != nil {
		//: abort before binding any datagram socket.
		return err
	}
	//: datagram groups bind the same way, minus the accept step.
	return s.bindPacketAll(ctx, packetGroups)
}

// bindPacketAll binds every datagram group, starting a read loop per socket.
func (s *Server) bindPacketAll(ctx context.Context, groups []*PacketGroup) error {
	//: bind in declaration order so a failure is reproducible.
	for _, group := range groups {
		//: a group with no handler would read datagrams and drop them.
		if group.handler == nil && group.loopHandler == nil {
			//: refuse rather than discard traffic silently.
			return errs.Wrap(corenet.HandlerMissing, errs.WrapParams{},
				errs.String("group", group.name))
		}
		//: a group with no address and no socket to adopt is almost always a
		//: wiring mistake.
		if len(group.addrs) == 0 && len(group.adopt) == 0 {
			//: refuse rather than start a group that listens nowhere.
			return errs.Wrap(corenet.InvalidAddress, errs.WrapParams{},
				errs.String("group", group.name), errs.String("why", "no listen address"))
		}
		//: a loop handler's own refusals, before anything is bound (#852).
		if err := packetLoopRefusal(group); err != nil {
			//: refused by name.
			return err
		}
		//: propagate the first bind failure.
		if err := s.bindPacketGroup(ctx, group); err != nil {
			//: abort startup; Start unwinds whatever is already bound.
			return err
		}
	}
	//: every datagram group is bound.
	return nil
}

// bindPacketGroup binds one datagram group and starts its read loops.
//
// Goroutine lifecycle: it starts exactly one readLoop per address. Each is
// owned by the Server, holds an inFlight token released on exit, and terminates
// when Close or Shutdown closes its socket.
func (s *Server) bindPacketGroup(ctx context.Context, group *PacketGroup) error {
	var handler corenet.PacketHandler
	//: a PacketHandler; a loop group's lanes start once all are bound.
	if group.loopHandler == nil {
		handler = group.resolved()
	}
	group.lanes = nil
	//: inherited sockets are taken over before any address is bound.
	if err := s.adoptPacketSockets(group, handler); err != nil {
		//: an activation mismatch aborts startup.
		return err
	}
	//: one socket and one read goroutine per shard of each address.
	for _, addr := range group.addrs {
		//: every shard of this address, the steering program last.
		if err := s.bindPacketShards(ctx, group, addr, handler); err != nil {
			//: abort startup; Start unwinds whatever is already bound.
			return err
		}
	}
	//: a loop group's lanes, their count known.
	if group.loopHandler != nil {
		//: every lane, or the stop that came first.
		return s.startPacketLanes(group)
	}
	//: every address in the group is bound.
	return nil
}

// bindPacketShards binds one datagram address: count sockets sharing it through
// SO_REUSEPORT (#977), one read loop each, the first row in State carrying the
// count, and last the steering program, once every socket is bound. A group
// without Shards keeps one socket and no SO_REUSEPORT.
//
// Goroutine lifecycle: it starts exactly one readLoop per shard, each owned by
// the Server and holding an inFlight token until Close or Shutdown closes its
// socket, exactly as a single bound socket's does.
func (s *Server) bindPacketShards(ctx context.Context, group *PacketGroup, addr corenet.AddressValue, handler corenet.PacketHandler) error {
	count, shardDegraded, shardReason := 1, false, ""
	//: only a group that asked for shards gets them.
	if group.kinds.has(corenet.OptionShards) {
		count, shardDegraded, shardReason = resolveShards(group.limits.Shards, addr.Network)
	}
	share := group.kinds.has(corenet.OptionShareAddress)
	spec := socketSpec{reuse: reuseOf(count, share), receiveBuffer: group.limits.ReceiveBuffer, sendBuffer: group.limits.SendBuffer}
	//: an address another process holds is refused before the shards could
	//: join it (#1330).
	if err := s.probeUnshared(ctx, addr, count, share, false); err != nil {
		//: Start unwinds whatever is already bound.
		return err
	}
	degraded, reason := batchDegradation(group.limits)
	degraded = degraded || shardDegraded
	reason = joinReason(reason, shardReason)
	bindAddr := addr
	sockets := make([]stdnet.PacketConn, 0, count)
	row := corenet.ListenerStateValue{Group: group.name, Network: addr.Network, Shards: count, Degraded: degraded, DegradedReason: reason}
	//: the shards, the first naming the port the others join.
	for i := range count {
		err := s.opens(func() error {
			pc, rep, err := listenShard(ctx, bindAddr, spec, i == 0)
			//: a shard that will not bind aborts startup rather than serving a
			//: quietly smaller set than the operator asked for.
			if err != nil {
				//: surface the address that could not be bound.
				return err
			}
			sockets = append(sockets, pc)
			//: only the first shard is reported, carrying the real count — N rows
			//: for one address would read as N separate addresses, as for a stream.
			if i == 0 {
				row.Address, row.BindWait = pc.LocalAddr().String(), corenet.DurationValue(rep.wait)
				row.Exclusive, row.Shared = rep.traits.has(traitExclusive), rep.traits.has(traitShared)
				row.ReceiveBuffer, row.SendBuffer = rep.receiveBuffer, rep.sendBuffer
				bindAddr = pinPort(addr, pc)
				//: with its row.
				return s.registerPacket(s.newBoundPacket(group, addr, pc), group, handler, row)
			}
			//: with no row of its own.
			return s.registerPacket(s.newBoundPacket(group, addr, pc), group, handler)
		})
		//: the bind failed, or a stop came first.
		if err != nil {
			//: Start unwinds whatever is already bound.
			return err
		}
	}
	s.probeSteer(group.steer, sockets)
	//: every shard of this address is reading.
	return nil
}

// registerPacket hands an open datagram socket over to the server, its row of
// State and its read loop with it, or closes it when a stop came first.
func (s *Server) registerPacket(bound *boundPacketConn, group *PacketGroup, handler corenet.PacketHandler, rows ...corenet.ListenerStateValue) error {
	registered := s.register(func() {
		s.packetConns = append(s.packetConns, bound)
		s.states = append(s.states, rows...)
		s.startReader(bound, group, handler)
	})
	//: the stop has closed the others; this one is still ours.
	if !registered {
		swallowErr(bound.Close())
		//: Start unwinds.
		return context.Canceled
	}
	//: reading, or gathered as a lane.
	return nil
}

// probeUnshared refuses an address another process holds, before the shards
// could join it (mustProbe, probeAddress): AddressInUse, naming it.
func (s *Server) probeUnshared(ctx context.Context, addr corenet.AddressValue, count int, share, stream bool) error {
	//: a lookup and a socket of its own: a stop waits for them.
	return s.opens(func() error {
		//: nothing to probe.
		if !mustProbe(ctx, addr, count, share) {
			//: the bind itself refuses.
			return nil
		}
		//: free, or refused by name.
		return probeAddress(ctx, addr, stream)
	})
}

// listenShard binds one shard of a datagram address. The first shard of an
// address asked as port 0 asks the kernel for its port without SO_REUSEPORT
// and is given the option once bound (#1585): Linux's draw, udp_lib_get_port,
// skips only the ports whose holders the new socket cannot share
// (udp_lib_lport_inuse, net/ipv4/udp.c), so a socket drawing with
// SO_REUSEPORT set may be given a port a reuseport socket of the same user
// holds, and join its group (udp_reuseport_add_sock) — another program's
// socket would then read part of the group's datagrams. Drawn without the
// option, the port is one nobody holds at the instant of the draw; set
// afterwards, the option admits the shards that follow, the group created
// when the second joins (reuseport_add_sock, net/core/sock_reuseport.c).
func listenShard(ctx context.Context, addr corenet.AddressValue, spec socketSpec, first bool) (stdnet.PacketConn, bindReport, error) {
	//: a shard joining a port, a named port, or one socket alone: as asked.
	if !first || spec.reuse == reuseNone || !reuseportDrawJoins {
		//: the bind as the spec says.
		return listenPacket(ctx, addr, spec)
	}
	//: a network the engine does not serve: listenPacket refuses it by name,
	//: UnsupportedNetwork as before the draw's guards, where portZero's lookup
	//: would fail on it and be refused as a failed bind.
	if _, served := packetNetworks[addr.Network]; !served {
		//: the one refusal an unserved family has always had.
		return listenPacket(ctx, addr, spec)
	}
	//: a context already done: portZero's lookup may answer with the context's
	//: error while the bind's own lookup, a few instructions later, still
	//: succeeds and reads the port as 0 (two selects tossed at random,
	//: doBlockingWithCtx under cgo); the draw would then be made with
	//: SO_REUSEPORT set (#1585). Refused here, nothing drawn, nothing bound.
	if cerr := ctx.Err(); cerr != nil {
		//: the context's error, naming the address.
		return nil, bindReport{}, bindRefusal(addr, cerr)
	}
	zero, zerr := portZero(ctx, addr)
	//: the lookup failed, so whether this is a draw is unknown: the context
	//: ended between this lookup and the bind's, which may still read port 0.
	//: Bound as the spec says, the draw would carry SO_REUSEPORT (#1585).
	if zerr != nil {
		//: the lookup's error, naming the address; nothing bound.
		return nil, bindReport{}, bindRefusal(addr, zerr)
	}
	//: a named port, or an address the bind refuses itself.
	if !zero {
		//: the bind as the spec says.
		return listenPacket(ctx, addr, spec)
	}
	alone := spec
	alone.reuse = reuseNone
	pc, rep, err := listenPacket(ctx, addr, alone)
	//: the draw itself was refused.
	if err != nil {
		//: already naming the address.
		return nil, rep, err
	}
	//: the option the other shards join through, on the drawn port.
	if err := reuseAfterBind(pc); err != nil {
		swallowErr(pc.Close())
		//: the shards could not join it.
		return nil, rep, bindRefusal(addr, err)
	}
	rep.traits |= traitIf(spec.reuse == reuseShared, traitShared)
	//: bound alone on a fresh port, open to the shards.
	return pc, rep, nil
}

// portZero reports whether addr asks the kernel to draw its port, and the
// error of the port's lookup when it failed: the answer is then unknown. An
// address SplitHostPort refuses is no draw and no error, the bind refuses it.
func portZero(ctx context.Context, addr corenet.AddressValue) (bool, error) {
	_, port, err := stdnet.SplitHostPort(addr.Addr)
	//: an address the bind will refuse itself.
	if err != nil {
		//: not a draw, not a failed lookup.
		return false, nil
	}
	//: port 0, a named port, or the lookup's failure.
	return drawnPort(ctx, addr.Network, port)
}

// lookupPort is the resolver call drawnPort and the bind share, a variable so
// a test can make the lookup fail while the context is alive.
var lookupPort = stdnet.DefaultResolver.LookupPort

// drawnPort reports whether the bind reads port as port 0, the kernel's draw
// (#1585). It asks the resolver the bind asks, the standard library's
// DefaultResolver.LookupPort (internetAddrList, net/ipsock.go), so the answer
// is the bind's by construction. A port of digits after at most one sign is
// read by parsePort (net/port.go) with no resolver, no file and no network:
// "0", "", "00", "+0", "-0" and a lone sign are 0. Any other string is looked
// up: the Go resolver reads it as a service name, cgo's getaddrinfo with
// glibc's strtoul, which skips leading blanks and is cut to 16 bits (" 0",
// "\t00" and " 65536" draw there) — a lookup the bind would make itself. A
// port the lookup refuses is no draw, and its error is returned: a caller that
// binds must not bind on a lookup that failed, since the bind's own lookup may
// still succeed (a context ending between the two) and read port 0.
func drawnPort(ctx context.Context, network, port string) (bool, error) {
	n, err := lookupPort(ctx, network, port)
	//: the lookup failed: the answer is unknown.
	if err != nil {
		//: not a draw, and why.
		return false, err
	}
	//: the bind's port 0, nothing else.
	return n == 0, nil
}

// pinPort returns addr with the port pc bound, so the other shards of an address
// asked as ":0" join it instead of drawing their own.
func pinPort(addr corenet.AddressValue, pc stdnet.PacketConn) corenet.AddressValue {
	//: the datagram socket's port.
	return withBoundPort(addr, pc.LocalAddr())
}

// adoptPacketSockets takes over the group's inherited datagram sockets.
//
// Goroutine lifecycle: one readLoop per adopted socket, owned by the Server
// exactly as a bound one is.
func (s *Server) adoptPacketSockets(group *PacketGroup, handler corenet.PacketHandler) error {
	//: each name may publish several descriptors.
	for _, name := range group.adopt {
		//: an activation mismatch, or a stop, ends startup.
		if err := s.opens(func() error { return s.adoptPacketName(group, handler, name) }); err != nil {
			//: the error already names the socket.
			return err
		}
	}
	//: every named socket was taken over.
	return nil
}

// adoptPacketName takes over the datagram sockets published under name.
func (s *Server) adoptPacketName(group *PacketGroup, handler corenet.PacketHandler, name string) error {
	conns, err := s.adoptPacket(name)
	//: an activation mismatch aborts startup rather than binding instead.
	if err != nil {
		//: the error already names the socket.
		return err
	}
	degraded, reason := batchDegradation(group.limits)
	//: one read goroutine per adopted descriptor.
	for i, pc := range conns {
		addr := corenet.AddressValue{Network: pc.LocalAddr().Network(), Addr: pc.LocalAddr().String()}
		//: the group's buffers, which no bind set on this socket.
		rcvbuf, sndbuf, why := adoptedBuffers(packetSocket(pc), bufferSpec(group.limits))
		err := s.registerPacket(s.newBoundPacket(group, addr, pc), group, handler, corenet.ListenerStateValue{
			Group:          group.name,
			Address:        pc.LocalAddr().String(),
			Network:        addr.Network,
			Shards:         1,
			Adopted:        true,
			Exclusive:      exclusiveOf(packetSocket(pc)),
			Degraded:       degraded || why != "",
			DegradedReason: joinReason(reason, why),
			ReceiveBuffer:  rcvbuf,
			SendBuffer:     sndbuf,
		})
		//: a stop came first: the sockets not handed over yet are ours.
		if err != nil {
			closePacketConns(conns[i+1:])
			//: Start unwinds.
			return err
		}
	}
	//: every descriptor of the name is read.
	return nil
}

// batchDegradation reports whether batched reading was asked for and is
// unavailable, and why. A silent fallback is indistinguishable from a working
// one, so it is surfaced through State rather than logged once at startup.
func batchDegradation(limits corenet.LimitsValue) (degraded bool, reason string) {
	//: only a group that actually asked for batching is degraded by its absence.
	if batchAvailable() || batchSize(limits) <= 1 {
		//: got what it asked for, so there is nothing to report.
		return false, ""
	}
	//: name the fallback in plain words for whoever reads State.
	return true, "batched datagram read unavailable on this platform; reading one per syscall"
}

// bindAll binds every group, starting an accept loop per listener.
func (s *Server) bindAll(ctx context.Context, groups []*StreamGroup) error {
	//: bind in declaration order so a failure is reproducible.
	for _, group := range groups {
		//: a group with no handler would accept connections and drop them.
		if group.handler == nil && group.loopHandler == nil {
			//: refuse rather than accept connections and drop them.
			return errs.Wrap(corenet.HandlerMissing, errs.WrapParams{},
				errs.String("group", group.name))
		}
		//: a group with neither an address nor an inherited socket is almost
		//: always a wiring mistake.
		if len(group.addrs) == 0 && len(group.adopt) == 0 {
			//: refuse rather than start a server that listens nowhere.
			return errs.Wrap(corenet.InvalidAddress, errs.WrapParams{},
				errs.String("group", group.name), errs.String("why", "no listen address"))
		}
		//: propagate the first bind failure.
		if err := s.bindGroup(ctx, group); err != nil {
			//: abort startup; Start unwinds whatever is already bound.
			return err
		}
	}
	//: every group is bound.
	return nil
}

// bindGroup binds one group's addresses and starts their accept loops.
func (s *Server) bindGroup(ctx context.Context, group *StreamGroup) error {
	//: a loop group binds the same way and serves on its own engine.
	if group.loopHandler != nil {
		//: no accept loop, no goroutine per connection on a native backend.
		return s.bindLoopGroup(ctx, group)
	}
	group.hsLog = s.handshakeLog(group)
	handler := group.resolved()
	//: net/http's own log goes to the server's logger, not to stderr.
	if group.httpAdapter != nil {
		group.httpAdapter.errorLog = s.errorLog(group.name)
	}
	//: built once per group, so the ceiling is shared by every shard and
	//: every address the group listens on — one budget, not one per socket.
	group.limiter = newConnLimiter(group.limits)
	//: inherited sockets are taken over before any address is bound, so an
	//: activation mismatch fails startup rather than half-binding.
	if err := s.adoptStreamSockets(group, handler); err != nil {
		//: an activation mismatch aborts startup.
		return err
	}
	//: one shard set per address, each shard with its own accept goroutine.
	for _, addr := range group.addrs {
		//: propagate the first bind failure with the address that caused it.
		if err := s.bindShards(ctx, group, addr, handler); err != nil {
			//: abort startup; Start unwinds whatever is already bound.
			return err
		}
	}
	//: every address in the group is bound.
	return nil
}

// adoptStreamSockets takes over the group's inherited stream listeners.
//
// Goroutine lifecycle: one acceptLoop per adopted listener, owned by the Server
// exactly as a bound one is — adoption changes where the socket came from, not
// how it is served.
func (s *Server) adoptStreamSockets(group *StreamGroup, handler corenet.ConnHandler) error {
	//: each name may publish several descriptors.
	for _, name := range group.adopt {
		//: an activation mismatch, or a stop, ends startup.
		if err := s.opens(func() error { return s.adoptStreamName(group, handler, name) }); err != nil {
			//: the error already names the socket.
			return err
		}
	}
	//: every named socket was taken over.
	return nil
}

// adoptStreamName takes over the stream listeners published under name.
func (s *Server) adoptStreamName(group *StreamGroup, handler corenet.ConnHandler, name string) error {
	listeners, err := s.adoptStream(name)
	//: an activation mismatch aborts startup; binding instead would lose
	//: the very property socket activation exists to provide.
	if err != nil {
		//: the error already names the socket.
		return err
	}
	//: one accept goroutine per adopted descriptor.
	for i, raw := range listeners {
		//: an inherited socket gets exactly the layers a bound one does —
		//: counted by the ceiling, hijacked connections included, and
		//: served over TLS when the group carries an identity.
		ln := layered(raw, group.serverTLS(), group.tracksCloses(), group.proxyPolicy)
		addr := corenet.AddressValue{Network: ln.Addr().Network(), Addr: ln.Addr().String()}
		//: the group's buffers, which no bind set on this socket.
		rcvbuf, sndbuf, why := adoptedBuffers(listenerSocket(raw), bufferSpec(group.limits))
		err := s.registerStream(&boundListener{group: group.name, addr: addr, ln: ln}, group, handler, corenet.ListenerStateValue{
			Group:   group.name,
			Address: ln.Addr().String(),
			Network: addr.Network,
			Shards:  1,
			Adopted: true,
			H2C:     group.servesH2C(),
			HTTP2:   group.http2Bounds(),
			//: read from the raw socket: TLS hides its descriptor.
			Exclusive:      exclusiveOf(listenerSocket(raw)),
			MultipathTCP:   multipathOf(listenerSocket(raw)),
			Degraded:       why != "",
			DegradedReason: why,
			MaxBodyBytes:   group.reportedBodyBound(),
			ReceiveBuffer:  rcvbuf,
			SendBuffer:     sndbuf,
		})
		//: a stop came first: the listeners not handed over yet are ours.
		if err != nil {
			closeListeners(listeners[i+1:])
			//: Start unwinds.
			return err
		}
	}
	//: every descriptor of the name is accepting.
	return nil
}

// registerStream hands an open listener over to the server, its row of State
// and its accept loop with it, or closes it when a stop came first.
func (s *Server) registerStream(bound *boundListener, group *StreamGroup, handler corenet.ConnHandler, rows ...corenet.ListenerStateValue) error {
	registered := s.register(func() {
		s.listeners = append(s.listeners, bound)
		s.states = append(s.states, rows...)
		s.startAcceptor(bound, group, handler)
	})
	//: the stop has closed the others; this one is still ours.
	if !registered {
		swallowErr(bound.Close())
		//: Start unwinds.
		return context.Canceled
	}
	//: accepting.
	return nil
}

// bindShards opens one address's listeners and starts an accept loop per shard.
//
// Several listeners on one address is the whole point of SO_REUSEPORT: the
// kernel load-balances incoming connections across them, so N accept loops
// never contend on a single accept queue. Where the option is unavailable the
// count collapses to one and State reports why.
//
// Goroutine lifecycle: it starts exactly one acceptLoop per shard. Each is
// owned by the Server, holds an inFlight token released on exit, and terminates
// when Close or Shutdown closes its listener — the only signal that reliably
// interrupts a blocking Accept.
func (s *Server) bindShards(ctx context.Context, group *StreamGroup, addr corenet.AddressValue, handler corenet.ConnHandler) error {
	count, degraded, reason := resolveShards(group.limits.Shards, addr.Network)
	share := group.kinds.has(corenet.OptionShareAddress)
	//: an address another process holds is refused before the shards could
	//: join it (#1330).
	if err := s.probeUnshared(ctx, addr, count, share, true); err != nil {
		//: Start unwinds whatever is already bound.
		return err
	}
	target := addr
	row := corenet.ListenerStateValue{
		Group: group.name, Network: addr.Network, Shards: count,
		H2C: group.servesH2C(), HTTP2: group.http2Bounds(), MaxBodyBytes: group.reportedBodyBound(),
	}
	//: every shard binds the same address — the first's port for an address
	//: asked as host:0 (#1331) —; the kernel spreads accepts across them.
	for i := range count {
		err := s.opens(func() error {
			ln, rep, err := listen(ctx, target, group.serverTLS(), socketSpec{
				reuse: reuseOf(count, share), trackCloses: group.tracksCloses(), attempts: s.rebindAttempts(target), backlog: group.limits.Backlog,
				receiveBuffer: group.limits.ReceiveBuffer, sendBuffer: group.limits.SendBuffer, proxy: group.proxyPolicy,
				keepAlive: s.keepAliveOf(group), userTimeout: s.userTimeoutOf(group),
			})
			//: a shard that will not bind aborts startup rather than serving a
			//: quietly smaller set than the operator asked for.
			if err != nil {
				//: surface the address that could not be bound.
				return err
			}
			bound := &boundListener{group: group.name, addr: addr, ln: ln, sized: rep.sized}
			//: only the first shard is reported, carrying the real shard count — N
			//: rows for one address would read as N separate addresses.
			if i == 0 {
				row.Address, row.BindWait = ln.Addr().String(), corenet.DurationValue(rep.wait)
				row.Exclusive, row.Shared = rep.traits.has(traitExclusive), rep.traits.has(traitShared)
				row.Degraded, row.DegradedReason = degraded || rep.backlogReason != "", joinReason(reason, rep.backlogReason)
				row.Backlog, row.ReceiveBuffer, row.SendBuffer = rep.backlog, rep.receiveBuffer, rep.sendBuffer
				row.MultipathTCP = rep.traits.has(traitMultipath)
				target = pinnedAddr(addr, ln)
				//: with its row.
				return s.registerStream(bound, group, handler, row)
			}
			//: with no row of its own.
			return s.registerStream(bound, group, handler)
		})
		//: the bind failed, or a stop came first.
		if err != nil {
			//: Start unwinds whatever is already bound.
			return err
		}
	}
	//: every shard for this address is accepting.
	return nil
}

// acceptDelay returns the wait after the failures-th consecutive failed Accept:
// 5 ms, doubling, held at 1 s — the curve net/http's Serve uses, drawn from the
// SDK's one published backoff (ADR 0103).
func acceptDelay(failures int) time.Duration {
	//: base, ceiling and growth as net/http has them; no jitter.
	return kbackoff.Value{BaseDelay: 5 * time.Millisecond, MaxDelay: time.Second, Multiplier: 2}.Delay(failures)
}

// startAcceptor registers the listener's accept loop before it can create
// work. The caller holds s.mu, in the section that registers the listener.
//
// Goroutine lifecycle: one per stream listener until its accept loop exits.
// The completion signal belongs to the server's bounded drain.
func (s *Server) startAcceptor(bound *boundListener, group *StreamGroup, handler corenet.ConnHandler) {
	done := make(chan struct{})
	s.trackReader(done)
	s.inFlight.Add(1)
	go func() {
		defer close(done)
		s.acceptLoop(bound, group, handler)
	}()
}

// acceptLoop accepts connections until its listener is closed.
//
// An Accept that fails for any reason but the listener closing — the process
// out of descriptors, typically, with a connection still queued — is retried
// after a backoff on the engine's clock, never at once: retrying at once spins
// a core for as long as the condition lasts, one per listener. The backoff
// starts over at the next accepted connection, and a listener closed during
// one ends the loop without waiting it out (ADR 0130).
//
// Goroutine lifecycle: one per listener, started by bindGroup and owned by the
// Server. It exits when Close or Shutdown closes the listener; its inFlight
// token is released on exit. It starts one serve goroutine per accepted
// connection, each of which takes its own token.
func (s *Server) acceptLoop(bound *boundListener, group *StreamGroup, handler corenet.ConnHandler) {
	defer s.inFlight.Done()
	failures := 0
	//: accept until the listener is closed beneath us.
	for {
		raw, err := bound.ln.Accept()
		//: a closed listener ends the loop; anything else waits, then retries,
		//: because one failed accept must not stop the server — nor spin it.
		if err != nil {
			//: the listener was closed by Close or Shutdown.
			if errors.Is(err, stdnet.ErrClosed) {
				//: Close or Shutdown ended this loop deliberately.
				return
			}
			failures++
			s.acceptBackoffs.Add(1)
			//: closed while waiting: stop now, not at the end of the wait.
			if !s.backOff(bound, acceptDelay(failures)) {
				return
			}
			continue
		}
		failures = 0
		var release func()
		//: a proxied group admits after its header names the client, on the
		//: connection's own goroutine (admitProxied).
		if group.admission != nil && group.proxyPolicy == nil {
			ok := false
			//: refused before any TLS byte is read (ADR 0174).
			if release, ok = group.admission.Admit(raw.RemoteAddr()); !ok {
				swallowErr(raw.Close())
				continue
			}
		}
		s.total.Add(1)
		s.active.Add(1)
		group.conns.active.Add(1)
		s.inFlight.Add(1)
		go s.serve(raw, group, handler, release)
	}
}

// backOff waits delay on the engine's clock, or until the listener closes; it
// reports whether the loop should accept again.
func (s *Server) backOff(bound *boundListener, delay time.Duration) bool {
	timer := s.clk.NewTimer(delay)
	defer timer.Stop()
	//: whichever comes first: the wait's end, or the listener closing.
	select {
	//: waited out: accept again.
	case <-timer.C():
		return true
	//: Close or Shutdown closed the listener during the wait.
	case <-bound.closedSignal():
		return false
	}
}

// serve runs the handler for one connection.
//
// Goroutine lifecycle: one per accepted connection, started by acceptLoop and
// owned by the Server. It always closes the connection, releases its pooled
// state and its inFlight token, so a handler that returns early or panics
// cannot leak either.
func (s *Server) serve(raw stdnet.Conn, group *StreamGroup, handler corenet.ConnHandler, release func()) {
	defer s.inFlight.Done()
	defer s.active.Add(-1)
	defer group.conns.active.Add(-1)
	c := s.acquire(raw, group)
	defer s.release(c)
	//: a proxied group's header is read first, before a TLS byte: its socket
	//: is registered already, so a drain's expiry can sever a stalled balancer.
	if group.proxyPolicy != nil {
		var ok bool
		//: a refused header ends the connection here, closed at once.
		if release, ok = s.admitProxied(raw, group); !ok {
			c.refused = true
			return
		}
	}
	s.serveAdmitted(c, group, handler, release)
}

// serveAdmitted runs the handler for one connection already admitted.
func (s *Server) serveAdmitted(c *conn, group *StreamGroup, handler corenet.ConnHandler, release func()) {
	ctx := s.runCtx
	//: a connection under admission gives its slot back when its handshake
	//: completes, or at the latest when it ends.
	if release != nil {
		defer release()
		ctx = context.WithValue(ctx, admissionReleaseKey{}, release)
	}
	//: a panicking handler closes its own connection and nothing more; one
	//: malformed peer must never be able to take the process down.
	defer recoverHandler()
	//: the handler's error ends this connection and nothing else. It is
	//: deliberately not propagated: there is nobody above a connection
	//: goroutine to return it to, and one peer's failure is not the server's.
	//: A ceiling rejection lands here too, and closes the connection the same
	//: way — which is the intended answer to "we are full".
	err := s.admit(ctx, group.limiter, &group.conns.admitted, c.handed(), handler)
	//: the ceiling turned this connection away: the group's count says so.
	if c.refused {
		group.conns.rejected.Add(1)
	}
	swallowErr(err)
}

// recoverHandler swallows a handler panic so it cannot unwind past the
// connection that caused it.
func recoverHandler() {
	//: a nil recover means the handler returned normally; a non-nil one has
	//: already been contained by the time this returns.
	recover()
}

// Serve starts the server and blocks until ctx is cancelled, then drains.
//
// It is the one-call entry point: a caller that has nothing else to do on the
// main goroutine writes Serve and gets startup, blocking and graceful shutdown
// without assembling them. It also returns, after the same drain, once every
// ring of a loop group has been drained by its watchdog: LoopGroupStalled,
// naming the group (ADR 0188).
func (s *Server) Serve(ctx context.Context) error {
	//: a failed start has already released whatever it bound.
	if err := s.Start(ctx); err != nil {
		//: a failed start already released whatever it bound.
		return err
	}
	var stalled bool
	//: the caller's end, or a loop group that accepts nothing any more (R1).
	select {
	//: the caller is done.
	case <-ctx.Done():
	//: every ring of a loop group drained: no restart in process.
	case <-s.stall.stalled:
		stalled = true
	}
	//: the drain budget is independent of the cancelled ctx, or shutdown would
	//: have no time left to run at the very moment it is needed; the grace
	//: comes on top of it, so a grace never eats the drain.
	drainCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), max(s.drainGrace, 0)+s.drainTimeout)
	defer cancel()
	err := s.Shutdown(drainCtx)
	//: the caller's end: whether the drain completed.
	if !stalled {
		//: drained, or the overrun.
		return err
	}
	group, _ := s.stalledGroup()
	//: a drain that overran is said beside the stall, never instead of it.
	if err != nil {
		//: the stall, and the drain's overrun.
		return errs.Wrap(corenet.LoopGroupStalled, errs.WrapParams{},
			errs.String("group", group), errs.String("drain", err.Error()))
	}
	//: the stall, which a restart with the same environment repeats.
	return stallError(group)
}

// Shutdown drains the server, severing what remains once ctx expires.
//
// Readiness turns false first, and the server keeps accepting and serving
// for the grace WithDrainGrace sets, so whoever routes on readiness stops
// sending before anything closes; a server already stopped waits no grace.
// Then the listeners close — a loop group takes its listen queue first, to
// the end unless arrivals outpace it or descriptors run out with no
// connection left to close, where it owns the listener: not on the portable
// backend outside Unix, as on Windows, nor behind TLS —, and each connection
// finishes its work. ctx bounds the grace and the drain together.
//
// While Start is still running there is nothing to drain: Shutdown closes
// what Start has opened, severs any connection already accepted, and returns
// nil without waiting for a startup callback, or DrainTimeout when ctx has
// ended and Start has not returned. Start then returns an error.
func (s *Server) Shutdown(ctx context.Context) error {
	phase, starting := s.interruptStart(false)
	//: nothing was ever started.
	if phase == corenet.PhaseNew {
		//: no-op, so the server can still be started.
		return nil
	}
	//: a startup has nothing to drain: closed here, never by waiting for Start,
	//: which may be running the callback that called this.
	if starting.done != nil {
		//: closed, or the budget's end with Start still running.
		return s.stopStartup(ctx, starting)
	}
	//: a server already stopped serves nothing: a second Shutdown owes no
	//: grace to whoever routes on its readiness.
	stopped := phase == corenet.PhaseStopped
	s.phase.Store(uint32(corenet.PhaseDraining))
	//: a drain stops every ring on purpose: no stall is watched from here.
	s.stopStallWatch()
	//: readiness is false from here on; whoever routes on it gets the grace
	//: to stop sending while every listener still accepts and serves, a queue
	//: a Backlog sized widened for the peers already on their way (#978).
	if !stopped {
		s.widenBacklogs()
		s.waitGrace(ctx)
	}
	//: raw handlers may finish from here, while the run context stays live.
	s.drainOnce.Do(func() {
		//: a server built by New always carries a signal.
		if s.draining != nil {
			close(s.draining)
		}
	})
	//: closing the stream listeners is what ends the accept loops; first, so
	//: the datagram handover below never keeps them accepting.
	s.closeStreamListeners()
	//: a datagram socket that coalesced is handed over, within its own short
	//: budget, before it is closed.
	s.handoverPackets(ctx)
	//: closing a datagram socket is what ends its read loop.
	s.closeListeners()
	//: loop groups drain on their own threads within the same budget.
	loopErr := s.shutdownLoops(ctx)
	//: stop any embedded http.Server first, so its keep-alive connections are
	//: released instead of holding the drain open to its full budget.
	s.shutdownHTTP(ctx)
	err := s.waitIdle(ctx)
	//: cancelling the run context asks every handler still running to stop.
	if s.stop != nil {
		s.stop()
	}
	//: the budget expired. Sever the remaining sockets and return rather than
	//: waiting: a handler blocked on something other than its socket cannot be
	//: killed, and blocking here would make the budget meaningless — which is
	//: exactly the bug this branch exists to prevent.
	if err != nil {
		s.closeLive()
		s.phase.Store(uint32(corenet.PhaseStopped))
		//: report the overrun rather than block forever.
		return err
	}
	//: every handler has returned, so this wait is short by construction.
	s.inFlight.Wait()
	s.phase.Store(uint32(corenet.PhaseStopped))
	//: a loop group's overrun is the drain's too.
	return loopErr
}

// waitGrace keeps the server serving for its drain grace, or until ctx is
// done, whichever comes first; then, while an internal test holds it
// (graceHeld), until the test lets it go or ctx is done.
func (s *Server) waitGrace(ctx context.Context) {
	//: no grace: the drain closes at once.
	if s.drainGrace <= 0 {
		//: nothing to wait for.
		return
	}
	t := time.NewTimer(s.drainGrace)
	defer t.Stop()
	//: the grace, or the budget's end.
	select {
	//: the grace ran out.
	case <-t.C:
	//: the caller's budget ran out first: the drain goes on with what is left.
	case <-ctx.Done():
		//: no hold outlives the budget.
		return
	}
	//: held by a test: until it lets go, or the budget's end.
	if s.graceHeld != nil {
		select {
		case <-s.graceHeld:
		case <-ctx.Done():
		}
	}
}

// shutdownHTTP stops every group's embedded http.Server, if it has one.
func (s *Server) shutdownHTTP(ctx context.Context) {
	s.mu.RLock()
	groups := slices.Clone(s.groups)
	s.mu.RUnlock()
	//: only groups that were given an http.Handler carry an adapter.
	for _, group := range groups {
		//: a plain ConnHandler group has no embedded http.Server to stop.
		if group.httpAdapter != nil {
			group.httpAdapter.shutdown(ctx)
		}
	}
}

// closeHTTP stops every group's embedded http.Server immediately, matching
// Close's contract rather than Shutdown's.
func (s *Server) closeHTTP() {
	s.mu.RLock()
	groups := slices.Clone(s.groups)
	s.mu.RUnlock()
	//: only groups that were given an http.Handler carry an adapter.
	for _, group := range groups {
		//: a plain ConnHandler group has no embedded http.Server to close.
		if group.httpAdapter != nil {
			group.httpAdapter.closeNow()
		}
	}
}

// trackReader registers one completion per listener, never per message.
// Retain the signals across calls so a second shutdown with a fresh budget
// can wait for a callback that outlived the first one. The caller holds s.mu.
func (s *Server) trackReader(done <-chan struct{}) {
	s.readers = append(s.readers, done)
}

// waitReaders waits for outstanding accepts and packet callbacks within the
// drain budget. Once every accept loop has ended, active can only decrease.
func (s *Server) waitReaders(ctx context.Context) error {
	s.mu.RLock()
	//: registration is append-only and startup has finished. The stored
	//: channels stay immutable even if a second Shutdown waits on them.
	readers := s.readers
	s.mu.RUnlock()
	//: every socket has already been asked to stop.
	for _, done := range readers {
		select {
		//: its last callback has returned or its last accept has been counted.
		case <-done:
		//: a packet callback may be blocked on something other than its socket.
		case <-ctx.Done():
			//: a completed reader wins even if the deadline also fired.
			select {
			case <-done:
				continue
			default:
				//: never wait unconditionally on a still-running reader.
				return errs.Wrap(corenet.DrainTimeout, errs.WrapParams{}, errs.Int64("active", s.active.Load()))
			}
		}
	}
	//: no reader can create any new work.
	return nil
}

// waitIdle blocks until no reader or connection is in flight or ctx expires.
func (s *Server) waitIdle(ctx context.Context) error {
	//: a packet callback holds a reader token even when active is zero.
	if err := s.waitReaders(ctx); err != nil {
		//: let Shutdown cancel the run context and sever any live sockets.
		return err
	}
	//: most stops finish when the last reader exits. Avoid allocating
	//: a timer and its channel on that path.
	if s.active.Load() == 0 {
		//: all handlers have already finished.
		return nil
	}
	ticker := time.NewTicker(drainPollInterval)
	defer ticker.Stop()
	//: poll until idle or out of budget.
	for s.active.Load() != 0 {
		select {
		//: the budget expired with work still in flight.
		case <-ctx.Done():
			//: report the overrun with what was still running.
			return errs.Wrap(corenet.DrainTimeout, errs.WrapParams{},
				errs.Int64("active", s.active.Load()))
		//: re-check after the poll interval.
		case <-ticker.C:
		}
	}
	//: the last stream has handed its socket back.
	return nil
}

// Close releases every listener and severs every live connection immediately,
// without draining.
//
// Called while Start is still running, from one of its callbacks included, it
// closes what Start has opened and returns without waiting for Start, which
// then returns an error. The server cannot be started again.
func (s *Server) Close() error {
	//: a Start still running is interrupted, never waited for: it may be
	//: running the callback that called this.
	if _, starting := s.interruptStart(true); starting.done != nil {
		swallowErr(s.stopStartup(context.Background(), starting))
	} else {
		s.closeNow()
	}
	//: cleanup is best effort, including when a bind was interrupted.
	return nil
}

// closeNow closes everything registered, without waiting for startup. It is
// idempotent: Start's rollback runs it after the stop that interrupted it.
func (s *Server) closeNow() {
	s.stopStallWatch()
	//: GRO off before the close, so a successor inheriting the socket finds
	//: nothing coalesced from here on; no drain is waited for.
	s.stopGROPackets()
	s.closeListeners()
	//: loop groups close their connections and stop their threads.
	s.closeLoops()
	//: an HTTP group's embedded server runs on a bridge listener the engine
	//: does not otherwise know about, so closing the bound listeners does not
	//: reach it. Without this it outlived the server on every Close.
	s.closeHTTP()
	//: cancelling asks in-flight handlers to stop; it does not wait for them.
	if s.stop != nil {
		s.stop()
	}
	//: severing the live sockets is what makes Close immediate rather than a
	//: drain with no budget.
	s.closeLive()
	s.phase.Store(uint32(corenet.PhaseStopped))
}

// closeListeners closes and forgets every bound listener.
//
// A close error is not surfaced: during shutdown the only realistic cause is a
// listener already closed by a concurrent Close, and reporting that would turn
// a benign race into a spurious failure.
//
// A second caller returns only once the first has closed the sockets it took.
// An io_uring lane was stopped before, by stopGROPackets or the handover, so
// no thread that may be in a callback is joined under closeMu.
func (s *Server) closeListeners() {
	s.closeStreamListeners()
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	s.mu.Lock()
	packetConns := s.packetConns
	s.packetConns = nil
	s.mu.Unlock()
	//: closing a datagram socket is what ends its read loop.
	for _, bound := range packetConns {
		swallowErr(bound.Close())
	}
}

// closeStreamListeners closes and forgets every bound stream listener, which
// ends the accept loops.
func (s *Server) closeStreamListeners() {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	s.mu.Lock()
	listeners := s.listeners
	s.listeners = nil
	s.mu.Unlock()
	//: close every listener that was still open.
	for _, bound := range listeners {
		swallowErr(bound.Close())
	}
}
