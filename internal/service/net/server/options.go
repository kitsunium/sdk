package server

import (
	"time"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	corelogger "github.com/kitsunium/sdk/internal/core/observe/logger"
)

// Option configures a Server.
type Option func(*Server)

// GroupOption configures a StreamGroup.
type GroupOption func(*StreamGroup)

// WithDrainTimeout bounds how long Shutdown waits for in-flight connections
// before closing them hard.
func WithDrainTimeout(d time.Duration) Option {
	//: the option is applied by the constructor, in declaration order.
	return func(s *Server) {
		s.drainTimeout = d
	}
}

// WithDrainGrace sets how long Shutdown keeps accepting and serving once
// readiness has turned false, before it closes any listener: the time a load
// balancer or an orchestrator takes to stop routing to the server. Zero, the
// default, starts closing at once: a loop group still takes its listen queue
// before its listener closes, where it owns that listener — not on the
// portable backend outside Unix, as on Windows, nor behind TLS, whose queue
// meets the close. Serve adds the grace to the drain budget; a caller of
// Shutdown gives it within its ctx, which bounds the grace and the drain
// together: a grace that uses up ctx leaves the drain none.
func WithDrainGrace(d time.Duration) Option {
	//: the option is applied by the constructor, in declaration order.
	return func(s *Server) {
		s.drainGrace = d
	}
}

// WithLogger gives the server the logger that carries what net/http reports
// through http.Server.ErrorLog — a recovered handler panic, an HTTP/2 stream
// error, a superfluous WriteHeader, a failed accept — which would otherwise
// reach the process's standard logger: plain text on stderr, outside the
// structured stream (#846, ADR 0030). Each line becomes one warn record with
// source=net/http and the group's name, the lines after the first — a panic's
// stack — in a detail attribute clipped at 2048 bytes. The engine negotiates
// TLS before net/http sees a connection, so a failed handshake is the
// engine's to record, in net/http's words: one warn record naming the peer
// and crypto/tls's reason, source=net/http on an HTTP group and
// source=net/server on any other.
//
// At most ten records a second are written, across the server's groups;
// State counts the rest in SuppressedLogs. Without a logger, or with a nil one,
// nothing is written, and every line is counted there the same way: net/http's
// own log is never stderr's.
func WithLogger(l corelogger.Logger) Option {
	//: the option is applied by the constructor, in declaration order.
	return func(s *Server) {
		s.logger = l
	}
}

// Loop configures a group's loop engine (ADR 0186 §D5): its backend, its loops
// and rings, and its per-connection and pressure bounds. It is judged at Start,
// once the group's handler is known: a group served by HandleLoop runs on it,
// and a group served by Handle, HandleFunc or HandleHTTP refuses it with
// LoopOptionUnsupported, whichever order the declarations came in. A group with
// no handler fails with HandlerMissing instead, and one given a second handler
// with HandlerAlreadySet. A datagram group refuses it with LoopOptionUnsupported
// too. A group served by HandleLoop without it runs on the zero LoopValue.
func Loop(v corenet.LoopValue) GroupOption {
	//: the option is applied by the constructor, in declaration order; it is
	//: judged at Start, once the group's handler is known.
	return func(g *StreamGroup) {
		g.loop = v
		g.loopSet = true
	}
}

// Listen adds an address to a group. It is variadic-friendly by repetition:
// calling it twice binds two addresses to the same handler, which is how one
// service reaches both a TCP port and a Unix socket.
func Listen(network, addr string) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.addrs = append(g.addrs, corenet.AddressValue{Network: network, Addr: addr})
	}
}

// TLS turns the group's listeners into TLS listeners, or mutual-TLS ones when
// the identity requires a client certificate. One option covers both, so the
// two cannot drift apart in configuration.
func TLS(id corenet.IdentityValue) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.identity = id
		g.kinds.add(corenet.OptionTLS)
	}
}

// ReadTimeout bounds one read from the peer. On an HTTP group it bounds each
// read of a request body, refreshed per read, the header phase unless
// ReadHeaderTimeout is set, and the wait for the next request unless
// IdleTimeout is.
func ReadTimeout(d time.Duration) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.timeouts.Read = corenet.DurationValue(d)
		g.kinds.add(corenet.OptionReadTimeout)
	}
}

// WriteTimeout bounds one write to the peer.
func WriteTimeout(d time.Duration) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.timeouts.Write = corenet.DurationValue(d)
		g.kinds.add(corenet.OptionWriteTimeout)
	}
}

// IdleTimeout bounds how long a connection may sit with no traffic.
func IdleTimeout(d time.Duration) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.timeouts.Idle = corenet.DurationValue(d)
		g.kinds.add(corenet.OptionIdleTimeout)
	}
}

// ReadHeaderTimeout bounds the HEADER phase of an HTTP request on its own: the
// request line and the header fields must arrive within d of the connection
// becoming ready for a request, however long the read timeout lets the body
// take.
//
// The header phase is the one a slowloris attack stalls — a few bytes a
// second, never finishing a line — and it is also the phase a legitimate
// client completes in milliseconds, so it deserves a far shorter bound than a
// read timeout sized for an upload. Unset (or non-positive) keeps what the
// group did before this option existed: the header phase is bounded by the
// read timeout. It has no effect on a group that does not serve HTTP.
func ReadHeaderTimeout(d time.Duration) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.http.readHeaderTimeout = d
		g.kinds.add(corenet.OptionReadHeaderTimeout)
	}
}

// MaxHeaderBytes caps how many bytes net/http reads for one request's line and
// header fields. A request over the cap is answered 431 Request Header Fields
// Too Large and never reaches the handler.
//
// Unset (or non-positive) keeps net/http's own default, 1 MiB
// (http.DefaultMaxHeaderBytes) — which was applying silently before this
// option existed. net/http reads a small fixed allowance past the cap before
// refusing, so the refusal happens a few kilobytes after n, not at the byte.
// It has no effect on a group that does not serve HTTP.
func MaxHeaderBytes(n int) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.http.maxHeaderBytes = n
		g.kinds.add(corenet.OptionMaxHeaderBytes)
	}
}

// MaxBodyBytes bounds the request body a group serves through net/http (#845).
// A declared Content-Length past n is answered 413 Request Entity Too Large on
// the head, before the handler runs and before any body byte is read; a body of
// no declared length is bounded as it is read, and the handler's read ends in
// net/http's *http.MaxBytesError, with the connection closed after the reply.
//
// Zero, the default, selects 1 MiB, the http1 profile's own bound and the
// framework's; -1 states no bound; any other negative value fails Start with
// OptionValueInvalid (ADR 0031: zero is a default, never inert). State reports
// the bound in ListenerStateValue.MaxBodyBytes. A group that does not serve
// HTTP through net/http refuses it at Start: a loop group with
// LoopOptionUnsupported, a datagram group with PacketOptionUnsupported.
func MaxBodyBytes(n int64) GroupOption {
	//: the option is applied by the constructor, in declaration order; the
	//: value is judged at Start.
	return func(g *StreamGroup) {
		g.http.maxBodyBytes = n
		g.kinds.add(corenet.OptionMaxBodyBytes)
	}
}

// ProxyProtocol makes a TCP group read the PROXY protocol header of a balancer
// in v's Trusted ranges before it serves the connection (#841): the announced
// client is what RemoteAddr reports, so PreHandshake's budgets, the access log
// and every handler see the real peer. Any other peer, a header that is missing,
// malformed or past its Timeout, is closed and counted in State's ProxyRefused,
// before a byte of TLS. An empty Trusted, a range that does not parse or a
// negative Timeout fails Start with OptionValueInvalid, and a group with a Unix
// socket does, too, as the trust is by address. A loop group refuses it with
// LoopOptionUnsupported, a datagram group with PacketOptionUnsupported.
func ProxyProtocol(v corenet.ProxyProtocolValue) GroupOption {
	//: the option is applied by the constructor, in declaration order; the
	//: value is judged at Start.
	return func(g *StreamGroup) {
		g.proxyProtocol = v
		g.kinds.add(corenet.OptionProxyProtocol)
	}
}

// Steer chooses how a datagram group spreads over its shards (#977). The zero
// value, SteerHash, hands each datagram to the shard a hash of its source
// address and port names, keyed afresh at each Start: on Linux a group of
// several shards attaches, once its SO_REUSEPORT sockets are bound, a classic
// BPF program computing it, which only ever answers one of the group's own
// shards, for the sockets that enter the kernel's group — same address,
// family and device; not one that forms its own group beside it (#1629,
// #1677, Shards says what that bounds). SteerCPU attaches instead a
// program handing each datagram to shard cpu mod n, the softirq's CPU, which
// bounds the choice the same way. A refused attach — EPERM under a seccomp
// filter, EINVAL before Linux 4.5 — leaves the kernel's 4-tuple hash, unbounded,
// and the reuseport-cbpf row reads absent. The kernel's hash serves too off
// Linux, where SteerCPU's row reads absent, under ShareAddress unless SteerCPU
// is asked, and with KITSUNIUM_NET_DISABLE=reuseport-cbpf; with one socket
// there is nothing to steer. A stream group refuses it with
// LoopOptionUnsupported.
func Steer(v corenet.SteerValue) GroupOption {
	//: the option is applied by the constructor, in declaration order; the
	//: value is judged at Start.
	return func(g *StreamGroup) {
		g.steer = v
		g.kinds.add(corenet.OptionSteer)
	}
}

// KeepAlive sets the idle time before the first TCP keepalive probe of a group's
// accepted sockets, and the interval between probes (#971): zero is the
// standard library's 15 s, negative sets no keepalive. Every stream engine
// honours it; a datagram group refuses it with PacketOptionUnsupported. A
// non-TCP socket has no such option and is left alone. KITSUNIUM_NET_DISABLE=
// tcp-keepalive turns it off.
func KeepAlive(d time.Duration) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.timeouts.KeepAlive = corenet.DurationValue(d)
		g.kinds.add(corenet.OptionKeepAlive)
	}
}

// UserTimeout sets TCP_USER_TIMEOUT on a group's TCP listeners, whose accepted
// sockets inherit it (#971): the time sent output may stay unacknowledged
// before the kernel closes the connection with an error, in whole
// milliseconds. Zero is the group's WriteTimeout when one is set, otherwise
// none. Linux only: elsewhere it is not set. KITSUNIUM_NET_DISABLE=
// tcp-user-timeout turns it off. A datagram group refuses it.
func UserTimeout(d time.Duration) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.timeouts.UserTimeout = corenet.DurationValue(d)
		g.kinds.add(corenet.OptionUserTimeout)
	}
}

// Backlog sets the depth the kernel queues established connections at before
// the group's accept loop takes them (#978): a burst of connects past it is
// dropped by the kernel and retried by the peer, so a group that expects a
// burst — ADR 0203 measured 50 000 at once — sizes it. Zero, the default,
// keeps the standard library's, the host's somaxconn; the kernel clamps a
// larger value to it, and State reports the depth applied in
// ListenerStateValue.Backlog, with a DegradedReason when the clamp bit. A
// negative value fails Start with OptionValueInvalid. Both engines honour it,
// the loop's accepted sockets sharing the listener's queue; Windows keeps the
// platform's own and says so. No engine takes a connection off that queue
// while it cannot serve it, so the depth set is the only one: the goroutine
// engine serves each connection it accepts on a goroutine of its own, epoll
// accepts on the thread that serves; io_uring runs the group's loop under
// DEFER_TASKRUN (uring-defer-taskrun, reported missing in State where the
// kernel lacks it), so an armed accept waits for the loop to reap; the
// portable backend's acceptor accepts only while a lane waits — a TLS codec
// group's keeps at most one in hand (#978). As a drain begins, the queue is
// widened to the host's somaxconn: a peer the full queue refused retries
// into it and is served, not dropped again; State still reports the depth
// set. A datagram group refuses it with PacketOptionUnsupported.
func Backlog(n int) GroupOption {
	//: the option is applied by the constructor, in declaration order; the
	//: value is judged at Start.
	return func(g *StreamGroup) {
		g.limits.Backlog = n
		g.kinds.add(corenet.OptionBacklog)
	}
}

// ReceiveBuffer asks the kernel for a receive buffer of n bytes on the group's
// sockets, before bind (SO_RCVBUF), where a burst can overrun the default: a
// datagram group's, and a stream group's listeners, whose accepted sockets
// inherit it, on both engines (#973); an adopted socket takes it too. Zero
// keeps the kernel's default. Linux doubles the value and clamps it to
// rmem_max, the BSDs and darwin keep the size the socket had when the value
// is past their ceiling; State reports what the socket holds in
// ListenerStateValue.ReceiveBuffer, and neither is a fault. A negative value
// fails Start with OptionValueInvalid.
func ReceiveBuffer(n int) GroupOption {
	//: the option is applied by the constructor, in declaration order; the
	//: value is judged at Start.
	return func(g *StreamGroup) {
		g.limits.ReceiveBuffer = n
		g.kinds.add(corenet.OptionReceiveBuffer)
	}
}

// SendBuffer asks the kernel for a send buffer of n bytes, as ReceiveBuffer
// asks for a receive one (SO_SNDBUF, wmem_max), reported in
// ListenerStateValue.SendBuffer.
func SendBuffer(n int) GroupOption {
	//: the option is applied by the constructor, in declaration order; the
	//: value is judged at Start.
	return func(g *StreamGroup) {
		g.limits.SendBuffer = n
		g.kinds.add(corenet.OptionSendBuffer)
	}
}

// HandshakeTimeout bounds the TLS negotiation on a group's listeners.
//
// Unset does NOT mean unbounded here, unlike the other three: the handshake is
// the phase a peer can stall before any handler exists to notice, so it falls
// back to the domain's default rather than to no bound at all.
func HandshakeTimeout(d time.Duration) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.timeouts.Handshake = corenet.DurationValue(d)
		g.kinds.add(corenet.OptionHandshakeTimeout)
	}
}

// ReadBufferSize sizes the per-connection scratch buffer handed to the handler.
func ReadBufferSize(n int) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.limits.ReadBufferSize = n
		g.kinds.add(corenet.OptionReadBufferSize)
	}
}

// MaxPacketSize caps the datagram size a group accepts. A larger datagram is
// dropped and counted in State, never delivered as a truncated prefix.
func MaxPacketSize(n int) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.limits.MaxPacketSize = n
		g.kinds.add(corenet.OptionMaxPacketSize)
	}
}

// BatchSize sets how many datagrams one read attempts to collect. One disables
// batching explicitly; zero selects the platform default. Where the platform
// cannot batch, State reports the degradation rather than hiding it.
func BatchSize(n int) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.limits.BatchSize = n
		g.kinds.add(corenet.OptionBatchSize)
	}
}

// BatchReplies makes a datagram group's replies leave per read batch rather than
// one at a time (ADR 0192). Packet.Reply made while the batch is served then
// queues a copy of its datagram and reports it sent, len(b) and nil; the batch's
// replies leave together when it ends, and one that fails then is counted in
// State's Datagrams.ReplyFailures, since its handler has returned. On Linux a UDP
// socket sends them with one sendmmsg, a run of consecutive replies to one peer
// of one size as one UDP GSO send, split at 64 segments or the IP length, and
// one datagram a message once the device refused GSO (EIO); a zoned IPv6 peer
// is written at once, and a Unix datagram socket, a socket with no raw
// descriptor and every other platform send the queue one WriteTo a reply.
// A queue that is full — 128 replies or 256 KiB — sends what it holds early,
// before the batch ends; a reply larger than that room, or to a peer the sink
// cannot address, is written at once and returns the write's own error, never
// counted. Under the option Reply is valid only during the handler's call, as
// Data is:
// the Packet is the read loop's, and one kept and replied to while a later
// batch is served is queued with that batch. A reply made while no batch is
// served is written at once. Without the option, Reply writes at once and
// returns the write's own error. A stream group refuses it with
// LoopOptionUnsupported.
func BatchReplies() GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.kinds.add(corenet.OptionBatchReplies)
	}
}

// Shards sets how many listeners to open on each of the group's addresses.
//
// Several listeners on one address is what SO_REUSEPORT buys: the kernel
// load-balances incoming connections across them, so N accept loops never
// contend on one accept queue. Zero selects one per core; one disables sharding.
// Where the platform or the socket family cannot shard, the count collapses to
// one and State reports why rather than staying silent.
// On a datagram group the sockets each get their own read loop (#977);
// without the option a datagram group has one, and a count above one on a
// Unix datagram socket is refused with PacketOptionUnsupported.
// On a loop group only Shards(0) is honoured, one SO_REUSEPORT listener per
// loop, each loop accepting on its own (#856); any other count, or an address
// of a Unix socket, is refused with LoopOptionUnsupported, and
// KITSUNIUM_NET_DISABLE=reuseport-loops serves one shared listener.
//
// Before an address's shards are opened with SO_REUSEPORT, a plain bind
// without it probes the address and is closed at once: an address another
// socket holds — another process's shards included — fails Start with
// AddressInUse, naming it, as a single listener's bind does (#1330). The probe
// leaves a window: a process binding the address with SO_REUSEPORT between the
// probe and the shards joins them and takes part of their connections, which
// is what ShareAddress asks for on purpose. An address asked with port 0 draws
// a port nobody holds and is not probed. On Linux the probe is refused by any
// listener on the port a plain bind conflicts with, the wildcard address's
// included; on the BSDs and darwin, where the bind sets SO_REUSEADDR, a
// listener on the wildcard address does not stop one on a precise address,
// and the probe refuses what a single listener's bind refuses, no more.
//
// On Linux a datagram group of several shards attaches a classic BPF program
// to their reuseport group that only ever chooses one of them (#1629, Steer).
// It bounds the sockets that enter the kernel's group: a socket of the same
// user bound with SO_REUSEPORT on the port after the shards, with the same
// address, the same family and the same device — on a drawn port possible for
// the group's whole life, the first shard taking the option once bound — is
// not chosen for a unicast datagram. A socket on the same port with a more
// precise address, the other family or SO_BINDTODEVICE does not enter the
// group: it forms its own, wins the kernel's lookup, is never judged by the
// program, and reads every datagram of its address or family (#1677). Within
// the group the bound holds while every shard is open: a closed shard's index
// goes to the group's last socket, which may be a joined one, Shutdown's drain
// included; Close and Shutdown detach the program before closing the shards
// (SO_DETACH_REUSEPORT_BPF, Linux 5.3; an older kernel keeps it), since the
// kernel's group outlives them while another socket stays in it, and a
// program another member attached in its place goes with it. A socket joining
// between the first shard's bind and the last's takes an index among theirs,
// and a shard then sits at an index at or above n and reads nothing, the
// window above. A joined socket can replace the program with its own, the
// kernel keeping one per group, and the bound falls silently, the
// reuseport-cbpf row still on. A joined socket that connects to one peer
// reads that peer's datagrams, the kernel preferring a connected socket; a
// broadcast or multicast datagram is delivered to every member, a joined
// socket included, with no reuseport choice; an ICMP error is matched by the
// kernel's hash, without the program. Off Linux, with ShareAddress, with
// KITSUNIUM_NET_DISABLE=reuseport-cbpf or when the attach is refused (the
// reuseport-cbpf row absent), nothing bounds the choice and a joined socket
// takes its share.
func Shards(n int) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.limits.Shards = n
		g.kinds.add(corenet.OptionShards)
	}
}

// ShareAddress lets another process bind the group's addresses and share their
// connections, for a progressive restart: the new process starts on the
// address the old one still serves, then the old one drains (ADR 0196 §D4).
// Every socket of the group's addresses is bound with SO_REUSEPORT, a single
// listener's included, and the probe Shards makes before sharding is skipped;
// the kernel admits a second process only if it shares too, under the same
// effective user on Linux. State reports such a listener Shared. Without the
// option an address another process holds fails Start with AddressInUse.
// Every engine honours it on an IP address where the platform has
// SO_REUSEPORT; a group with a Unix socket's address is refused with
// LoopOptionUnsupported, a datagram group with PacketOptionUnsupported, and a
// platform without SO_REUSEPORT — Windows, which holds its addresses with
// SO_EXCLUSIVEADDRUSE, Solaris and illumos — with UnsupportedPlatform.
func ShareAddress() GroupOption {
	//: the option is applied by the constructor, in declaration order; the
	//: platform and the addresses are judged at Start.
	return func(g *StreamGroup) {
		g.kinds.add(corenet.OptionShareAddress)
	}
}

// MaxConns caps how many connections the group serves at once.
//
// The budget is per group, not per socket: a group listening on a TCP port and
// a Unix socket, or sharded across several listeners, shares one ceiling —
// which is what an operator sizing a server actually means. Beyond it a
// connection is accepted and closed immediately with ConnLimitReached, because
// a refusal the peer can observe beats a timeout it cannot tell from a hang.
// Zero means no ceiling.
func MaxConns(n int) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.limits.MaxConns = n
		g.kinds.add(corenet.OptionMaxConns)
	}
}

// Adopt takes over a socket inherited from a supervisor instead of binding one.
//
// Socket activation is what makes a zero-downtime restart possible: the
// supervisor holds the bound socket across the exec, so no connection is lost
// and no bind races. The name is the one the unit file publishes in
// LISTEN_FDNAMES. Repeat the option to adopt several sockets into one group.
//
// A named socket the supervisor did not pass is SocketAdoptFailed, never a
// silent fallback to binding: a service that quietly binds its own port has
// lost exactly the property activation exists to provide.
func Adopt(names ...string) GroupOption {
	//: the option is applied by the constructor, in declaration order.
	return func(g *StreamGroup) {
		g.adopt = append(g.adopt, names...)
		g.kinds.add(corenet.OptionAdopt)
	}
}

// Plaintext declares that the group serves no TLS (ADR 0187). Every engine
// honours it. A group given both Plaintext and TLS, in either order, fails
// Start with PlaintextWithTLS. An HTTP group without TLS must give it, or
// fails Start with PlaintextRequired (ADR 0197).
func Plaintext() GroupOption {
	//: the option is applied by the constructor, in declaration order; the
	//: contradiction with TLS is judged at Start.
	return func(g *StreamGroup) {
		g.kinds.add(corenet.OptionPlaintext)
	}
}

// Name names the group in State, logs and errors (ADR 0187). On a group
// declared with an empty name it sets the name, which must then be unique like
// any other; on one declared with a name it must repeat it. An empty Name, or
// one that differs from a non-empty declared name, fails Start with
// GroupNameConflict.
func Name(name string) GroupOption {
	//: the option is applied by the constructor, in declaration order; the
	//: declaration reconciles it with the declared name.
	return func(g *StreamGroup) {
		g.optName = name
		g.kinds.add(corenet.OptionName)
	}
}

// Engine names the engine family the group runs on (ADR 0187): EngineGoroutine,
// one goroutine per connection, or EngineLoop, the loop engine; Loop then
// picks the loop's backend. The zero value, EngineAuto, lets the handler's
// type choose, which is what a group without the option does. An engine the
// group's handler cannot run on, or that another option contradicts —
// EngineGoroutine with Loop or HandleLoop, EngineLoop with Handle, HandleFunc
// or HandleHTTP or on a datagram group — fails Start with EngineUnsupported,
// and is never replaced by the other engine.
func Engine(e corenet.EngineValue) GroupOption {
	//: the option is applied by the constructor, in declaration order; it is
	//: judged at Start, once the group's handler is known.
	return func(g *StreamGroup) {
		g.engine = e
		g.kinds.add(corenet.OptionEngine)
	}
}
