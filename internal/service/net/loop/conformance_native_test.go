//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

// Package loop — the conformance suite's backend-neutral cases: the same
// cases on every native backend this binary was told to expect, io_uring and
// epoll on Linux, kqueue on darwin and the BSDs (ADR 0186 §Consequences,
// ADR 0222).
package loop

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	stdnet "net"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// backendCase is one backend the suite runs on.
type backendCase struct {
	name    string
	backend corenet.LoopBackend
}

// probeBackend starts and closes an empty group on b.
func probeBackend(b corenet.LoopBackend) error {
	g, err := Start(Config{Group: "probe", Value: corenet.LoopValue{Backend: b}, Handler: &lineH{}, Log: io.Discard})
	if err != nil {
		return err
	}
	return g.Close()
}

// eachBackend runs fn on every present backend.
func eachBackend(t *testing.T, fn func(t *testing.T, b backendCase)) {
	t.Helper()
	for _, b := range backendsPresent() {
		t.Run(b.name, func(t *testing.T) {
			if err := probeBackend(b.backend); err != nil {
				t.Skipf("%s not present: %v", b.name, err)
			}
			fn(t, b)
		})
	}
}

// lineH answers each newline-terminated line: "BIG n" with n bytes of a
// counting pattern, "CLOSE" by closing, anything else echoed. It consumes
// only whole lines, so a line split across reads exercises the spill.
type lineH struct {
	mu      sync.Mutex
	opens   int
	closes  []error
	refs    []corenet.LoopConnRef
	pending map[corenet.LoopConnRef][]byte
	// onData, when set, runs first on every OnData.
	onData func(io corenet.LoopIO, ref corenet.LoopConnRef, buf []byte)
	// batchEnd, when set, runs at every OnBatchEnd.
	batchEnd func(io corenet.LoopIO)
	// lastIO is the LoopIO of the last callback.
	lastIO corenet.LoopIO
}

func (h *lineH) OnOpen(io corenet.LoopIO, ref corenet.LoopConnRef) {
	h.mu.Lock()
	h.opens++
	h.refs = append(h.refs, ref)
	h.lastIO = io
	h.mu.Unlock()
}

func (h *lineH) OnData(io corenet.LoopIO, ref corenet.LoopConnRef, buf []byte) int {
	if h.onData != nil {
		h.onData(io, ref, buf)
	}
	used := 0
	for {
		i := bytes.IndexByte(buf[used:], '\n')
		if i < 0 {
			return used
		}
		line := buf[used : used+i]
		switch {
		case bytes.HasPrefix(line, []byte("BIG ")):
			n, _ := strconv.Atoi(string(line[4:]))
			h.big(io, ref, n)
		case bytes.Equal(line, []byte("CLOSE")):
			_ = io.Close(ref)
		default:
			// Behind queued output, or refused, the echo joins the queue,
			// so the order holds.
			h.mu.Lock()
			queued := len(h.pending[ref]) > 0
			h.mu.Unlock()
			if queued || io.Write(ref, buf[used:used+i+1]) != nil {
				h.queue(ref, buf[used:used+i+1])
			}
		}
		used += i + 1
	}
}

// queue appends p to ref's queued output.
func (h *lineH) queue(ref corenet.LoopConnRef, p []byte) {
	h.mu.Lock()
	if h.pending == nil {
		h.pending = map[corenet.LoopConnRef][]byte{}
	}
	h.pending[ref] = append(h.pending[ref], p...)
	h.mu.Unlock()
}

// big queues n pattern bytes, writing what fits now and the rest on
// OnWritable.
func (h *lineH) big(io corenet.LoopIO, ref corenet.LoopConnRef, n int) {
	h.mu.Lock()
	if h.pending == nil {
		h.pending = map[corenet.LoopConnRef][]byte{}
	}
	h.pending[ref] = append(h.pending[ref], pattern(n)...)
	h.mu.Unlock()
	h.OnWritable(io, ref)
}

func (h *lineH) OnTimeout(corenet.LoopIO, corenet.LoopConnRef) {}

func (h *lineH) OnWritable(io corenet.LoopIO, ref corenet.LoopConnRef) {
	h.mu.Lock()
	defer h.mu.Unlock()
	rest := h.pending[ref]
	for len(rest) > 0 {
		n := min(len(rest), 64<<10)
		if err := io.Write(ref, rest[:n]); err != nil {
			break
		}
		rest = rest[n:]
	}
	if len(rest) == 0 {
		delete(h.pending, ref)
	} else {
		h.pending[ref] = rest
	}
}

func (h *lineH) OnBatchEnd(io corenet.LoopIO) {
	if h.batchEnd != nil {
		h.batchEnd(io)
	}
}

func (h *lineH) OnClose(_ corenet.LoopIO, ref corenet.LoopConnRef, err error) {
	h.mu.Lock()
	h.closes = append(h.closes, err)
	delete(h.pending, ref)
	h.mu.Unlock()
}

func (h *lineH) counts() (int, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.opens, len(h.closes)
}

// pattern is n bytes counting 0 to 250, so a byte out of place shows.
func pattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

// serve starts a group on b with h, listening on loopback, and returns its
// address. mod adjusts the Config first.
func serve(t testing.TB, b backendCase, h corenet.LoopHandler, mod func(*Config)) (*Group, string) {
	t.Helper()
	fd, addr := listenFD(t)
	cfg := Config{Group: t.Name(), Value: corenet.LoopValue{Backend: b.backend}, Handler: h, Listeners: []Listener{{FD: fd}}, Log: io.Discard}
	if mod != nil {
		mod(&cfg)
	}
	g, err := Start(cfg)
	if err != nil {
		t.Fatalf("Start: %v %v", err, errs.FieldsOf(err))
	}
	t.Cleanup(func() { _ = g.Close() })
	return g, addr
}

// dial connects with a deadline on every operation.
func dial(t *testing.T, addr string) stdnet.Conn {
	t.Helper()
	c, err := stdnet.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// waitFor polls cond for up to five seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestConformance_echoAndPartial pins the basic contract: lines split
// byte by byte across reads come back whole and in order.
func TestConformance_echoAndPartial(t *testing.T) {
	eachBackend(t, func(t *testing.T, b backendCase) {
		h := &lineH{}
		_, addr := serve(t, b, h, nil)
		c := dial(t, addr)
		msg := "hello world\nsecond line\n"
		for i := range len(msg) {
			if _, err := c.Write([]byte{msg[i]}); err != nil {
				t.Fatal(err)
			}
		}
		got := make([]byte, len(msg))
		if _, err := io.ReadFull(c, got); err != nil || string(got) != msg {
			t.Fatalf("echo = %q, %v", got, err)
		}
	})
}

// TestConformance_bigResponse is the short-send and EAGAIN case: a response
// far larger than the socket's send buffer, read slowly, arrives byte-exact
// and in order, and so do the echoes queued behind it.
func TestConformance_bigResponse(t *testing.T) {
	eachBackend(t, func(t *testing.T, b backendCase) {
		bigResponseCase(t, b, nil)
	})
}

// bigResponseCase is TestConformance_bigResponse's exchange on b, with mod
// applied after the case's own OutputCap: send-zc runs it with its row on.
func bigResponseCase(t *testing.T, b backendCase, mod func(*Config)) {
	t.Helper()
	{
		h := &lineH{}
		_, addr := serve(t, b, h, func(c *Config) {
			c.Value.OutputCap = 256 << 10
			if mod != nil {
				mod(c)
			}
		})
		c := dial(t, addr)
		const n = 8 << 20
		if _, err := c.Write([]byte("BIG " + strconv.Itoa(n) + "\nafter\n")); err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReaderSize(c, 1024)
		got := make([]byte, n)
		for off := 0; off < n; {
			k, err := r.Read(got[off:min(n, off+1+off%7919)])
			if err != nil {
				t.Fatal(err)
			}
			off += k
		}
		if !bytes.Equal(got, pattern(n)) {
			t.Fatal("the large response arrived altered or out of order")
		}
		line, err := r.ReadString('\n')
		if err != nil || line != "after\n" {
			t.Fatalf("the echo behind it = %q, %v", line, err)
		}
	}
}

// TestConformance_spillFull pins that a peer sending past SpillCap without a
// newline is closed with LoopSpillFull.
func TestConformance_spillFull(t *testing.T) {
	eachBackend(t, func(t *testing.T, b backendCase) {
		h := &lineH{}
		_, addr := serve(t, b, h, func(c *Config) { c.Value.SpillCap = 8 << 10 })
		c := dial(t, addr)
		_, _ = c.Write(bytes.Repeat([]byte{'x'}, 64<<10))
		waitFor(t, "the spill close", func() bool { _, n := h.counts(); return n == 1 })
		if !errors.Is(h.closes[0], corenet.LoopSpillFull) {
			t.Fatalf("OnClose err = %v", h.closes[0])
		}
	})
}

// TestConformance_closeTargetOnly opens two connections and closes slot 0
// while both are live: only the target closes, the other keeps echoing.
func TestConformance_closeTargetOnly(t *testing.T) {
	eachBackend(t, func(t *testing.T, b backendCase) {
		h := &lineH{}
		g, addr := serve(t, b, h, nil)
		c0 := dial(t, addr)
		c1 := dial(t, addr)
		waitFor(t, "two opens", func() bool { o, _ := h.counts(); return o == 2 })
		_, _ = c0.Write([]byte("CLOSE\n"))
		// The peer must see the end itself, promptly: a socket the kernel
		// keeps after the close would time out here instead.
		_ = c0.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := c0.Read(make([]byte, 1)); !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
			t.Fatalf("the closed connection's peer read %v, want the end of the stream", err)
		}
		_, _ = c1.Write([]byte("alive\n"))
		got := make([]byte, 6)
		_ = c1.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, err := io.ReadFull(c1, got); err != nil || string(got) != "alive\n" {
			t.Fatalf("the other connection = %q, %v\n%s", got, err, dumpGroup(g))
		}
	})
}

// TestConformance_slotReuseStaleWrite closes a connection, lets its slot be
// reused, and writes with the old reference: the write goes nowhere.
func TestConformance_slotReuseStaleWrite(t *testing.T) {
	eachBackend(t, func(t *testing.T, b backendCase) {
		staleWriteCase(t, b, nil)
	})
}

// staleWriteCase is TestConformance_slotReuseStaleWrite's exchange on b,
// with mod applied after the case's own table cap.
func staleWriteCase(t *testing.T, b backendCase, mod func(*Config)) {
	t.Helper()
	{
		h := &lineH{}
		var stale corenet.LoopConnRef
		var staleErr error
		var once sync.Once
		h.onData = func(io corenet.LoopIO, ref corenet.LoopConnRef, buf []byte) {
			h.mu.Lock()
			old := stale
			h.mu.Unlock()
			if bytes.HasPrefix(buf, []byte("probe")) && old.Gen != 0 {
				once.Do(func() {
					err := io.Write(old, []byte("LEAK\n"))
					h.mu.Lock()
					staleErr = err
					h.mu.Unlock()
				})
			}
		}
		_, addr := serve(t, b, h, func(c *Config) {
			c.tableCap = 1
			if mod != nil {
				mod(c)
			}
		})
		c0 := dial(t, addr)
		waitFor(t, "the first open", func() bool { o, _ := h.counts(); return o == 1 })
		h.mu.Lock()
		stale = h.refs[0]
		h.mu.Unlock()
		_, _ = c0.Write([]byte("CLOSE\n"))
		waitFor(t, "the first close", func() bool { _, n := h.counts(); return n == 1 })
		c1 := dial(t, addr)
		waitFor(t, "the reuse", func() bool { o, _ := h.counts(); return o == 2 })
		h.mu.Lock()
		reused := h.refs[1]
		h.mu.Unlock()
		if reused.Slot != stale.Slot || reused.Gen == stale.Gen {
			t.Fatalf("slot %d gen %d, then slot %d gen %d", stale.Slot, stale.Gen, reused.Slot, reused.Gen)
		}
		_, _ = c1.Write([]byte("probe\n"))
		got := make([]byte, 6)
		if _, err := io.ReadFull(c1, got); err != nil || string(got) != "probe\n" {
			t.Fatalf("got %q, %v: the stale write reached the new connection", got, err)
		}
		h.mu.Lock()
		got2 := staleErr
		h.mu.Unlock()
		if !errors.Is(got2, corenet.LoopStaleRef) {
			t.Fatalf("stale Write = %v", got2)
		}
	}
}

// TestConformance_tinyTable fills a table of 2 slots. The two served keep
// working. epoll and kqueue accept a third and close it, counted; io_uring stops
// accepting at a full table, so the third waits in the listen queue and is
// served once a close makes room.
func TestConformance_tinyTable(t *testing.T) {
	eachBackend(t, func(t *testing.T, b backendCase) {
		h := &lineH{}
		g, addr := serve(t, b, h, func(c *Config) { c.tableCap = 2 })
		a, bb := dial(t, addr), dial(t, addr)
		waitFor(t, "two opens", func() bool { o, _ := h.counts(); return o == 2 })
		c := dial(t, addr)
		for _, x := range []stdnet.Conn{a, bb} {
			_, _ = x.Write([]byte("ok\n"))
			got := make([]byte, 3)
			if _, err := io.ReadFull(x, got); err != nil {
				t.Fatal(err)
			}
		}
		//: the readiness pollers refuse at the accept: epoll, and kqueue whose
		//: driver mirrors epoll's (ADR 0222 §D3) — a full table closes the
		//: accepted descriptor and counts it (kqueueLoop.admit). io_uring
		//: alone leaves the connection in the listen queue until a slot frees.
		if b.backend == corenet.LoopBackendEpoll || b.backend == corenet.LoopBackendKqueue {
			if _, err := c.Read(make([]byte, 1)); err == nil {
				t.Fatal("a connection past the table was served")
			}
			if g.Rejected() == 0 {
				t.Fatal("the refused connection was not counted")
			}
			return
		}
		_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		_, _ = c.Write([]byte("third\n"))
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Fatal("a connection past the table was served while it was full")
		}
		_ = a.Close()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		got := make([]byte, 6)
		if _, err := io.ReadFull(c, got); err != nil || string(got) != "third\n" {
			t.Fatalf("the third connection after a close = %q, %v", got, err)
		}
	})
}

// TestConformance_maxConns pins LimitsValue.MaxConns: accepted and closed,
// the refused peer reading its end at once. On io_uring's direct descriptors
// the close alone left the refused peer without one — the file put only once
// the open connection's multishot recv ended —, and its read ran to its own
// deadline, 20 s of the suite's shard (#1439); a timeout is no refusal.
func TestConformance_maxConns(t *testing.T) {
	eachBackend(t, func(t *testing.T, b backendCase) {
		h := &lineH{}
		g, addr := serve(t, b, h, func(c *Config) { c.MaxConns = 1 })
		dial(t, addr)
		waitFor(t, "one open", func() bool { o, _ := h.counts(); return o == 1 })
		c := dial(t, addr)
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, err := c.Read(make([]byte, 1))
		if err == nil {
			t.Fatal("a connection past MaxConns was served")
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal("a connection past MaxConns read no end in 5 s: refused, its peer was never told")
		}
		waitFor(t, "the rejection", func() bool { return g.Rejected() == 1 })
	})
}

// idleClockH records the batch times at which the loop admits and closes
// the single silent connection. The loop can admit it before Dial returns,
// and the client may be scheduled long after either event.
type idleClockH struct {
	lineH
	opened, closed time.Duration
}

func (h *idleClockH) OnOpen(lio corenet.LoopIO, ref corenet.LoopConnRef) {
	h.opened = lio.(*loop).started
	h.lineH.OnOpen(lio, ref)
}

func (h *idleClockH) OnClose(lio corenet.LoopIO, ref corenet.LoopConnRef, err error) {
	h.closed = lio.(*loop).started
	h.lineH.OnClose(lio, ref, err)
}

// TestConformance_idle pins the idle bound and the deadline error on close.
func TestConformance_idle(t *testing.T) {
	eachBackend(t, func(t *testing.T, b backendCase) {
		const idle = 100 * time.Millisecond
		h := &idleClockH{}
		_, addr := serve(t, b, h, func(c *Config) { c.IdleTimeout = idle })
		c := dial(t, addr)
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Fatal("read data from an idle connection")
		} else if errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal("the client's read deadline expired before the peer closed")
		}
		waitFor(t, "one open and close", func() bool { o, n := h.counts(); return o == 1 && n == 1 })
		// The idle timer counts from the start of the accepting 10 ms tick.
		if d := h.closed - h.opened; d < 90*time.Millisecond {
			t.Fatalf("closed after %v, before its idle bound", d)
		}
		if !errors.Is(h.closes[0], os.ErrDeadlineExceeded) {
			t.Fatalf("OnClose err = %v", h.closes[0])
		}
	})
}

// TestConformance_postExactlyOnce posts from many goroutines while the loop
// serves traffic: every operation runs once, on the loop.
func TestConformance_postExactlyOnce(t *testing.T) {
	eachBackend(t, func(t *testing.T, b backendCase) {
		h := &lineH{}
		g, addr := serve(t, b, h, nil)
		c := dial(t, addr)
		waitFor(t, "an open", func() bool { o, _ := h.counts(); return o == 1 })
		const n = 20000
		var ran [n]int32
		var mu sync.Mutex
		op := func(_ corenet.LoopIO, arg uintptr) { mu.Lock(); ran[arg]++; mu.Unlock() }
		io := g.loops[0]
		var wg sync.WaitGroup
		for p := range 8 {
			wg.Go(func() {
				for i := p; i < n; i += 8 {
					for io.Post(op, uintptr(i)) != nil {
						time.Sleep(10 * time.Microsecond)
					}
				}
			})
		}
		for range 50 {
			_, _ = c.Write([]byte("x\n"))
			_, _ = c.Read(make([]byte, 2))
		}
		wg.Wait()
		waitFor(t, "every post", func() bool {
			mu.Lock()
			defer mu.Unlock()
			for i := range ran {
				if ran[i] != 1 {
					return false
				}
			}
			return true
		})
	})
}

// TestConformance_shutdownRace drains from another goroutine while clients
// talk, under the race detector: no fd leak, every connection closed.
func TestConformance_shutdownRace(t *testing.T) {
	eachBackend(t, func(t *testing.T, b backendCase) {
		before := countFDs(t)
		h := &lineH{}
		g, addr := serve(t, b, h, nil)
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				c, err := stdnet.DialTimeout("tcp", addr, time.Second)
				if err != nil {
					return
				}
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(3 * time.Second))
				for range 50 {
					if _, err := c.Write([]byte("ping\n")); err != nil {
						return
					}
					if _, err := c.Read(make([]byte, 5)); err != nil {
						return
					}
				}
			})
		}
		time.Sleep(20 * time.Millisecond)
		done := make(chan error, 1)
		go func() {
			ctx, cancel := contextWithTimeout(2 * time.Second)
			defer cancel()
			done <- g.Shutdown(ctx)
		}()
		wg.Wait()
		<-done
		o, cl := h.counts()
		if o != cl {
			t.Fatalf("%d opened, %d closed", o, cl)
		}
		waitFor(t, "every descriptor back", func() bool { return countFDs(t) <= before })
	})
}

// contextWithTimeout is context.WithTimeout from the background.
func contextWithTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}

// io2ReadFull is io.ReadFull, named apart from the LoopIO variables.
func io2ReadFull(r io.Reader, b []byte) (int, error) { return io.ReadFull(r, b) }

// dumpOut receives dumpGroup's snapshot, taken on the loop's own thread.
var dumpOut = make(chan string, 1)

// dumpGroup snapshots every slot of the group's first loop from its own
// thread, through Post, for a failure message.
func dumpGroup(g *Group) string {
	lp := g.loops[0]
	op := func(_ corenet.LoopIO, _ uintptr) {
		var b strings.Builder
		for _, r := range lp.rings {
			fmt.Fprintf(&b, "ring %d live=%d free=%v\n", r.index, r.live, r.free)
			for s := range r.conns {
				c := &r.conns[s]
				fmt.Fprintf(&b, "  slot %d gen=%d state=%d flags=%#x fd=%d ops=%d spill=%+v out=%+v flight=%+v\n",
					s, c.gen, c.state, c.flags, c.fd, c.ops, c.spill, c.out, c.flight)
			}
		}
		fmt.Fprintf(&b, "state: %+v", g.State())
		dumpOut <- b.String()
	}
	if err := lp.post.post(op, 0); err != nil {
		return "dump: " + err.Error()
	}
	select {
	case s := <-dumpOut:
		return s
	case <-time.After(2 * time.Second):
		return "dump: the loop did not run the post within 2 s"
	}
}

// echo writes line on c and requires it back.
func echo(t *testing.T, c stdnet.Conn, line string) {
	t.Helper()
	_, _ = c.Write([]byte(line))
	got := make([]byte, len(line))
	if _, err := io.ReadFull(c, got); err != nil || string(got) != line {
		t.Fatalf("echo = %q, %v", got, err)
	}
}

// resetClose closes conns with a reset (SO_LINGER 0) rather than a FIN:
// neither end keeps a TIME_WAIT socket, and the connection-tracking entry a
// netfilter host keeps for each lives seconds (CLOSE) rather than two
// minutes (TIME_WAIT). The suite's tests of tens of thousands of
// connections, closed by FIN, held a hundred thousand of a runner's 262 144
// conntrack entries, and server's suite, which go test runs beside this one,
// filled the rest: every new loopback flow was refused, a datagram lane's
// send failing with EPERM (#1377). A client that read the server's end
// closes so too: the server, which closed first, would otherwise keep the
// TIME_WAIT, a 4-tuple held for a minute (30 s on macOS, out of 16 384
// ephemeral ports) — the drain tests of a thousand connections each ran a
// macOS runner's range out (#1430). It lives here, on every native platform,
// not beside the stop tests, because loop_memory_test compiles this file and
// not theirs.
func resetClose(conns []stdnet.Conn) {
	for _, c := range conns {
		//: a slot a failed dial left empty.
		if c == nil {
			continue
		}
		//: a connection that is not TCP is closed as it is.
		if tc, ok := c.(*stdnet.TCPConn); ok {
			_ = tc.SetLinger(0)
		}
		_ = c.Close()
	}
}

// echoThenEnd reads want then the end of the stream from c, and says what
// went wrong: empty when the echo came whole and the end was a clean one.
func echoThenEnd(c stdnet.Conn, want string) string {
	got := make([]byte, len(want))
	if _, err := io.ReadFull(c, got); err != nil {
		return "echo: " + err.Error()
	}
	if !bytes.Equal(got, []byte(want)) {
		return "echo " + string(got)
	}
	rest, err := io.ReadAll(c)
	switch {
	case errors.Is(err, syscall.ECONNRESET):
		return "reset after the echo"
	case err != nil:
		return "end: " + err.Error()
	case len(rest) > 0:
		return "bytes past the echo: " + string(rest)
	}
	return ""
}

// shutdownServes shuts g down and requires every one of conns to read its
// echo of "q\n", c0 the end alone, each then ended cleanly, and Shutdown to
// return within its budget.
func shutdownServes(t *testing.T, g *Group, conns []stdnet.Conn, c0 stdnet.Conn) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		done <- g.Shutdown(ctx)
	}()
	var wg sync.WaitGroup
	failures := make(chan string, len(conns)+1)
	//: each client reads its echo, then the end.
	for i, c := range conns {
		wg.Go(func() {
			msg := echoThenEnd(c, "q\n")
			resetClose([]stdnet.Conn{c})
			//: cut short.
			if msg != "" {
				failures <- msg + " (#" + strconv.Itoa(i) + ")"
			}
		})
	}
	wg.Go(func() {
		msg := echoThenEnd(c0, "")
		resetClose([]stdnet.Conn{c0})
		//: cut short.
		if msg != "" {
			failures <- msg + " (the warm one)"
		}
	})
	wg.Wait()
	close(failures)
	var all []string
	//: every failure, in arrival order.
	for f := range failures {
		all = append(all, f)
	}
	//: an unread request closed as silence.
	if len(all) > 0 {
		t.Fatalf("%d of %d connections cut short: %v", len(all), len(conns)+1, all[:min(len(all), 8)])
	}
	//: the drain ended within its budget.
	if err := <-done; err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}
