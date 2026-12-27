package loop

import (
	"math"
	"os"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	corenet "github.com/kitsunium/sdk/internal/core/net"
)

const (
	// lowWaterDiv sets the output low-water mark at OutputCap / lowWaterDiv:
	// a connection refused with LoopOutputFull hears OnWritable once its
	// pending output falls under it.
	lowWaterDiv int = 4
	// evictPerTick paces hard-pressure eviction: at most this many idle
	// connections closed per ring and tick.
	evictPerTick int = 16
	// slotStep is the most slots a ring's table grows by at once: doubling
	// up to it, then by it. Past a few thousand connections append's growth
	// left up to a quarter of the table unused and briefly held the old array
	// beside the new one, about 100 B a slot each.
	slotStep int = 2048
)

// The bits of ring.silence.
const (
	// silenceAsk asks the socket whether a silent-looking connection holds
	// unread input.
	silenceAsk uint8 = 1 << iota
	// silenceBehind marks a batch that may have left a request unseen.
	silenceBehind
)

// driver is what a backend does for the core: send a connection's output and
// release its descriptor. The core owns every other decision.
type driver interface {
	// flush starts or continues sending slot's output. It is called on the
	// loop's thread, once the batch's callbacks have returned.
	flush(r *ring, slot int32)
	// shutdown releases slot's descriptor once OnClose has been called; the
	// backend calls r.release(slot) when nothing of the connection remains in
	// the kernel.
	shutdown(r *ring, slot int32)
	// unread reports whether slot's socket holds bytes not yet received, so
	// eviction never closes a connection mid-request.
	unread(r *ring, slot int32) bool
	// halfClose shuts slot's writing side once its output left, and keeps
	// it reading: the drain's lingering close (#1385). The slot may have
	// stopped reading before — a handler's close made outside the drain —,
	// so the backend reads again here whatever it did since (#1609 review).
	halfClose(r *ring, slot int32)
}

// shared is what every loop of one group shares: the connection bound and
// the counters it is judged on.
type shared struct {
	// live is the group's open connections, across loops.
	live atomic.Int64
	// rejected counts connections closed at accept by MaxConns.
	rejected atomic.Uint64
	// hist counts batch durations by power of two, for the p99 State
	// reports: loops write it, State reads it.
	hist [batchBuckets]atomic.Uint64
}

// ring is one descriptor shard of a loop: its slot table, its timers, its
// least-recently-used list and its counters.
type ring struct {
	// lp is the loop the ring belongs to; index its place in it.
	lp    *loop
	index int
	// conns is the slot table, grown on demand up to the loop's table size.
	conns []connCtl
	// free is a stack of released slots.
	free []int32
	// live is the ring's open connections.
	live int
	// wheel times every slot's deadline and idle bound.
	wheel *wheel
	// lruHead and lruTail bound the list of open connections, least recent
	// at the head.
	lruHead int32
	lruTail int32
	// dirty lists the slots to flush at the end of the batch, each once
	// (fDirty). A slice, not a link in the slot, as compact is: a slot
	// released inside the batch is reset whole, and a link cut the list
	// there — every slot behind kept its fDirty, so no later markDirty listed
	// it again, and its output never left nor its close finished (#1385).
	dirty []int32
	// compact lists the slots whose spill's head was consumed in the batch,
	// compacted at its end. A slice, not a link in the slot: a slot released
	// inside the batch is reset whole, and a link would cut the list there.
	compact []int32
	// files are the file bodies in flight, by connCtl.file, and freeFiles the
	// records released: grown to the most files the ring sent at once (#961).
	files     []fileCtl
	freeFiles []int32
	// drv is the backend.
	drv driver
	// st is the ring's counters, published at the end of each batch.
	st  ringCounters
	pub *ringStats
	// seen is what pub last held: publish stores only what moved.
	seen seen
	// draining is a ring that accepts nothing more.
	draining bool
	// silence is how the drain believes a connection silent on this ring
	// (#1541): silenceAsk, set by epoll and kqueue, whose connections are
	// process descriptors the kernel reads input into, has the drain ask the
	// socket (driver.unread) whether a silent-looking connection holds unread
	// input — a readiness the batch did not reap, a read put off for want of
	// arena —; silenceBehind, set by io_uring for the batch when it left
	// completions unreaped or work the kernel holds for the thread, has it
	// judge no silence this batch.
	silence uint8
}

// seen is what a ring last published. A counter is stored to its atomic only
// when it moved: an atomic store is a full barrier, a counter that did not move
// in a batch (most of them, in most batches) is not worth one, and the
// batch's cost does not grow with the counters State reads (#975).
type seen struct {
	ringCounters
	conns    int64
	draining bool
}

// ringCounters are a ring's counters as its thread keeps them, plain.
type ringCounters struct {
	accepted, closed, batches, completions uint64
	starved, retries, pauses, evicted      uint64
	watchdog, cut                          uint64
	// bytesIn and bytesOut count the bytes delivered to the handler and sent;
	// outRefused the Writes refused with LoopOutputFull; spillClosed,
	// timeouts and idleClosed the closes for rSpill and rIdle and the
	// deadlines fired (#975).
	bytesIn, bytesOut, outRefused     uint64
	spillClosed, timeouts, idleClosed uint64
	// pending is the bytes written and not yet sent: Write adds, a send
	// subtracts, and a close or a release subtracts what the slot still held.
	pending int64
}

// ringStats are a ring's counters as State reads them, published at the
// end of each batch.
type ringStats struct {
	conns                                  atomic.Int64
	accepted, closed, batches, completions atomic.Uint64
	starved, retries, pauses, evicted      atomic.Uint64
	watchdog, cut                          atomic.Uint64
	bytesIn, bytesOut, outRefused          atomic.Uint64
	spillClosed, timeouts, idleClosed      atomic.Uint64
	pending                                atomic.Int64
	draining                               atomic.Bool
}

// loop is one loop: a thread, its rings, its slab, and the LoopIO its
// handler is called with. Everything but post is touched by the loop's
// thread alone.
type loop struct {
	// index is the loop's place in its group.
	index int
	// cpu is the CPU LoopValue.Affinity pins the loop's thread to, -1 for
	// none; pinErr is the kernel's refusal, set on the loop's thread before it
	// reports ready (#857).
	cpu    int
	pinErr error
	// tid is the loop's thread, set as pin runs on it.
	tid int
	// shrunkAt is the tick the slab last shrank at (#809).
	shrunkAt int64
	// sz is the group's resolved configuration; idle its idle bound in
	// ticks, zero for none; evictIdle the idle age eviction waits for.
	sz        sizing
	idle      int64
	evictIdle int64
	// h is the handler.
	h corenet.LoopHandler
	// drainer is h as a LoopDrainer, nil when it is not one.
	drainer corenet.LoopDrainer
	// busy is Config.Busy, nil when nothing offloads.
	busy func(lane int, ref corenet.LoopConnRef) bool
	// grp is what the group's loops share.
	grp *shared
	// rings are the loop's rings.
	rings []*ring
	// slab holds every spill and output byte of the loop.
	slab *slab
	// slabInUse and slabMapped are the slab's gauges as State reads them,
	// published at the end of each batch.
	slabInUse, slabMapped atomic.Int64
	// seenInUse and seenMapped are what they last held.
	seenInUse, seenMapped int64
	// post is the loop's queue of posted operations.
	post *postQueue
	// deferred are chunks released once OnBatchEnd has returned, since a
	// buffer handed to OnData stays valid until then.
	deferred []chunkRef
	// tick is the loop's clock, in ticks since start.
	tick  int64
	epoch time.Time
	// threadOK reports whether the caller runs on the loop's thread; nil when
	// the check is not compiled (the loopdebug build tag).
	threadOK func() bool
	// draining refuses new connections and closes idle ones.
	draining bool
	// hard is the loop's hard pressure: out of descriptors, or at MaxConns.
	hard bool
	// lowWater is the output mark under which OnWritable fires.
	lowWater int
	// started is when the running batch started, ended when the last one
	// ended, yielded when the loop last yielded to the scheduler (sz.yield):
	// each on the monotonic clock since epoch, one read a batch's end and one
	// its start (begin).
	started time.Duration
	ended   time.Duration
	yielded time.Duration
}

// newRing builds ring i of lp over drv.
func newRing(lp *loop, i int, drv driver) *ring {
	//: the table starts empty and grows with the connections.
	return &ring{
		lp: lp, index: i, drv: drv,
		wheel:   newWheel(0, lp.tick),
		lruHead: noLink, lruTail: noLink,
		pub: &ringStats{},
	}
}

// slotCap is the capacity a ring's table of capacity cur grows to: double,
// 64 at least, up to slotStep slots more, never past table.
func slotCap(cur, table int) int {
	//: doubling while small, then a fixed step, bounded by the table.
	return max(min(max(2*cur, 64), cur+slotStep, table), cur+1)
}

// growTo returns s with capacity c, its elements copied.
func growTo[T any](s []T, c int) []T {
	g := make([]T, len(s), c)
	copy(g, s)
	//: grown.
	return g
}

// take reserves a slot for a new connection on descriptor fd. It reports
// false when the ring's table is full; the caller closes fd. The backend
// registers the slot, then calls opened.
func (r *ring) take(fd int32) (int32, bool) {
	var slot int32
	//: a released slot first, so the table grows only with the peak.
	if n := len(r.free); n > 0 {
		slot = r.free[n-1]
		r.free = r.free[:n-1]
	} else {
		//: the table never passes the descriptor limit it was sized by.
		if len(r.conns) >= r.lp.sz.tableSize {
			//: full.
			return 0, false
		}
		slot = int32(len(r.conns))
		//: full to its capacity: grown by a step, never doubled.
		if len(r.conns) == cap(r.conns) {
			c := slotCap(cap(r.conns), r.lp.sz.tableSize)
			r.conns = growTo(r.conns, c)
			r.wheel.reserve(c)
		}
		r.conns = append(r.conns, emptyConn(0))
		r.wheel.grow(len(r.conns))
	}
	c := &r.conns[slot]
	gen := c.gen + 1
	//: zero names no connection.
	if gen == 0 {
		gen = 1
	}
	*c = emptyConn(gen)
	c.state, c.fd, c.lastIO = stOpen, fd, r.lp.tick
	//: reserved.
	return slot, true
}

// opened counts the connection taken on slot, flags its pressure, arms its
// timers and calls OnOpen.
func (r *ring) opened(slot int32) {
	c := &r.conns[slot]
	live := r.lp.grp.live.Add(1)
	r.live++
	r.st.accepted++
	//: past the soft bound the connection carries pressure from its accept on.
	if soft := r.lp.sz.softConns; soft > 0 && live > int64(soft) {
		c.flags |= fPressure
	}
	r.lruPush(slot)
	r.armTimer(slot)
	r.lp.h.OnOpen(r.lp, r.ref(slot))
}

// abandon returns a slot taken for a connection that never opened.
func (r *ring) abandon(slot int32) {
	c := &r.conns[slot]
	*c = emptyConn(c.gen)
	r.free = append(r.free, slot)
}

// evictable reports whether slot of r may be evicted: open, with nothing
// unconsumed, unsent or unread, and no answer out with a worker.
func (lp *loop) evictable(r *ring, slot int32) bool {
	c := &r.conns[slot]
	//: mid-request, with output, or waiting on a worker: it keeps its place.
	return c.state == stOpen && c.spill.empty() && c.pending() == 0 && c.file == noFile && !r.drv.unread(r, slot) && !lp.waits(r, slot)
}

// waits reports whether slot of r waits on the handler's worker (R3).
func (lp *loop) waits(r *ring, slot int32) bool {
	//: nothing offloads: nothing waits.
	return lp.busy != nil && lp.busy(lp.index, r.ref(slot))
}

// ref is slot's current reference.
func (r *ring) ref(slot int32) corenet.LoopConnRef {
	//: ring, slot, generation.
	return corenet.LoopConnRef{Ring: uint32(r.index), Slot: uint32(slot), Gen: r.conns[slot].gen}
}

// deliver hands data, received on slot, to the handler behind any spill, and
// keeps what it does not consume. data must stay valid until OnBatchEnd
// returns, as the handler's buf does.
func (r *ring) deliver(slot int32, data []byte) {
	c := &r.conns[slot]
	//: a closing or dead connection reads nothing more.
	if c.state != stOpen || len(data) == 0 {
		//: dropped.
		return
	}
	c.lastIO = r.lp.tick
	c.flags |= fHeard
	r.st.bytesIn += uint64(len(data))
	r.lruTouch(slot)
	lp := r.lp
	//: no spill: the handler reads the received bytes in place.
	if c.spill.empty() {
		n := clampConsumed(lp.h.OnData(lp, r.ref(slot), data), len(data))
		//: the handler may have closed it from inside.
		if c.state == stOpen && n < len(data) {
			r.keep(slot, data[n:])
		}
		//: delivered.
		return
	}
	//: behind a spill the bytes join it, so the handler sees one run.
	if !r.appendSpill(slot, data) {
		//: past the ceiling: the connection was closed.
		return
	}
	buf := lp.slab.data(c.spill)
	n := clampConsumed(lp.h.OnData(lp, r.ref(slot), buf), len(buf))
	r.consumed(slot, n)
}

// keep copies an unconsumed tail into a fresh spill.
func (r *ring) keep(slot int32, tail []byte) {
	lp := r.lp
	//: one connection may hold no more than its cap.
	if len(tail) > lp.sz.spillCap {
		r.fail(slot, rSpill, 0)
		//: closed.
		return
	}
	ch, ok := lp.slab.alloc(len(tail))
	//: the loop's budget is spent: load is shed by name.
	if !ok {
		r.fail(slot, rSpill, 0)
		//: closed.
		return
	}
	ch.len = int32(copy(lp.slab.bytes(ch), tail))
	r.conns[slot].spill = ch
}

// appendSpill adds data behind slot's spill. The spill's bytes already handed
// to the handler stay where they are until OnBatchEnd: a spill too small is
// copied to a larger chunk and the old one released after the batch, never
// compacted or reallocated in place.
func (r *ring) appendSpill(slot int32, data []byte) bool {
	lp := r.lp
	c := &r.conns[slot]
	held := int(c.spill.len - c.spill.off)
	//: the cap bounds what is unconsumed, not what was ever received.
	if held+len(data) > lp.sz.spillCap {
		r.fail(slot, rSpill, 0)
		//: closed.
		return false
	}
	//: room behind the data: appended past every byte the handler saw.
	if lp.slab.size(c.spill)-int(c.spill.len) >= len(data) {
		c.spill.len += int32(copy(lp.slab.bytes(c.spill)[c.spill.len:], data))
		//: appended.
		return true
	}
	ch, ok := lp.slab.alloc(held + len(data))
	//: the loop's budget is spent.
	if !ok {
		r.fail(slot, rSpill, 0)
		//: closed.
		return false
	}
	dst := lp.slab.bytes(ch)
	n := copy(dst, lp.slab.data(c.spill))
	n += copy(dst[n:], data)
	ch.len = int32(n)
	lp.deferred = append(lp.deferred, c.spill)
	c.spill = ch
	//: moved to a larger chunk.
	return true
}

// spillRoom returns the free bytes behind slot's spill, growing it to a chunk
// with at least want free bytes within the cap, so a backend can read
// straight into it. It returns nil when the spill is at its cap or the budget
// is spent; the caller then closes or reads elsewhere.
func (r *ring) spillRoom(slot int32, want int) []byte {
	lp := r.lp
	c := &r.conns[slot]
	held := int(c.spill.len - c.spill.off)
	room := min(want, lp.sz.spillCap-held)
	//: at the cap: nothing more may be read.
	if room <= 0 {
		//: no room.
		return nil
	}
	free := lp.slab.size(c.spill) - int(c.spill.len)
	//: the chunk has room already.
	if free >= room {
		//: the tail of the chunk.
		return lp.slab.bytes(c.spill)[c.spill.len : int(c.spill.len)+room]
	}
	ch, ok := lp.slab.alloc(held + room)
	//: the budget is spent.
	if !ok {
		//: no room.
		return nil
	}
	ch.len = int32(copy(lp.slab.bytes(ch), lp.slab.data(c.spill)))
	lp.deferred = append(lp.deferred, c.spill)
	c.spill = ch
	//: the tail of the new chunk.
	return lp.slab.bytes(ch)[ch.len : int(ch.len)+room]
}

// deliverSpill hands n bytes read straight into slot's spill (spillRoom) to
// the handler with the rest of the spill.
func (r *ring) deliverSpill(slot int32, n int) {
	c := &r.conns[slot]
	//: a closing or dead connection reads nothing more, as deliver: the bytes
	//: read past the spill's length are dropped, the bound of a linger kept.
	if c.state != stOpen {
		//: dropped.
		return
	}
	c.spill.len += int32(n)
	c.lastIO = r.lp.tick
	c.flags |= fHeard
	r.st.bytesIn += uint64(n)
	r.lruTouch(slot)
	lp := r.lp
	buf := lp.slab.data(c.spill)
	r.consumed(slot, clampConsumed(lp.h.OnData(lp, r.ref(slot), buf), len(buf)))
}

// consumed advances slot's spill past the n bytes the handler consumed: a
// spill consumed whole goes back once the batch is over, a head consumed is
// listed for the compaction at the batch's end.
func (r *ring) consumed(slot int32, n int) {
	c := &r.conns[slot]
	//: closed from inside the callback: finish released the spill.
	if c.spill.empty() {
		//: nothing held.
		return
	}
	c.spill.off += int32(n)
	//: fully consumed: the chunk goes back once the batch is over.
	if c.spill.off == c.spill.len {
		r.lp.deferred = append(r.lp.deferred, c.spill)
		c.spill = chunkRef{idx: noChunk}
		//: released.
		return
	}
	//: a head consumed, listed once.
	if c.spill.off > 0 && c.flags&fCompact == 0 {
		c.flags |= fCompact
		r.compact = append(r.compact, slot)
	}
}

// hasSpill reports whether slot holds unconsumed input.
func (r *ring) hasSpill(slot int32) bool {
	//: any chunk is unconsumed input.
	return !r.conns[slot].spill.empty()
}

// compactSpill moves slot's spill's unconsumed bytes to the front of its chunk.
// It runs after OnBatchEnd, when no handed-out buffer survives.
func (r *ring) compactSpill(slot int32) {
	c := &r.conns[slot]
	//: nothing to move.
	if c.spill.empty() || c.spill.off == 0 {
		//: done.
		return
	}
	b := r.lp.slab.bytes(c.spill)
	n := copy(b, b[c.spill.off:c.spill.len])
	c.spill.off, c.spill.len = 0, int32(n)
}

// clampConsumed treats an OnData return outside 0 to n as n, as LoopHandler
// documents.
func clampConsumed(v, n int) int {
	//: out of range means everything.
	if v < 0 || v > n {
		//: all of it.
		return n
	}
	//: as returned.
	return v
}

// markDirty puts slot on the list flushed at the end of the batch.
func (r *ring) markDirty(slot int32) {
	c := &r.conns[slot]
	//: listed once.
	if c.flags&fDirty != 0 {
		//: already listed.
		return
	}
	c.flags |= fDirty
	r.dirty = append(r.dirty, slot)
}

// flushDirty sends every dirty slot's output and finishes the closes it
// waited for. It runs once OnBatchEnd has returned. A slot released in the
// batch and still listed is settled as what it holds now: free, it has
// nothing to settle; taken again, its new connection is, and a settle only
// sends what was written and finishes a close or a peer's end, each of which
// listed the slot already.
func (r *ring) flushDirty() {
	//: by index: a settle that dirties a slot lists it again, behind.
	for i := 0; i < len(r.dirty); i++ {
		s := r.dirty[i]
		r.conns[s].flags &^= fDirty
		r.settle(s)
	}
	r.dirty = r.dirty[:0]
}

// settle flushes slot's output and finishes it when it was waiting to close
// and has nothing left to send.
func (r *ring) settle(slot int32) {
	c := &r.conns[slot]
	//: a dead slot has nothing to flush.
	if c.state != stOpen && c.state != stClosing {
		//: done.
		return
	}
	//: output, or a file, to send.
	if c.sending() {
		r.drv.flush(r, slot)
		c = &r.conns[slot]
	}
	//: a close, or a peer that finished, waits only for the output and the
	//: file; a drain's close lingers first (lingers).
	if (c.state == stClosing || c.flags&fPeerDone != 0) && !c.sending() && c.state != stDead && !r.lingers(slot) {
		r.finish(slot, c.reason, c.errno)
	}
}

// settleAfterWrite lists slot to settle at the batch's end once a write the
// socket had refused for room has taken the last of its output: a close, or
// a peer that ended, waits only for that output (settle), and no other path
// looks at the slot again — the drain's look and the timers pass over a
// closing slot. Without it a closing connection whose output left through
// the writable path, a small send buffer's and a slow reader's, stayed
// open, and the drain waited for its deadline (FreeBSD and NetBSD, #1385).
func (r *ring) settleAfterWrite(slot int32) {
	c := &r.conns[slot]
	//: closing, or its peer done, with nothing left to send.
	if (c.state == stClosing || c.flags&fPeerDone != 0) && !c.sending() {
		r.markDirty(slot)
	}
}

// drainClose keeps receives active for a clean close requested by the
// protocol or by the loop's drain. A ring that has only stopped accepting
// must still finish ordinary closes promptly (#1609).
func (r *ring) drainClose(c *connCtl) bool {
	//: a clean protocol close may precede the server's own drain (#1624).
	return c.state == stClosing && (c.reason == rDrain || (c.reason == rNone && (r.lp.draining || c.linger != lingerNone)))
}

// lingers reports whether slot, its output gone, still lingers before its
// close. A close the drain decided on a connection whose peer still sends
// would, with that input unread, send a reset, and the reset discards what
// the kernel holds of the output not yet delivered: the answers the drain
// waited for (#1385), or the answer a handler wrote before its clean close
// while the loop drains — an HTTP/1.1 Connection: close (#1609). So such a
// close shuts the writing side first — the peer reads every answer, then
// the end — and the slot keeps reading, and dropping, until the peer ends or
// drainLinger passed. The same applies to a protocol's explicit graceful
// close (#1624), with the timer wheel enforcing the bound outside a drain.
func (r *ring) lingers(slot int32) bool {
	c := &r.conns[slot]
	//: only the peer that may still write needs a lingering close.
	if !r.drainClose(c) || c.flags&fPeerDone != 0 {
		//: closed now.
		return false
	}
	//: the first time its output is gone: the writing side shut.
	if c.linger != lingerHalf {
		c.linger = lingerHalf
		c.lastIO = r.lp.tick
		//: outside a drain there is no closeSettled walk to reclaim a
		//: silent peer. Replace any previous deadline with a fixed bound.
		if !r.lp.draining {
			r.wheel.arm(slot, c.lastIO+drainLingerTicks)
		}
		r.dropSpill(c)
		r.drv.halfClose(r, slot)
		//: lingering.
		return true
	}
	//: until the bound.
	return r.lp.tick-c.lastIO < drainLingerTicks
}

// dropSpill returns c's spill once the batch is over: a lingering slot reads
// and drops, and a handler's close keeps the input it had not consumed —
// read into that spill, the lingering bytes went to the handler after its
// close, and each refreshed the linger's bound (#1609 review).
func (r *ring) dropSpill(c *connCtl) {
	//: no spill: nothing held.
	if c.spill.empty() {
		//: done.
		return
	}
	r.lp.deferred = append(r.lp.deferred, c.spill)
	c.spill = chunkRef{idx: noChunk}
}

// sent records that some of slot's output was sent, and fires OnWritable when
// a producer waits and the output fell under the low-water mark. The byte
// count is the driver's to pass; the pending total already reflects it.
func (r *ring) sent(slot int32, _ int) {
	c := &r.conns[slot]
	c.lastIO = r.lp.tick
	//: someone waits for room.
	if c.flags&fWantWritable != 0 && c.state == stOpen && c.pending() < r.lp.lowWater && c.file == noFile {
		c.flags &^= fWantWritable
		r.lp.h.OnWritable(r.lp, r.ref(slot))
	}
}

// fail closes slot now for reason, whatever output it holds.
func (r *ring) fail(slot int32, reason uint8, errno int32) {
	//: a slot already finished is left alone.
	if r.conns[slot].state == stOpen || r.conns[slot].state == stClosing {
		r.finish(slot, reason, errno)
	}
}

// finish calls OnClose, releases every chunk and timer of slot, and hands the
// descriptor to the backend; the slot returns to the free list once the
// backend calls release.
func (r *ring) finish(slot int32, reason uint8, errno int32) {
	c := &r.conns[slot]
	ref := r.ref(slot)
	c.state = stDead
	c.reason, c.errno = reason, errno
	r.wheel.disarm(slot)
	r.lruUnlink(slot)
	lp := r.lp
	lp.deferred = append(lp.deferred, c.spill, c.out)
	r.st.pending -= int64(c.out.len - c.out.off)
	c.spill, c.out = chunkRef{idx: noChunk}, chunkRef{idx: noChunk}
	r.live--
	r.st.closed++
	r.countClose(reason)
	lp.grp.live.Add(-1)
	lp.h.OnClose(lp, ref, closeErr(reason, errno))
	r.drv.shutdown(r, slot)
}

// release returns a dead slot to the free list. The backend calls it once the
// descriptor is closed and no operation of the slot remains in flight, so the
// slot's memory and generation move on only then.
func (r *ring) release(slot int32) {
	c := &r.conns[slot]
	//: the flight chunk may still have been the kernel's until now, and what
	//: of it was never sent is owed to nobody.
	r.lp.deferred = append(r.lp.deferred, c.flight)
	r.st.pending -= int64(c.flight.len - c.flight.off)
	*c = emptyConn(c.gen)
	r.free = append(r.free, slot)
}

// closeErr maps a close reason to the preallocated error OnClose receives.
func closeErr(reason uint8, errno int32) error {
	//: one preallocated error per reason; an errno below 256 boxes without
	//: allocating.
	switch reason {
	//: past the spill ceiling.
	case rSpill:
		//: the spill sentinel.
		return corenet.LoopSpillFull
	//: idle past the bound.
	case rIdle:
		//: the deadline error the standard library uses.
		return os.ErrDeadlineExceeded
	//: the group drains.
	case rDrain:
		//: the server is closing.
		return corenet.ServerClosed
	//: evicted under hard pressure.
	case rEvict:
		//: the connection made room for another.
		return corenet.ConnLimitReached
	//: the file shrank during its send.
	case rFile:
		//: the truncation sentinel.
		return corenet.LoopFileTruncated
	//: the socket failed.
	case rErrno:
		//: the kernel's own error.
		return syscall.Errno(errno)
	//: closed by the handler or the peer, cleanly.
	default:
		//: no error.
		return nil
	}
}

// armTimer arms slot's timer at the earlier of its deadline and its idle
// bound.
func (r *ring) armTimer(slot int32) {
	c := &r.conns[slot]
	at := c.deadline
	//: the idle bound counts from the last byte.
	if idle := r.lp.idle; idle > 0 {
		exp := c.lastIO + idle
		//: whichever comes first.
		if at == 0 || exp < at {
			at = exp
		}
	}
	//: nothing to time.
	if at == 0 {
		r.wheel.disarm(slot)
		//: done.
		return
	}
	r.wheel.arm(slot, at)
}

// expire is the wheel's callback: it fires the handler's deadline or closes
// an idle connection, and re-arms what is still due later.
func (r *ring) expire(slot int32) {
	c := &r.conns[slot]
	//: settle checks the peer and the linger bound without notifying a
	//: handler which has already finished its response.
	if c.state == stClosing && c.linger == lingerHalf {
		r.markDirty(slot)
		//: finish alongside other closes at the end of the batch.
		return
	}
	//: a slot that closed since it was found due.
	if c.state != stOpen {
		//: nothing to do.
		return
	}
	now := r.lp.tick
	//: idle past the bound, judged from the last byte, not the arming.
	if idle := r.lp.idle; idle > 0 && c.lastIO+idle <= now && c.pending() == 0 {
		r.finish(slot, rIdle, 0)
		//: closed.
		return
	}
	//: the handler's deadline came.
	if c.deadline != 0 && c.deadline <= now {
		c.deadline = 0
		r.armTimer(slot)
		r.st.timeouts++
		r.lp.h.OnTimeout(r.lp, r.ref(slot))
		//: fired.
		return
	}
	//: re-armed at whatever is due next.
	r.armTimer(slot)
}

// lruPush appends slot as the most recent.
func (r *ring) lruPush(slot int32) {
	c := &r.conns[slot]
	c.lruPrev, c.lruNext = r.lruTail, noLink
	//: linked behind the tail, or as the only element.
	if r.lruTail != noLink {
		r.conns[r.lruTail].lruNext = slot
	} else {
		r.lruHead = slot
	}
	r.lruTail = slot
}

// lruUnlink removes slot from the list.
func (r *ring) lruUnlink(slot int32) {
	c := &r.conns[slot]
	//: the predecessor, or the head, skips the slot.
	if c.lruPrev != noLink {
		r.conns[c.lruPrev].lruNext = c.lruNext
	} else if r.lruHead == slot {
		r.lruHead = c.lruNext
	}
	//: the follower, or the tail, skips it too.
	if c.lruNext != noLink {
		r.conns[c.lruNext].lruPrev = c.lruPrev
	} else if r.lruTail == slot {
		r.lruTail = c.lruPrev
	}
	c.lruPrev, c.lruNext = noLink, noLink
}

// lruTouch moves slot to the most recent end.
func (r *ring) lruTouch(slot int32) {
	//: already the most recent.
	if r.lruTail == slot {
		//: done.
		return
	}
	r.lruUnlink(slot)
	r.lruPush(slot)
}

// evict closes up to evictPerTick connections idle for at least the eviction
// age, least recent first, never one holding unread or unconsumed bytes or
// output. It returns how many it closed.
func (r *ring) evict() int {
	lp := r.lp
	//: eviction is opt-in.
	if lp.evictIdle <= 0 {
		//: nothing evicted.
		return 0
	}
	done := 0
	s := r.lruHead
	//: the least recent first; the walk stops at the first one too recent.
	for s != noLink && done < evictPerTick {
		c := &r.conns[s]
		nxt := c.lruNext
		//: everyone behind is more recent still.
		if lp.tick-c.lastIO < lp.evictIdle {
			//: done.
			break
		}
		//: a connection mid-request, or with output, keeps its place.
		if lp.evictable(r, s) {
			r.st.evicted++
			r.finish(s, rEvict, 0)
			done++
		}
		s = nxt
	}
	//: how many made room.
	return done
}

// begin starts a batch: the clock read once, the tick derived from it.
func (lp *loop) begin() {
	lp.started = time.Since(lp.epoch)
	lp.tick = int64(lp.started/tickEvery) + 1
}

// shrinkSlab lets the slab give back, once a tick, what a burst left idle
// (#809).
func (lp *loop) shrinkSlab() {
	//: this tick shrank already.
	if lp.tick == lp.shrunkAt {
		//: nothing.
		return
	}
	lp.shrunkAt = lp.tick
	lp.slab.shrink()
}

// overBudget reports whether the batch has run for sz.batchBudget, never
// without one: one read of the monotonic clock (ADR 0206).
func (lp *loop) overBudget() bool {
	//: bounded, and spent.
	return lp.sz.batchBudget > 0 && time.Since(lp.epoch)-lp.started >= lp.sz.batchBudget
}

// endBatch runs once OnBatchEnd has returned: flushes, releases the chunks the
// batch held, compacts spills, and publishes the counters.
func (lp *loop) endBatch() {
	//: every ring's output leaves in the order it was written.
	for _, r := range lp.rings {
		r.flushDirty()
	}
	//: the chunks handed to OnData are no longer anyone's.
	for _, ch := range lp.deferred {
		lp.slab.free(ch)
	}
	lp.deferred = lp.deferred[:0]
	//: a spill whose head was consumed starts again at its chunk's front.
	for _, r := range lp.rings {
		r.compactListed()
		r.st.batches++
		r.publish()
	}
	storeI(&lp.slabInUse, &lp.seenInUse, int64(lp.slab.inUse))
	storeI(&lp.slabMapped, &lp.seenMapped, int64(lp.slab.mappedBytes))
	lp.ended = time.Since(lp.epoch)
	lp.grp.observe(lp.ended - lp.started)
}

// yield hands the loop's thread back to the Go scheduler once sz.yield has
// passed since the last time, at the very end of a batch (ADR 0199). A loop
// locked to its thread never goes through the scheduler on its own: its P's
// schedtick never moves, so sysmon preempts it every 10 ms and retakes its P
// in the middle of a wait. It reports whether it yielded.
func (lp *loop) yield() bool {
	//: off, or not due.
	if lp.sz.yield <= 0 || lp.ended-lp.yielded < lp.sz.yield {
		//: serving on.
		return false
	}
	lp.yielded = lp.ended
	runtime.Gosched()
	//: yielded.
	return true
}

// compactListed compacts the spill of every slot listed in the batch, so the
// batch's end costs the slots it touched, not the open ones. A slot released
// and taken again since its listing is compacted harmlessly: compactSpill
// moves nothing it does not have to.
func (r *ring) compactListed() {
	//: each listed slot, then the list is empty for the next batch.
	for _, s := range r.compact {
		r.conns[s].flags &^= fCompact
		r.compactSpill(s)
	}
	r.compact = r.compact[:0]
}

// lookup resolves ref to its ring and slot, or reports it stale.
func (lp *loop) lookup(ref corenet.LoopConnRef) (*ring, int32, bool) {
	//: a ring this loop does not have.
	if int(ref.Ring) >= len(lp.rings) {
		//: stale.
		return nil, 0, false
	}
	r := lp.rings[ref.Ring]
	//: a slot the table never reached.
	if int(ref.Slot) >= len(r.conns) {
		//: stale.
		return nil, 0, false
	}
	c := &r.conns[ref.Slot]
	//: another generation, or a connection already closing.
	if c.gen != ref.Gen || c.state != stOpen || ref.Gen == 0 {
		//: stale.
		return nil, 0, false
	}
	//: live.
	return r, int32(ref.Slot), true
}

// Write implements corenet.LoopIO: it copies p into ref's output.
func (lp *loop) Write(ref corenet.LoopConnRef, p []byte) error {
	//: the loop's thread only, checked under loopdebug.
	if lp.threadOK != nil && !lp.threadOK() {
		//: refused.
		return corenet.LoopWrongThread
	}
	r, slot, ok := lp.lookup(ref)
	//: a closed connection takes no more output.
	if !ok {
		//: stale.
		return corenet.LoopStaleRef
	}
	//: nothing to copy.
	if len(p) == 0 {
		//: done.
		return nil
	}
	c := &r.conns[slot]
	//: a file in flight goes first; the per-connection ceiling counts what is
	//: still the kernel's too; the budget may be spent.
	if c.file != noFile || c.pending()+len(p) > lp.sz.outputCap || !lp.queue(r, slot, c, p) {
		//: refused; OnWritable says when to retry.
		return r.refuseOutput(c)
	}
	//: queued, in order.
	return nil
}

// queue copies p into slot's output, which the caller checked may hold it,
// and reports false when the slab's budget is spent.
func (lp *loop) queue(r *ring, slot int32, c *connCtl, p []byte) bool {
	//: no chunk yet: attached at the first Write.
	if c.out.empty() {
		ch, ok := lp.slab.alloc(len(p))
		//: the loop's budget is spent.
		if !ok {
			//: refused.
			return false
		}
		c.out = ch
	} else if lp.slab.size(c.out)-int(c.out.len) < len(p) {
		//: not enough room behind: moved to a chunk that holds it all.
		if !lp.growOut(c, len(p)) {
			//: refused.
			return false
		}
	}
	c.out.len += int32(copy(lp.slab.bytes(c.out)[c.out.len:], p))
	r.st.pending += int64(len(p))
	r.markDirty(slot)
	//: copied.
	return true
}

// growOut moves c's unsent output to a chunk with room for n more bytes. The
// output is never what the kernel reads, so it may move; the flight never.
func (lp *loop) growOut(c *connCtl, n int) bool {
	held := int(c.out.len - c.out.off)
	ch, ok := lp.slab.alloc(held + n)
	//: refused by the class or the budget.
	if !ok {
		//: refused.
		return false
	}
	ch.len = int32(copy(lp.slab.bytes(ch), lp.slab.data(c.out)))
	lp.slab.free(c.out)
	c.out = ch
	//: moved.
	return true
}

// Close implements corenet.LoopIO: the connection closes once its output has
// left.
func (lp *loop) Close(ref corenet.LoopConnRef) error {
	//: ordinary closes need no read-back outside a drain.
	return lp.closeAfterWrite(ref, lingerNone)
}

// CloseGracefully lets a protocol finish a successful GOAWAY while the
// loop keeps serving. Late input is discarded for at most drainLinger.
func (lp *loop) CloseGracefully(ref corenet.LoopConnRef) error {
	//: keep the writing side open until the last byte has left.
	return lp.closeAfterWrite(ref, lingerPending)
}

// closeAfterWrite schedules the close on the owning loop, once per slot.
func (lp *loop) closeAfterWrite(ref corenet.LoopConnRef, linger uint8) error {
	//: the loop's thread only, checked under loopdebug.
	if lp.threadOK != nil && !lp.threadOK() {
		//: refused.
		return corenet.LoopWrongThread
	}
	r, slot, ok := lp.lookup(ref)
	//: already closing or closed.
	if !ok {
		//: stale.
		return corenet.LoopStaleRef
	}
	r.conns[slot].state = stClosing
	r.conns[slot].linger = linger
	r.markDirty(slot)
	//: finished at the end of the batch.
	return nil
}

// SetDeadline implements corenet.LoopIO, on the loop's timer wheel.
func (lp *loop) SetDeadline(ref corenet.LoopConnRef, d time.Duration) error {
	//: the loop's thread only, checked under loopdebug.
	if lp.threadOK != nil && !lp.threadOK() {
		//: refused.
		return corenet.LoopWrongThread
	}
	r, slot, ok := lp.lookup(ref)
	//: a closed connection has no timer.
	if !ok {
		//: stale.
		return corenet.LoopStaleRef
	}
	c := &r.conns[slot]
	//: zero or less disarms.
	if d <= 0 {
		c.deadline = 0
	} else {
		c.deadline = deadlineTick(time.Since(lp.epoch), d)
	}
	r.armTimer(slot)
	//: armed.
	return nil
}

// deadlineTick is the first tick whose batch starts at least d after now,
// both from the loop's epoch: the absolute instant rounded up to a tick
// boundary, one-based as the tick is, and saturated rather than overflowed.
// Counted from the call, not from the batch's tick, so a deadline set late
// in a long batch fires no earlier than asked; no adapter of the request
// path sets one a request.
func deadlineTick(now, d time.Duration) int64 {
	//: so far ahead it never fires.
	if d > math.MaxInt64-now-tickEvery {
		//: saturated.
		return math.MaxInt64
	}
	//: rounded up, then one-based.
	return int64((now+d+tickEvery-1)/tickEvery) + 1
}

// Pressure implements corenet.LoopIO.
func (lp *loop) Pressure(ref corenet.LoopConnRef) bool {
	r, slot, ok := lp.lookup(ref)
	//: a stale reference is under no pressure.
	if !ok {
		//: none.
		return false
	}
	//: the accept's soft flag, or the loop's hard pressure since.
	return r.conns[slot].flags&fPressure != 0 || lp.hard
}

// Post implements corenet.LoopIO: the one call any goroutine may make.
func (lp *loop) Post(op corenet.PostFunc, arg uintptr) error {
	//: queued and the loop woken.
	return lp.post.post(op, arg)
}

// peerer is the optional side of a driver that can name a connection's
// peer: the backends whose slot holds a process descriptor to ask.
type peerer interface {
	// peer returns the credentials of slot's peer, false when slot is not a
	// Unix connection or its descriptor cannot be asked.
	peer(r *ring, slot int32) (corenet.LoopPeerValue, bool)
}

// Peer implements corenet.LoopPeer (ADR 0148, #974): who is on the other side
// of a Unix connection, as SO_PEERCRED recorded it. It answers false for a TCP
// connection, a stale ref, a connection whose descriptor the backend holds in
// a ring's table — a direct descriptor has no process descriptor to ask — and
// off the loop's thread, under loopdebug.
func (lp *loop) Peer(ref corenet.LoopConnRef) (corenet.LoopPeerValue, bool) {
	//: the loop's thread only, checked under loopdebug.
	if lp.threadOK != nil && !lp.threadOK() {
		//: refused.
		return corenet.LoopPeerValue{}, false
	}
	r, slot, ok := lp.lookup(ref)
	//: a closed connection has no peer to name.
	if !ok {
		//: stale.
		return corenet.LoopPeerValue{}, false
	}
	pr, ok := r.drv.(peerer)
	//: a backend with no descriptor to ask.
	if !ok {
		//: unknown.
		return corenet.LoopPeerValue{}, false
	}
	//: the backend's answer.
	return pr.peer(r, slot)
}

// Loop implements corenet.LoopIO: the loop's index in its group, set at build
// and never written again, so any goroutine may read it.
func (lp *loop) Loop() int {
	//: fixed for the loop's life.
	return lp.index
}

// countClose counts a close the engine decided itself: the input past its
// ceiling and the idle bound (#975).
func (r *ring) countClose(reason uint8) {
	//: by why it closed.
	switch reason {
	//: unconsumed input past SpillCap, or the slab's budget spent.
	case rSpill:
		r.st.spillClosed++
	//: no traffic for IdleTimeout.
	case rIdle:
		r.st.idleClosed++
	}
}

// refuseOutput counts a Write refused with LoopOutputFull, asks for
// OnWritable, and returns the refusal.
func (r *ring) refuseOutput(c *connCtl) error {
	c.flags |= fWantWritable
	r.st.outRefused++
	//: retried once there is room.
	return corenet.LoopOutputFull
}

// wrote records n bytes of output the kernel took.
func (r *ring) wrote(n int) {
	r.st.bytesOut += uint64(n)
	r.st.pending -= int64(n)
}
