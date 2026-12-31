// Package server — a stop that meets Start before it has returned: from a
// callback Start itself is running, from another goroutine between two
// sockets, and while one socket is being opened.
package server

import (
	"context"
	"errors"
	stdnet "net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/internal/service/net/loop"
)

// startupBudget bounds every wait of this file: a stop that hangs fails its
// test instead of holding the suite.
const startupBudget time.Duration = 10 * time.Second

// hookedPackets is a datagram loop handler whose OnStart runs a hook.
type hookedPackets struct {
	laneEcho
	hook func()
}

// OnStart implements corenet.LoopStarter.
func (h *hookedPackets) OnStart(int) { h.hook() }

// hookedStream is a stream loop handler whose OnStart runs a hook.
type hookedStream struct {
	loopLineH
	hook func()
}

// OnStart implements corenet.LoopStarter.
func (h *hookedStream) OnStart(int) { h.hook() }

// hookedLayer is a loop middleware's layer whose OnStart runs a hook.
type hookedLayer struct {
	corenet.LoopLayer
	hook func()
}

// OnStart implements corenet.LoopStarter.
func (l *hookedLayer) OnStart(lanes int) {
	l.hook()
	l.LoopLayer.OnStart(lanes)
}

// stopKinds are the two ways to stop a server with no deadline.
var stopKinds = map[string]func(*Server) error{
	"Close":    (*Server).Close,
	"Shutdown": func(s *Server) error { return s.Shutdown(context.Background()) },
}

// hookedServer declares a TCP group, then a group of the named kind whose
// OnStart runs hook.
func hookedServer(kind string, hook func(*Server)) *Server {
	srv := newServer(envOf(nil))
	srv.Group("api", Listen("tcp", "127.0.0.1:0")).HandleFunc(noopConn)
	run := func() { hook(srv) }
	//: the lanes of a datagram group, or a stream loop group.
	if kind == "packet lanes" {
		srv.PacketGroup("second", Listen("udp4", "127.0.0.1:0")).HandleLoop(&hookedPackets{hook: run})
	} else {
		srv.Group("second", Listen("tcp", "127.0.0.1:0")).HandleLoop(&hookedStream{hook: run})
	}
	return srv
}

// errHung is what within reports for a call that did not return.
var errHung = errors.New("the call never returned")

// within runs f and returns its error, or errHung once budget is spent.
//
// Goroutine lifecycle: one goroutine runs f; it outlives the call only when f
// hangs, which every caller reports as the failure under test.
func within(budget time.Duration, f func() error) error {
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(budget):
		return errHung
	}
}

// startWithin runs Start and returns its error, failing when it hangs. Its
// budget outlasts two of a stop's, so a hung stop is what is reported.
func startWithin(t *testing.T, srv *Server) error {
	t.Helper()
	err := within(3*startupBudget, func() error { return srv.Start(context.Background()) })
	if errors.Is(err, errHung) {
		t.Fatal("Start never returned")
	}
	return err
}

// portsHeld binds every address rows names again and returns the refusals.
func portsHeld(rows []corenet.ListenerStateValue) []string {
	var held []string
	for _, row := range rows {
		var c interface{ Close() error }
		var err error
		if strings.HasPrefix(row.Network, "udp") {
			c, err = stdnet.ListenPacket(row.Network, row.Address)
		} else {
			c, err = stdnet.Listen(row.Network, row.Address)
		}
		if err != nil {
			held = append(held, err.Error())
			continue
		}
		swallowErr(c.Close())
	}
	return held
}

// checkRetired fails unless a stopped start left nothing behind: no address
// published, no serving phase, no stall watcher, and no second Start.
func checkRetired(t *testing.T, srv *Server) {
	t.Helper()
	if got := srv.BoundAddresses("api"); len(got) != 0 {
		t.Errorf("BoundAddresses = %v after the stop", got)
	}
	if got := srv.State().Phase; got != corenet.PhaseStopped {
		t.Errorf("phase = %v, want stopped", got)
	}
	srv.mu.RLock()
	daemon := srv.stall.daemon
	srv.mu.RUnlock()
	if daemon != nil {
		select {
		case <-daemon.Done():
		case <-time.After(startupBudget):
			t.Error("the stall watcher outlived the stop")
		}
	}
	if err := startWithin(t, srv); !errs.HasCode(err, corenet.CodeAlreadyStarted) {
		t.Errorf("second Start = %v, want ALREADY_STARTED", err)
	}
}

// TestStopInsideOnStart pins that a stop called by the callback Start is
// running returns, with every socket released before the callback does, and
// that no lane or engine is started afterwards.
func TestStopInsideOnStart(t *testing.T) {
	type tc struct {
		kind string
		stop string
	}
	tests := []tc{
		{kind: "packet lanes", stop: "Close"},
		{kind: "packet lanes", stop: "Shutdown"},
		{kind: "stream loop", stop: "Close"},
		{kind: "stream loop", stop: "Shutdown"},
	}
	runCase := func(t *testing.T, c tc) {
		t.Helper()
		var rows []corenet.ListenerStateValue
		var held []string
		var stopErr error
		var phase corenet.Phase
		srv := hookedServer(c.kind, func(s *Server) {
			rows = s.State().Listeners
			//: a stop that hangs lets the callback go, so the test can end.
			stopErr = within(startupBudget, func() error { return stopKinds[c.stop](s) })
			held, phase = portsHeld(rows), s.State().Phase
		})
		var lanes atomic.Int32
		srv.startLane = func(*Server, *boundPacketConn, *PacketGroup) (loop.PacketLane, error) {
			lanes.Add(1)
			return nil, errs.Wrap(corenet.LoopBackendUnavailable, errs.WrapParams{})
		}

		err := startWithin(t, srv)

		if stopErr != nil {
			t.Errorf("%s inside OnStart = %v, want nil", c.stop, stopErr)
		}
		if len(rows) != 2 || len(held) != 0 {
			t.Errorf("%d listeners were open, still held before OnStart returned: %v", len(rows), held)
		}
		if phase != corenet.PhaseStopped {
			t.Errorf("phase = %v inside OnStart after the stop", phase)
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Start = %v, want the cancelled startup", err)
		}
		if n, engines := lanes.Load(), len(srv.State().Loops); n != 0 || engines != 0 {
			t.Errorf("%d lanes and %d engines started after the stop", n, engines)
		}
		checkRetired(t, srv)
	}
	for _, c := range tests {
		t.Run(c.kind+"/"+c.stop, func(t *testing.T) { runCase(t, c) })
	}
}

// TestStopInsideOnStart_directly calls the stop on Start's own goroutine, as a
// handler does, with an ended context: the budget is reported, nothing hangs.
func TestStopInsideOnStart_directly(t *testing.T) {
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	for _, kind := range []string{"packet lanes", "stream loop"} {
		t.Run(kind, func(t *testing.T) {
			var overrun, closed error
			var held []string
			srv := hookedServer(kind, func(s *Server) {
				rows := s.State().Listeners
				overrun = s.Shutdown(ended)
				closed = s.Close()
				held = portsHeld(rows)
			})
			if err := startWithin(t, srv); !errors.Is(err, context.Canceled) {
				t.Errorf("Start = %v, want the cancelled startup", err)
			}
			if !errs.HasCode(overrun, corenet.CodeDrainTimeout) || closed != nil || len(held) != 0 {
				t.Errorf("Shutdown = %v, Close = %v, held %v", overrun, closed, held)
			}
			checkRetired(t, srv)
		})
	}
}

// TestStopWhileOnStartIsHeld pins that a stop from another goroutine does not
// wait for the callback: the ports are free while OnStart still runs.
func TestStopWhileOnStartIsHeld(t *testing.T) {
	for _, kind := range []string{"packet lanes", "stream loop"} {
		for name, stop := range stopKinds {
			t.Run(kind+"/"+name, func(t *testing.T) {
				entered, resume := make(chan struct{}), make(chan struct{})
				srv := hookedServer(kind, func(*Server) {
					close(entered)
					<-resume
				})
				started := make(chan error, 1)
				go func() { started <- srv.Start(context.Background()) }()
				select {
				case <-entered:
				case <-time.After(startupBudget):
					t.Fatal("OnStart never ran")
				}
				err := within(startupBudget, func() error { return stop(srv) })
				held := portsHeld(srv.State().Listeners)
				close(resume)
				if err != nil || len(held) != 0 {
					t.Errorf("%s = %v, ports still held: %v", name, err, held)
				}
				select {
				case err := <-started:
					if !errors.Is(err, context.Canceled) {
						t.Errorf("Start = %v, want the cancelled startup", err)
					}
				case <-time.After(startupBudget):
					t.Fatal("Start never returned")
				}
				checkRetired(t, srv)
			})
		}
	}
}

// TestStopsAreConcurrentDuringOnStart runs many stops at once inside OnStart,
// and more that cross its return.
func TestStopsAreConcurrentDuringOnStart(t *testing.T) {
	for _, kind := range []string{"packet lanes", "stream loop"} {
		t.Run(kind, func(t *testing.T) {
			var inside, across sync.WaitGroup
			var binding sync.Mutex
			var held []string
			var hung error
			wait := func(g *sync.WaitGroup) error {
				return within(startupBudget, func() error { g.Wait(); return nil })
			}
			srv := hookedServer(kind, func(s *Server) {
				rows := s.State().Listeners
				for range 4 {
					for _, stop := range stopKinds {
						inside.Go(func() {
							swallowErr(stop(s))
							//: each stop's own return frees the ports; one
							//: check at a time, since each binds them.
							binding.Lock()
							defer binding.Unlock()
							held = append(held, portsHeld(rows)...)
						})
						across.Go(func() { swallowErr(stop(s)) })
					}
				}
				hung = wait(&inside)
			})
			err := startWithin(t, srv)
			if after := wait(&across); hung != nil || after != nil {
				t.Fatalf("stops inside OnStart: %v, across its return: %v", hung, after)
			}
			if !errors.Is(err, context.Canceled) || len(held) != 0 {
				t.Errorf("Start = %v, ports still held: %v", err, held)
			}
			checkRetired(t, srv)
		})
	}
}

// TestStopInsideTheChainProbe pins the same for the OnStart Start sends
// through a loop middleware while it judges the group, before any bind.
func TestStopInsideTheChainProbe(t *testing.T) {
	for name, stop := range stopKinds {
		t.Run(name, func(t *testing.T) {
			var once sync.Once
			var stopErr error
			srv := newServer(envOf(nil))
			srv.Group("api", Listen("tcp", "127.0.0.1:0")).UseLoop(func(next corenet.LoopHandler) corenet.LoopHandler {
				return &hookedLayer{LoopLayer: corenet.NewLoopLayer(next), hook: func() {
					once.Do(func() { stopErr = within(startupBudget, func() error { return stop(srv) }) })
				}}
			}).HandleLoop(&loopLineH{})
			err := startWithin(t, srv)
			if stopErr != nil {
				t.Fatalf("%s inside the probe's OnStart = %v, want nil", name, stopErr)
			}
			if !errors.Is(err, context.Canceled) || len(srv.State().Listeners) != 0 {
				t.Errorf("Start = %v, listeners %v", err, srv.State().Listeners)
			}
			checkRetired(t, srv)
		})
	}
}

// TestRefusedGroupLeavesTheServerNew pins that a group refused at Start keeps
// the server startable: the refusal is repeated, never ALREADY_STARTED.
func TestRefusedGroupLeavesTheServerNew(t *testing.T) {
	srv := newServer(envOf(nil))
	srv.Group("api", Listen("tcp", "127.0.0.1:0"), Loop(corenet.LoopValue{})).HandleFunc(noopConn)
	for range 2 {
		if err := startWithin(t, srv); !errs.HasCode(err, corenet.CodeLoopOptionUnsupported) {
			t.Fatalf("Start = %v, want LOOP_OPTION_UNSUPPORTED", err)
		}
		if got := srv.State().Phase; got != corenet.PhaseNew {
			t.Fatalf("phase = %v after a refusal, want new", got)
		}
	}
	if err := srv.Shutdown(t.Context()); err != nil {
		t.Errorf("Shutdown = %v, want nil", err)
	}
}

// TestCloseBetweenSockets closes from another goroutine once Start has bound a
// given number of listeners: on return every port is free, a socket, an engine
// or a lane that was being opened included, and nothing registers later.
func TestCloseBetweenSockets(t *testing.T) {
	const each = 3
	//: the loop groups leave io_uring out: the kernel lets go of a closed
	//: ring's listeners a little after the close, a serving server's included,
	//: so their port is not promised free at that instant. The lanes keep it.
	backends := loopBackends()
	native := Loop(corenet.LoopValue{Backend: backends[len(backends)/2]})
	for after := range 3*each + 1 {
		srv := newServer(envOf(nil))
		for range each {
			n := string(rune('a' + len(srv.byName)))
			srv.Group("api"+n, Listen("tcp", "127.0.0.1:0")).HandleFunc(noopConn)
			srv.Group("loop"+n, Listen("tcp", "127.0.0.1:0"), native).HandleLoop(&loopLineH{})
			srv.PacketGroup("lane"+n, Listen("udp4", "127.0.0.1:0")).HandleLoop(&laneEcho{})
		}
		started := make(chan error, 1)
		go func() { started <- srv.Start(context.Background()) }()
		deadline := time.Now().Add(startupBudget)
		for len(srv.State().Listeners) < after || srv.State().Phase == corenet.PhaseNew {
			if time.Now().After(deadline) {
				t.Fatalf("Start never bound %d listeners", after)
			}
			runtime.Gosched()
		}
		if err := within(startupBudget, srv.Close); err != nil {
			t.Fatalf("Close = %v after %d listeners", err, after)
		}
		rows := srv.State().Listeners
		if held := portsHeld(rows); len(held) != 0 {
			t.Errorf("after %d listeners, Close returned with ports held: %v", after, held)
		}
		select {
		//: Start may have won: every listener bound, then closed.
		case err := <-started:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("Start = %v, want the cancelled startup", err)
			}
		case <-time.After(startupBudget):
			t.Fatal("Start never returned")
		}
		if got := len(srv.State().Listeners); got != len(rows) {
			t.Errorf("%d listeners registered after Close", got-len(rows))
		}
		checkRetired(t, srv)
	}
}

// TestCloseWaitsForTheSocketBeingOpened holds Start in the port lookup of an
// open: Close cancels it, and returns only once that open is over.
func TestCloseWaitsForTheSocketBeingOpened(t *testing.T) {
	original := lookupPort
	t.Cleanup(func() { lookupPort = original })
	entered := make(chan struct{})
	var once sync.Once
	var left atomic.Bool
	lookupPort = func(ctx context.Context, _, _ string) (int, error) {
		once.Do(func() { close(entered) })
		<-ctx.Done()
		left.Store(true)
		return 0, ctx.Err()
	}
	srv := newServer(envOf(nil))
	srv.Group("api", Listen("tcp", "127.0.0.1:0"), Shards(2)).HandleFunc(noopConn)
	started := make(chan error, 1)
	go func() { started <- srv.Start(context.Background()) }()
	select {
	case <-entered:
	case err := <-started:
		//: a platform with no SO_REUSEPORT opens one socket and looks nothing up.
		swallowErr(srv.Close())
		t.Skipf("no port lookup on this platform: %v", err)
	case <-time.After(startupBudget):
		t.Fatal("the lookup never ran")
	}
	if err := within(startupBudget, srv.Close); err != nil {
		t.Fatalf("Close = %v", err)
	}
	if !left.Load() {
		t.Error("Close returned while the socket was still being opened")
	}
	select {
	case err := <-started:
		if err == nil {
			t.Error("Start succeeded after Close")
		}
	case <-time.After(startupBudget):
		t.Fatal("Start never returned")
	}
	checkRetired(t, srv)
}

// lateLane is an io_uring lane that starts as the server is stopped.
type lateLane struct {
	once sync.Once
	done chan struct{}
}

func (l *lateLane) Handover()             { l.Stop() }
func (l *lateLane) Stop()                 { l.once.Do(func() { close(l.done) }) }
func (l *lateLane) Done() <-chan struct{} { return l.done }

// TestCloseStopsALaneStartedMeanwhile pins that a lane whose start crossed the
// stop is stopped before Close returns: it holds a descriptor of the socket.
func TestCloseStopsALaneStartedMeanwhile(t *testing.T) {
	srv := newServer(envOf(nil))
	srv.PacketGroup("api", Listen("udp4", "127.0.0.1:0")).HandleLoop(&laneEcho{})
	lane := &lateLane{done: make(chan struct{})}
	closed := make(chan bool, 1)
	srv.startLane = func(s *Server, _ *boundPacketConn, _ *PacketGroup) (loop.PacketLane, error) {
		go func() {
			swallowErr(s.Close())
			select {
			case <-lane.done:
				closed <- true
			default:
				closed <- false
			}
		}()
		//: the stop is in: the phase left starting while the lane still starts.
		deadline := time.Now().Add(startupBudget)
		for s.State().Phase == corenet.PhaseStarting && time.Now().Before(deadline) {
			runtime.Gosched()
		}
		return lane, nil
	}
	if err := startWithin(t, srv); !errors.Is(err, context.Canceled) {
		t.Errorf("Start = %v, want the cancelled startup", err)
	}
	select {
	case stopped := <-closed:
		if !stopped {
			t.Error("Close returned with the lane still running")
		}
	case <-time.After(startupBudget):
		t.Fatal("Close never returned")
	}
	checkRetired(t, srv)
}

// slowSocket is a datagram socket whose close takes a while.
type slowSocket struct {
	stdnet.PacketConn
	entered chan struct{}
	closed  atomic.Bool
}

// Close says it began, then lets every other goroutine run before it ends.
func (c *slowSocket) Close() error {
	close(c.entered)
	for range 1000 {
		runtime.Gosched()
	}
	c.closed.Store(true)
	return nil
}

// TestSecondStopWaitsForTheFirstsSockets pins that a stop finding the sockets
// already taken, by Start's rollback or another stop, returns once they are
// closed: a lane's socket like any other.
func TestSecondStopWaitsForTheFirstsSockets(t *testing.T) {
	for _, lane := range []loop.PacketLane{nil, &lateLane{done: make(chan struct{})}} {
		srv := newServer(envOf(nil))
		socket := &slowSocket{entered: make(chan struct{})}
		srv.packetConns = []*boundPacketConn{{pc: socket, lane: lane}}
		go srv.closeListeners()
		select {
		case <-socket.entered:
		case <-time.After(startupBudget):
			t.Fatal("the first stop never closed the socket")
		}
		srv.closeListeners()
		if !socket.closed.Load() {
			t.Errorf("the second stop returned before the socket was closed (lane %v)", lane != nil)
		}
	}
}
