//go:build linux

// Package server — a sharded datagram group's reuseport choice bounded to its
// own shards (#1629): a same-user SO_REUSEPORT socket that joins the group's
// port after its shards is never handed a datagram.
package server

import (
	"context"
	stdnet "net"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	corenet "github.com/kitsunium/sdk/internal/core/net"
)

// boundLoopback is the loopback address the v4 groups of these tests bind: no
// other test under internal/service/net binds it — 127.0.0.1 to 127.0.0.42 are
// taken, TestKernelSocketsOn_readsATornTableOnce's holders on 127.0.0.(3+i) —,
// so no reuseport group another test keeps can meet theirs (#1627).
const boundLoopback = "127.0.0.77"

// boundRun is what one run of a sharded group and a foreign socket observed.
type boundRun struct {
	// perShard counts the datagrams each shard read, in bind order.
	perShard []int
	// foreign counts the datagrams the foreign socket read.
	foreign int
	// rows is the group's datagram capability rows.
	rows []corenet.CapabilityValue
}

// runForeignJoin starts srv with one datagram group of shards sockets on
// network's host:0 and opts, joins a foreign SO_REUSEPORT socket of this user to
// the drawn port, sends one datagram from each of spreadSenders source sockets
// and counts who read them.
func runForeignJoin(t *testing.T, srv *Server, network, host string, shards int, opts ...GroupOption) boundRun {
	t.Helper()
	var (
		mu       sync.Mutex
		perShard = make([]int, shards)
		seen     atomic.Int64
	)
	group := append([]GroupOption{Listen(network, stdnet.JoinHostPort(host, "0")), Shards(shards)}, opts...)
	srv.PacketGroup("p", group...).
		HandleFunc(func(_ context.Context, p corenet.Packet) error {
			if i := shardOf(shardSockets(srv), p); i >= 0 {
				mu.Lock()
				perShard[i]++
				mu.Unlock()
			}
			seen.Add(1)
			return nil
		})
	if err := srv.Start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { swallowErr(srv.Close()) }()
	addr := srv.State().Listeners[0].Address
	lc := stdnet.ListenConfig{Control: reusePortControl}
	foreign, err := lc.ListenPacket(t.Context(), network, addr)
	if err != nil {
		t.Fatalf("a same-user reuseport bind on %s, the group's drawn port: %v", addr, err)
	}
	defer func() { _ = foreign.Close() }()
	for i := range spreadSenders {
		c, err := stdnet.Dial(network, addr)
		if err != nil {
			t.Fatalf("sender %d: %v", i, err)
		}
		_, werr := c.Write([]byte{byte(i)})
		_ = c.Close()
		if werr != nil {
			t.Fatalf("sender %d: %v", i, werr)
		}
	}
	got := 0
	buf := make([]byte, 16)
	for {
		_ = foreign.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		//: read until the socket stays quiet.
		if _, _, err := foreign.ReadFrom(buf); err != nil {
			break
		}
		got++
	}
	//: the handlers run asynchronously: wait for the datagrams the group owes.
	for deadline := time.Now().Add(5 * time.Second); int(seen.Load())+got < spreadSenders && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	run := boundRun{perShard: append([]int(nil), perShard...), foreign: got, rows: srv.State().Datagrams.Capabilities}
	t.Logf("shards read %v, the foreign socket %d, of %d", run.perShard, run.foreign, spreadSenders)
	if kept := int(seen.Load()); kept+got != spreadSenders {
		t.Fatalf("the group read %d and the foreign socket %d of %d datagrams", kept, got, spreadSenders)
	}
	return run
}

// TestShards_closedGroupLeavesNoProgram is the program's life after the
// group's: it belongs to the kernel's reuseport group, which lives while any
// socket stays in it. Four sockets of a successor join a bounded Shards(2)
// group's port, as a progressive restart's would; once the group is closed —
// by Close or by Shutdown — a program left behind would still answer mod 2,
// and two of the four would read nothing. The group detaches it first, so the
// kernel's hash spreads the 64 flows over all four.
func TestShards_closedGroupLeavesNoProgram(t *testing.T) {
	type tc struct {
		name  string
		close func(t *testing.T, srv *Server)
	}
	cases := []tc{
		{name: "Close", close: func(_ *testing.T, srv *Server) { swallowErr(srv.Close()) }},
		{name: "Shutdown", close: func(t *testing.T, srv *Server) {
			if err := srv.Shutdown(t.Context()); err != nil {
				t.Fatalf("shutdown: %v", err)
			}
		}},
	}
	runCase := func(t *testing.T, c tc) {
		requireLoopback(t, boundLoopback)
		srv := New()
		srv.PacketGroup("p", Listen("udp4", boundLoopback+":0"), Shards(2)).
			HandleFunc(func(context.Context, corenet.Packet) error { return nil })
		if err := srv.Start(t.Context()); err != nil {
			t.Fatalf("start: %v", err)
		}
		defer func() { swallowErr(srv.Close()) }()
		addr := srv.State().Listeners[0].Address
		lc := stdnet.ListenConfig{Control: reusePortControl}
		successor := make([]stdnet.PacketConn, 0, 4)
		for range 4 {
			pc, err := lc.ListenPacket(t.Context(), "udp4", addr)
			if err != nil {
				t.Fatalf("a successor's reuseport bind on %s: %v", addr, err)
			}
			defer func() { _ = pc.Close() }()
			successor = append(successor, pc)
		}
		c.close(t, srv)
		got := receivedBy(t, addr, successor...)
		t.Logf("after %s the successor's sockets read %v of %d", c.name, got, spreadSenders)
		total := 0
		for i, k := range got {
			total += k
			if k == 0 {
				t.Fatalf("successor socket %d of %v read nothing: the closed group's program still answers among its own shards", i, got)
			}
		}
		if total != spreadSenders {
			t.Fatalf("the successor read %d of %d", total, spreadSenders)
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { runCase(t, c) })
	}
}

// requireLoopback6 skips the test where ::1 does not bind.
func requireLoopback6(t *testing.T) {
	t.Helper()
	pc, err := stdnet.ListenPacket("udp6", "[::1]:0")
	//: no IPv6 loopback in this namespace: nothing to judge here.
	if err != nil {
		t.Skipf("::1 does not bind on this machine: %v", err)
	}
	_ = pc.Close()
}

// TestShards_foreignJoinReadsNothing is #1629: a same-user SO_REUSEPORT socket
// that joins a running Shards(n) datagram group's drawn port enters the
// kernel's reuseport group, but the group's program only ever answers an index
// among its own shards, so the foreign socket reads none of the datagrams and
// every shard reads some — on IPv4 and IPv6, with the keyed hash and with
// SteerCPU's program.
func TestShards_foreignJoinReadsNothing(t *testing.T) {
	type tc struct {
		name, network, host string
		shards              int
		opts                []GroupOption
		// spread requires every shard to read at least one flow: the keyed
		// hash spreads 64 flows; SteerCPU hands them to the sender's CPU's.
		spread bool
	}
	cases := []tc{
		{name: "udp4 Shards(2)", network: "udp4", host: boundLoopback, shards: 2, spread: true},
		{name: "udp4 Shards(4)", network: "udp4", host: boundLoopback, shards: 4, spread: true},
		{name: "udp6 Shards(2)", network: "udp6", host: "::1", shards: 2, spread: true},
		{name: "udp6 Shards(4)", network: "udp6", host: "::1", shards: 4, spread: true},
		{name: "udp4 Shards(2) SteerCPU", network: "udp4", host: boundLoopback, shards: 2, opts: []GroupOption{Steer(corenet.SteerCPU)}},
		{name: "udp6 Shards(4) SteerCPU", network: "udp6", host: "::1", shards: 4, opts: []GroupOption{Steer(corenet.SteerCPU)}},
	}
	runCase := func(t *testing.T, c tc) {
		if c.network == "udp6" {
			requireLoopback6(t)
		} else {
			requireLoopback(t, c.host)
		}
		run := runForeignJoin(t, New(), c.network, c.host, c.shards, c.opts...)
		if run.foreign != 0 {
			t.Fatalf("the foreign socket read %d of %d datagrams, the shards %v: a socket that joined after the shards must never be chosen", run.foreign, spreadSenders, run.perShard)
		}
		if !hasCapability(run.rows, corenet.CapabilityReuseportCBPF, statusOn) {
			t.Fatalf("capabilities = %+v, want reuseport-cbpf on", run.rows)
		}
		//: the bound must not cost the spread: 64 flows over n shards leave
		//: one empty with a probability near n·((n-1)/n)^64.
		for i, k := range run.perShard {
			if c.spread && k == 0 {
				t.Fatalf("shard %d of %v read nothing: the keyed hash must spread the flows", i, run.perShard)
			}
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { runCase(t, c) })
	}
}

// TestShards_unboundGroupsLetAJoinRead pins where no program bounds the group,
// and that none is attached there: ShareAddress, which shares with another
// process on purpose (ADR 0196 §D4), and KITSUNIUM_NET_DISABLE=reuseport-cbpf,
// the operator's way back to the kernel's hash. A foreign socket that joins
// reads its share.
func TestShards_unboundGroupsLetAJoinRead(t *testing.T) {
	type tc struct {
		name string
		srv  func() *Server
		opts []GroupOption
		// row is the reuseport-cbpf row's status, "" for none.
		row string
	}
	cases := []tc{
		{name: "ShareAddress", srv: func() *Server { return New() }, opts: []GroupOption{ShareAddress()}},
		{
			name: "reuseport-cbpf disabled",
			srv: func() *Server {
				return newServer(envOf(map[string]string{corenet.EnvDisable: string(corenet.CapabilityReuseportCBPF)}))
			},
			row: statusDisabled,
		},
	}
	runCase := func(t *testing.T, c tc) {
		requireLoopback(t, boundLoopback)
		saved := steerAttach
		var attached atomic.Bool
		steerAttach = func(fd int, program []sockFilter) error { attached.Store(true); return saved(fd, program) }
		t.Cleanup(func() { steerAttach = saved })
		run := runForeignJoin(t, c.srv(), "udp4", boundLoopback, 2, c.opts...)
		if attached.Load() {
			t.Fatal("a program was attached to the group")
		}
		if run.foreign == 0 {
			t.Fatalf("the foreign socket read nothing, the shards %v: with no program the kernel's hash spreads over every socket of the group", run.perShard)
		}
		for _, row := range run.rows {
			if row.Name == corenet.CapabilityReuseportCBPF && row.Status != c.row {
				t.Fatalf("reuseport-cbpf row = %+v, want status %q", row, c.row)
			}
		}
		if c.row != "" && !hasCapability(run.rows, corenet.CapabilityReuseportCBPF, c.row) {
			t.Fatalf("capabilities = %+v, want reuseport-cbpf %s", run.rows, c.row)
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { runCase(t, c) })
	}
}

// TestShards_refusedBoundServesOnTheHash pins a refused attach: a seccomp
// filter's EPERM leaves the group serving every datagram on the kernel's hash,
// and the reuseport-cbpf row reads absent, naming the refusal.
func TestShards_refusedBoundServesOnTheHash(t *testing.T) {
	requireLoopback(t, boundLoopback)
	saved := steerAttach
	steerAttach = func(int, []sockFilter) error { return syscall.EPERM }
	t.Cleanup(func() { steerAttach = saved })
	var seen atomic.Int64
	srv := New()
	srv.PacketGroup("p", Listen("udp4", boundLoopback+":0"), Shards(2)).
		HandleFunc(func(context.Context, corenet.Packet) error { seen.Add(1); return nil })
	if err := srv.Start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { swallowErr(srv.Close()) })
	var row corenet.CapabilityValue
	for _, r := range srv.State().Datagrams.Capabilities {
		if r.Name == corenet.CapabilityReuseportCBPF {
			row = r
		}
	}
	if row.Status != statusAbsent || !strings.Contains(row.Reason, syscall.EPERM.Error()) {
		t.Fatalf("reuseport-cbpf row = %+v, want absent naming %q", row, syscall.EPERM.Error())
	}
	client, err := stdnet.Dial("udp4", srv.State().Listeners[0].Address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { swallowErr(client.Close()) })
	for range spreadSenders {
		_, _ = client.Write([]byte("x"))
	}
	for deadline := time.Now().Add(5 * time.Second); seen.Load() < spreadSenders && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if got := seen.Load(); got != spreadSenders {
		t.Fatalf("the hash delivered %d of %d", got, spreadSenders)
	}
}

// runClassic interprets the classic BPF instructions boundHashProgram emits,
// as the kernel runs them on a reuseport datagram: net is the packet from its
// network header on, proto SKF_AD_PROTOCOL's answer. A load past the packet
// ends the program with 0, as the kernel's does.
func runClassic(t *testing.T, program []sockFilter, net []byte, proto uint32) uint32 {
	t.Helper()
	var a, x uint32
	var mem [16]uint32
	load := func(off int64, size int) (uint32, bool) {
		switch {
		case off == int64(skfAdOff+skfAdProtocol):
			return proto, true
		case off < int64(skfNetOff) || off-int64(skfNetOff)+int64(size) > int64(len(net)):
			return 0, false
		}
		b := net[off-int64(skfNetOff):]
		if size == 1 {
			return uint32(b[0]), true
		}
		if size == 2 {
			return uint32(b[0])<<8 | uint32(b[1]), true
		}
		return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]), true
	}
	for pc := 0; pc < len(program); pc++ {
		in := program[pc]
		ok := true
		switch in.code {
		case bpfLdWAbs:
			a, ok = load(int64(int32(in.k)), 4)
		case bpfLdHAbs:
			a, ok = load(int64(int32(in.k)), 2)
		case bpfLdHInd:
			a, ok = load(int64(x)+int64(int32(in.k)), 2)
		case bpfLdxMSH:
			var b uint32
			b, ok = load(int64(int32(in.k)), 1)
			x = 4 * (b & 0xf)
		case bpfLdMem:
			a = mem[in.k]
		case bpfSt:
			mem[in.k] = a
		case bpfTax:
			x = a
		case bpfAluMulK:
			a *= in.k
		case bpfAluXorX:
			a ^= x
		case bpfAluRshK:
			a >>= in.k
		case bpfAluModK:
			a %= in.k
		case bpfJeqK:
			if a == in.k {
				pc += int(in.jt)
			} else {
				pc += int(in.jf)
			}
		case bpfJa:
			pc += int(in.k)
		case bpfRetA:
			return a
		default:
			t.Fatalf("instruction %d: opcode %#x is none boundHashProgram emits", pc, in.code)
		}
		if !ok {
			return 0
		}
	}
	t.Fatal("the program ran off its end")
	return 0
}

// udpPacket is an IP header and a UDP header from src:port: IPv4 with an
// options word when v4, IPv6 otherwise.
func udpPacket(src stdnet.IP, port uint16, v4 bool) []byte {
	var hdr []byte
	if v4 {
		hdr = make([]byte, 24) // IHL 6: one word of options.
		hdr[0] = 0x46
		copy(hdr[12:16], src.To4())
	} else {
		hdr = make([]byte, 40)
		hdr[0] = 0x60
		copy(hdr[8:24], src.To16())
	}
	udp := []byte{byte(port >> 8), byte(port), 0x1f, 0x90, 0, 8, 0, 0}
	return append(hdr, udp...)
}

// Test_boundHashProgram pins the bounding program without a socket: it ends in
// mod n and return A, its keys are odd, it reads the IPv4 source port past the
// header's length and the IPv6 one past the fixed header, every answer is below
// n, a flow keeps its shard, the flows spread, and a packet too short answers
// 0.
func Test_boundHashProgram(t *testing.T) {
	const n = 4
	program := boundHashProgram(n, 0x10, 0x20, 0x30)
	last := program[len(program)-2:]
	if last[0] != (sockFilter{code: bpfAluModK, k: n}) || last[1] != (sockFilter{code: bpfRetA}) {
		t.Fatalf("the program ends %+v, want mod #%d then ret a", last, n)
	}
	if program[0].k != extensionAt(skfAdProtocol) || program[1].code != bpfJeqK || program[1].k != ethPIPv6 {
		t.Fatalf("the program starts %+v, want a branch on SKF_AD_PROTOCOL == 0x86DD", program[:2])
	}
	for i, in := range program {
		if in.code == bpfAluMulK && in.k%2 == 0 {
			t.Fatalf("instruction %d multiplies by the even key %#x", i, in.k)
		}
	}
	type family struct {
		name  string
		src   stdnet.IP
		v4    bool
		proto uint32
	}
	for _, f := range []family{
		{name: "v4", src: stdnet.ParseIP("192.0.2.7"), v4: true, proto: 0x0800},
		{name: "v6", src: stdnet.ParseIP("2001:db8::7"), v4: false, proto: ethPIPv6},
	} {
		t.Run(f.name, func(t *testing.T) {
			var perShard [n]int
			for port := uint16(1024); port < 1024+256; port++ {
				got := runClassic(t, program, udpPacket(f.src, port, f.v4), f.proto)
				if got >= n {
					t.Fatalf("port %d: shard %d of %d", port, got, n)
				}
				if again := runClassic(t, program, udpPacket(f.src, port, f.v4), f.proto); again != got {
					t.Fatalf("port %d: shard %d then %d: a flow must keep its shard", port, got, again)
				}
				perShard[got]++
			}
			for i, k := range perShard {
				if k == 0 {
					t.Fatalf("256 flows read %v: shard %d is never chosen", perShard, i)
				}
			}
			//: a load past the packet ends the program with 0.
			if got := runClassic(t, program, udpPacket(f.src, 1, f.v4)[:8], f.proto); got != 0 {
				t.Fatalf("a packet cut short answered %d, want 0", got)
			}
		})
	}
	other := boundHashProgram(n, 0x11, 0x21, 0x31)
	if len(other) != len(program) {
		t.Fatalf("the program's length depends on its keys: %d and %d", len(program), len(other))
	}
}
