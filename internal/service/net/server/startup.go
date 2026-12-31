package server

import (
	"context"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// startupState is what a running Start shares with the stop that interrupts
// it. Server.mu guards it, and it is zero while no Start runs.
//
// The rule it carries: a stop closes what is registered itself, and waits for
// Start only while a socket is being opened. Everything else Start does may be
// a callback of the consumer's — which may be the very caller of the stop — so
// it is never waited for.
type startupState struct {
	// done is closed when Start returns; nil while no Start runs.
	done <-chan struct{}
	// abort cancels the binds; the stop that takes it calls it.
	abort context.CancelFunc
	// opening is closed once the socket being opened is registered or closed
	// again; nil between two sockets.
	opening <-chan struct{}
}

// stopping reports whether a stop has begun: nothing registers any more. The
// caller holds s.mu.
func (s *Server) stopping() bool {
	phase := corenet.Phase(s.phase.Load())
	//: a drain, or a server retired.
	return phase == corenet.PhaseDraining || phase == corenet.PhaseStopped
}

// register runs add under s.mu unless a stop has begun, and reports whether it
// ran. A listener, its reader and its inFlight token enter together, so a stop
// takes all of them or none, and Start adds no token once a stop may wait.
func (s *Server) register(add func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	//: the stop took its list already: whoever opened the socket closes it.
	if s.stopping() {
		//: nothing added.
		return false
	}
	add()
	//: a stop from here on finds it.
	return true
}

// opens runs open, which opens a socket — or hands a duplicate of one to an
// engine or a lane — and registers it or closes it again. A concurrent stop
// waits for its end, so open calls nothing of the consumer's on this goroutine
// and ends soon after the startup's context does. Once a stop has begun, open
// does not run.
func (s *Server) opens(open func() error) error {
	opening := make(chan struct{})
	//: a stop came first.
	if !s.register(func() { s.startup.opening = opening }) {
		//: nothing opened.
		return context.Canceled
	}
	defer func() {
		s.mu.Lock()
		s.startup.opening = nil
		s.mu.Unlock()
		close(opening)
	}()
	//: registered, or closed again.
	return open()
}

// interrupted returns context.Canceled once a stop has begun: read after each
// callback, before anything it was told of is started.
func (s *Server) interrupted() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	//: the callback, or anybody meanwhile, stopped the server.
	if s.stopping() {
		//: Start unwinds.
		return context.Canceled
	}
	//: still starting.
	return nil
}

// publish makes a startup that bound everything visible, unless a stop or the
// caller's context came first. The stall watcher is armed in the same section,
// so a stop finds it or it is never started.
func (s *Server) publish(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	//: a stop won: the phase is its own.
	if s.stopping() {
		//: Start unwinds.
		return context.Canceled
	}
	//: the caller gave up during the last bind.
	if err := ctx.Err(); err != nil {
		//: Start unwinds.
		return err
	}
	s.startStallWatch()
	s.startup = startupState{}
	s.phase.Store(uint32(corenet.PhaseServing))
	//: serving.
	return nil
}

// withdrawStart takes back a Start refused before any bind, so the server can
// be started again; one a stop interrupted stays stopped.
func (s *Server) withdrawStart() {
	s.mu.Lock()
	cancel := s.stop
	//: nobody stopped it meanwhile.
	if !s.stopping() {
		s.phase.Store(uint32(corenet.PhaseNew))
		s.startup = startupState{}
		s.stop, s.runCtx = nil, context.Background()
	}
	s.mu.Unlock()
	cancel()
}

// endStartup says Start has returned. A startup published or withdrawn already
// left the state, which may be a later Start's by now.
func (s *Server) endStartup(done chan struct{}) {
	s.mu.Lock()
	//: still this Start's.
	if s.startup.done == done {
		s.startup = startupState{}
	}
	s.mu.Unlock()
	close(done)
}

// interruptStart orders a stop against startup. A Start still running is
// retired at once: the phase leaves starting, so it can neither register nor
// publish, and the caller owns what it had registered. hard retires a server
// never started too.
func (s *Server) interruptStart(hard bool) (phase corenet.Phase, starting startupState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	phase = corenet.Phase(s.phase.Load())
	//: no Start is running.
	if s.startup.done == nil {
		//: an immediate close before Start permanently retires the instance.
		if hard && phase == corenet.PhaseNew {
			s.phase.Store(uint32(corenet.PhaseStopped))
		}
		//: the registered readers form a complete set.
		return phase, startupState{}
	}
	starting = s.startup
	s.startup.abort = nil
	s.phase.Store(uint32(corenet.PhaseStopped))
	//: cancelled and closed by the caller, outside the lock.
	return phase, starting
}

// stopStartup ends the startup interruptStart retired: it cancels the bind,
// closes every registered socket, then waits for the one being opened, if any.
// It reports DrainTimeout when ctx ended with Start still running.
func (s *Server) stopStartup(ctx context.Context, starting startupState) error {
	//: the first stop cancels; the next ones find nothing to cancel.
	if starting.abort != nil {
		starting.abort()
	}
	s.closeNow()
	//: a socket no list names yet: its open closes it.
	if starting.opening != nil {
		select {
		//: closed again.
		case <-starting.opening:
		//: the budget ran out first.
		case <-ctx.Done():
		}
	}
	//: within the budget: every socket is closed.
	if ctx.Err() == nil {
		//: Start returns once its callback does.
		return nil
	}
	select {
	//: Start had returned already.
	case <-starting.done:
		//: nothing is left running.
		return nil
	//: a callback still holds it.
	default:
		//: Start unwinds as soon as the callback returns.
		return errs.Wrap(corenet.DrainTimeout, errs.WrapParams{}, errs.Int64("active", s.active.Load()))
	}
}
