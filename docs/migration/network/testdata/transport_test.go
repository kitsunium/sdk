package consumer_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/kitsunium/sdk/pkg/v1/net/server"
)

// The product owns this interface. The socket adapters share only lifecycle
// and address publication. Packet boundaries stay out of the byte stream.
type endpoint interface {
	Start(context.Context) error
	BoundAddresses(string) []string
	Shutdown(context.Context) error
	Close() error
}

type stream struct{ *server.Server }
type datagram struct{ *server.Server }

const (
	local  = "127.0.0.1:0"
	budget = 5 * time.Second
)

func newStream(addr string, opts ...server.GroupOption) stream {
	s := server.New(server.WithoutEnvironment())
	s.TCP(addr, server.HandlerFunc(func(_ context.Context, c server.Conn) error {
		var frame [4]byte
		if _, err := io.ReadFull(c, frame[:]); err != nil {
			return err
		}
		_, err := io.Copy(c, bytes.NewReader(bytes.ToUpper(frame[:])))
		return err
	}), append([]server.GroupOption{server.Name("api"), server.Engine(server.EngineGoroutine)}, opts...)...)
	return stream{s}
}

func newDatagram(addr string, opts ...server.GroupOption) datagram {
	s := server.New(server.WithoutEnvironment())
	s.UDP(addr, server.PacketHandlerFunc(func(_ context.Context, packet server.Packet) error {
		if packet.From() == nil {
			return errors.New("missing datagram peer")
		}
		_, err := packet.Reply(bytes.ToUpper(packet.Data()))
		return err
	}), append([]server.GroupOption{server.Name("api")}, opts...)...)
	return datagram{s}
}

// bind deliberately knows neither the backend nor the server's state model.
func bind(t *testing.T, e endpoint) string {
	t.Helper()
	t.Cleanup(func() { _ = e.Close() })
	if got := e.BoundAddresses("api"); len(got) != 0 {
		t.Fatalf("premature address %v", got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	defer cancel()
	if err := e.Start(ctx); err != nil {
		t.Fatal(err)
	}
	got := e.BoundAddresses("api")
	if len(got) != 1 || got[0] == local || len(e.BoundAddresses("other")) != 0 {
		t.Fatalf("bound addresses %v", got)
	}
	addr := got[0]
	got[0] = "changed"
	if e.BoundAddresses("api")[0] != addr {
		t.Fatal("address storage escaped the server")
	}
	return addr
}

func drain(t *testing.T, e endpoint) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	defer cancel()
	if err := e.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.BoundAddresses("api"); len(got) != 0 {
		t.Fatalf("advertised stopped sockets %v", got)
	}
}

func dial(t *testing.T, network, addr string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout(network, addr, budget)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := c.SetDeadline(time.Now().Add(budget)); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestStream(t *testing.T) {
	s := newStream(local)
	c := dial(t, "tcp", bind(t, s))
	for _, piece := range []string{"p", "ing"} {
		if n, err := io.WriteString(c, piece); err != nil || n != len(piece) {
			t.Fatalf("write %d: %v", n, err)
		}
	}
	var answer [4]byte
	if _, err := io.ReadFull(c, answer[:]); err != nil || string(answer[:]) != "PING" {
		t.Fatalf("echo %q: %v", answer, err)
	}
	drain(t, s)
}

func TestDatagram(t *testing.T) {
	s := newDatagram(local, server.MaxPacketSize(32))
	c := dial(t, "udp", bind(t, s))
	for _, message := range []string{"p", "ing"} {
		if n, err := io.WriteString(c, message); err != nil || n != len(message) {
			t.Fatalf("write %d: %v", n, err)
		}
		var buf [32]byte
		n, err := c.Read(buf[:])
		if err != nil || !bytes.Equal(buf[:n], bytes.ToUpper([]byte(message))) {
			t.Fatalf("datagram %q: %v", buf[:n], err)
		}
	}
	drain(t, s)
}

func TestInstanceIsolation(t *testing.T) {
	t.Setenv(server.EnvEngine, "portable")
	a := server.New()
	b := server.New(server.WithoutEnvironment())
	defer a.Close()
	defer b.Close()
	if a.State().Override.Source != "environment" || b.State().Override.Raw != "" || b.State().Override.Source != "" {
		t.Fatalf("shared deployment policy: %+v / %+v", a.State().Override, b.State().Override)
	}
}

func TestOptionRefusal(t *testing.T) {
	s := newDatagram(local, server.MaxBodyBytes(512))
	defer s.Close()
	if err := s.Start(t.Context()); !errors.Is(err, server.PacketOptionUnsupported) || len(s.State().Listeners) != 0 {
		t.Fatalf("HTTP option on UDP: %v, listeners %v", err, s.State().Listeners)
	}
	tcp := newStream(local, server.Engine(server.EngineLoop))
	defer tcp.Close()
	if err := tcp.Start(t.Context()); !errors.Is(err, server.EngineUnsupported) || len(tcp.State().Listeners) != 0 {
		t.Fatalf("loop engine accepted a stream handler: %v", err)
	}
}

func TestBindRecovery(t *testing.T) {
	for _, makeEndpoint := range []func(string) endpoint{
		func(addr string) endpoint { return newStream(addr) },
		func(addr string) endpoint { return newDatagram(addr) },
	} {
		owner := makeEndpoint(local)
		addr := bind(t, owner)
		other := makeEndpoint(addr)
		err := other.Start(t.Context())
		_ = other.Close()
		if !errors.Is(err, server.AddressInUse) {
			t.Fatalf("occupied %s: %v", addr, err)
		}
		drain(t, owner)
		next := makeEndpoint(addr)
		if got := bind(t, next); got != addr {
			t.Fatalf("rebound %s, expected %s", got, addr)
		}
		drain(t, next)
	}
}

func TestStartCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, e := range []endpoint{newStream(local), newDatagram(local)} {
		if err := e.Start(ctx); !errors.Is(err, context.Canceled) || len(e.BoundAddresses("api")) != 0 {
			_ = e.Close()
			t.Fatalf("cancelled start: %v", err)
		}
		bind(t, e)
		drain(t, e)
	}
}

func TestShutdownInFlight(t *testing.T) {
	s := server.New(server.WithoutEnvironment())
	entered := make(chan struct{})
	s.Group("api", server.Listen("tcp", local)).HandleFunc(func(ctx context.Context, c server.Conn) error {
		close(entered)
		select {
		case <-server.DrainSignal(ctx):
			_, err := io.WriteString(c, "done")
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	c := dial(t, "tcp", bind(t, s))
	select {
	case <-entered:
	case <-time.After(budget):
		t.Fatal("no active handler")
	}
	drain(t, s)
	b, err := io.ReadAll(c)
	if err != nil || string(b) != "done" {
		t.Fatalf("final response %q: %v", b, err)
	}
}

func TestDeadline(t *testing.T) {
	s := server.New(server.WithoutEnvironment())
	result := make(chan error, 1)
	s.Group("api", server.Listen("tcp", local), server.ReadTimeout(100*time.Millisecond)).HandleFunc(func(_ context.Context, c server.Conn) error {
		var b [1]byte
		_, err := c.Read(b[:])
		result <- err
		return nil
	})
	dial(t, "tcp", bind(t, s))
	select {
	case err := <-result:
		var netErr net.Error
		if !errors.As(err, &netErr) || !netErr.Timeout() {
			t.Fatalf("read: %v", err)
		}
	case <-time.After(budget):
		t.Fatal("unbounded read")
	}
	drain(t, s)
}

func TestPacketDrain(t *testing.T) {
	s := server.New(server.WithoutEnvironment())
	entered, finished := make(chan struct{}), make(chan struct{})
	s.UDP(local, server.PacketHandlerFunc(func(ctx context.Context, _ server.Packet) error {
		close(entered)
		select {
		case <-server.DrainSignal(ctx):
			close(finished)
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}), server.Name("api"))
	c := dial(t, "udp", bind(t, s))
	if _, err := c.Write([]byte("drain")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(budget):
		t.Fatal("no packet handler")
	}
	drain(t, s)
	select {
	case <-finished:
	default:
		t.Fatal("packet handler did not finish on the drain signal")
	}
	drain(t, s)
}

func TestDrainBudget(t *testing.T) {
	for _, network := range []string{"tcp", "udp"} {
		s := server.New(server.WithoutEnvironment())
		entered, release, cancelled := make(chan struct{}), make(chan struct{}), make(chan struct{})
		stuck := func(ctx context.Context) error {
			close(entered)
			if network == "udp" {
				// A callback blocked outside the socket must not stall Shutdown.
				<-release
				if ctx.Err() != nil {
					close(cancelled)
				}
				return ctx.Err()
			}
			<-ctx.Done()
			close(cancelled)
			return ctx.Err()
		}
		if network == "tcp" {
			s.TCP(local, server.HandlerFunc(func(ctx context.Context, _ server.Conn) error { return stuck(ctx) }), server.Name("api"))
		} else {
			s.UDP(local, server.PacketHandlerFunc(func(ctx context.Context, _ server.Packet) error { return stuck(ctx) }), server.Name("api"))
		}
		c := dial(t, network, bind(t, s))
		if _, err := c.Write([]byte("hold")); err != nil {
			t.Fatal(err)
		}
		select {
		case <-entered:
		case <-time.After(budget):
			t.Fatal("handler did not start")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		result := make(chan error, 1)
		go func() { result <- s.Shutdown(ctx) }()
		select {
		case err := <-result:
			close(release)
			cancel()
			if !errors.Is(err, server.DrainTimeout) {
				t.Fatalf("%s shutdown: %v", network, err)
			}
		case <-time.After(budget):
			close(release)
			cancel()
			t.Fatalf("%s shutdown ignored the deadline", network)
		}
		select {
		case <-cancelled:
		case <-time.After(budget):
			t.Fatalf("%s handler never cancelled", network)
		}
		drain(t, s)
	}
}

func TestMultipleListeners(t *testing.T) {
	s := server.New(server.WithoutEnvironment())
	defer s.Close()
	s.Group("api", server.Listen("tcp", local), server.Listen("tcp", local)).HandleFunc(func(context.Context, server.Conn) error { return nil })
	if err := s.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := s.BoundAddresses("api")
	if len(got) != 2 || got[0] == got[1] {
		t.Fatalf("bound addresses %v", got)
	}
	for _, addr := range got {
		dial(t, "tcp", addr)
	}
	drain(t, s)
}

// holdLane pauses startup after TCP has bound but before the UDP reader
// starts. The test can cancel without scheduling sleeps or polling State.
type holdLane struct {
	entered, resume chan struct{}
}

func (h *holdLane) OnStart(int)                                        { close(h.entered); <-h.resume }
func (*holdLane) OnPacket(server.PacketLoopIO, netip.AddrPort, []byte) {}
func (*holdLane) OnBatchEnd(server.PacketLoopIO)                       {}

func TestCancelDuringBind(t *testing.T) {
	s := newStream(local)
	defer s.Close()
	h := &holdLane{make(chan struct{}), make(chan struct{})}
	s.PacketGroup("second", server.Listen("udp4", local)).HandleLoop(h)
	started := make(chan error, 1)
	go func() { started <- s.Start(t.Context()) }()
	select {
	case <-h.entered:
	case err := <-started:
		t.Fatalf("premature Start result: %v", err)
	case <-time.After(budget):
		close(h.resume)
		t.Fatal("second listener not reached")
	}
	state := s.State()
	if len(state.Listeners) != 2 || len(s.BoundAddresses("api")) != 0 {
		close(h.resume)
		t.Fatalf("partial bind: %v", state.Listeners)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := s.Shutdown(ctx)
	close(h.resume)
	if !errors.Is(err, server.DrainTimeout) {
		t.Fatalf("shutdown while binding: %v", err)
	}
	select {
	case err := <-started:
		if !errors.Is(err, context.Canceled) || len(s.BoundAddresses("api")) != 0 {
			t.Fatalf("started after shutdown: %v", err)
		}
	case <-time.After(budget):
		t.Fatal("Start never returned")
	}
	for i, makeEndpoint := range []func(string) endpoint{
		func(addr string) endpoint { return newStream(addr) },
		func(addr string) endpoint { return newDatagram(addr) },
	} {
		addr := state.Listeners[i].Address
		next := makeEndpoint(addr)
		if got := bind(t, next); got != addr {
			t.Fatalf("bound %s, expected %s", got, addr)
		}
		drain(t, next)
	}
}
