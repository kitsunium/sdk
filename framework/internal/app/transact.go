package app

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/kitsunium/sdk/framework/internal/app/plug"
	"github.com/kitsunium/sdk/framework/model"
	"github.com/kitsunium/sdk/framework/telemetry"
	"github.com/kitsunium/sdk/pkg/v1/app/resilience"
	"github.com/kitsunium/sdk/pkg/v1/errs"
	"github.com/kitsunium/sdk/pkg/v1/observe/logger"
)

// localName is the data directory and memory, as a refusal names them.
const localName = "the data directory"

// Transactions (ADR 0004). A transaction belongs to one database: a
// database's own on SQL, kit's own on the data directory and in memory. The
// context carries its innermost level — the outermost app.Transact, or one
// nested in it, a savepoint —; the store calls under it find it there. What
// leaves the process waits for the outermost commit, and a rollback drops
// it. Nothing of it exists for a product that writes outside one: a store
// call looks the context up, finds nothing, and runs as it always did.

// Transact runs fn in one transaction and returns fn's error: nil commits
// what fn wrote, an error undoes it — a panic too, which then continues.
//
//	err := app.Transact(ctx, func(ctx context.Context) error {
//		if _, err := Cases.Update(ctx, id, closeCase); err != nil {
//			return err // what this function wrote is undone
//		}
//		if err := Decisions.Insert(ctx, d); err != nil {
//			return err
//		}
//		return Changes.Publish(ctx, Closed{ID: id}) // held: queued at the commit
//	})
//
// A transaction belongs to one database: the one its first store call
// reaches — at its first call on a database, at its first write on the data
// directory, which counts as one, memory with it. Inside it, a store of
// another database is read as usual; writing one is refused ([Invalid],
// [CodeTransactionSpan]). A Transact inside another is a savepoint: its
// failure undoes its own writes, and the outer transaction goes on if its
// caller handles the error.
//
// What leaves the process waits for the outermost commit: a topic's
// publish, a queued command's dispatch, a mail — whose outbox ID [Mailer.Send]
// returns at once —, a watch's notice, the store's write hooks that wake
// workflows and loops, a workflow's OnTransition hooks. Each is checked when
// it is made, so a caller's mistake returns to the caller; a rollback drops
// them, and a savepoint's rollback its own. A publish, a dispatch, a mail or a
// notice whose queue lives on the transaction's database — the one that
// keeps the service of its subscription, command, mailer or watch, by a
// store's rules — is written in the transaction, just before it commits, a
// mail sealed under the framework's data-key: a queue that refuses
// it fails the transaction, every write undone, and Transact returns the
// refusal. Every other one leaves after the commit: one a queue refuses then
// is logged and reported, and the commit stands; a process that dies
// between the commit and the release loses what was held.
//
// On a database the transaction is the database's own, at its default
// isolation unless opts ask for another: [Serializable] or [RepeatableRead]
// opens it at that level, [ReadOnly] tells the database it only reads, and a
// store's write inside it is refused ([Invalid], [CodeTransactionReadOnly]) on
// every backend. Options go on the outermost Transact: a nested one given
// any is refused ([Invalid], [CodeTransactionNested]), its savepoint able to
// change neither. On the data directory and in memory the framework keeps its own: it takes
// the data's writer turn — one transaction at a time; a write outside any
// waits for it, and such writes share the turn among themselves —, its
// writes land at once, and an error writes each entity's previous value
// back, newest first. It is atomic against an error, not against a crash,
// and a reader may see a write before its commit. A store kept in memory by
// [InMemory] — a cache — is in no transaction: its writes land and stay.
//
// A command's handler runs in one already ([NoTransaction] opts out), and
// so does a workflow's transition.
func Transact(ctx context.Context, fn func(context.Context) error, opts ...TransactOption) error {
	if fn == nil {
		return Invalid("app.Transact needs a function to run")
	}
	return transactWith(ctx, appOf(ctx), fn, txOptionsOf(opts))
}

// TransactOption asks a transaction for an isolation level or for
// read-only: [Serializable], [RepeatableRead], [ReadOnly]. None given is the
// database's default, as always.
type TransactOption struct {
	// isolation is the level asked for, zero for none.
	isolation stdsql.IsolationLevel
	// readOnly asks for a transaction that only reads.
	readOnly bool
}

// Serializable opens the transaction at the SERIALIZABLE isolation level: it
// commits only if running it alone would have given the same result, and a
// concurrent transaction that would break that fails instead — on
// PostgreSQL with SQLSTATE 40001, which the database asks to run again. On
// the data directory and in memory, whose transactions already take one
// writer at a time, it changes nothing.
func Serializable() TransactOption { return TransactOption{isolation: stdsql.LevelSerializable} }

// RepeatableRead opens the transaction at the REPEATABLE READ isolation
// level: a row it read reads the same until it ends. On the data directory
// and in memory it changes nothing.
func RepeatableRead() TransactOption { return TransactOption{isolation: stdsql.LevelRepeatableRead} }

// ReadOnly opens the transaction read-only: the database is told it only
// reads, and a store's write inside it is refused ([Invalid],
// [CodeTransactionReadOnly]) on every backend, before it reaches one.
// Given to a query's declaration, it runs the query's Ask in such a
// transaction — the caller's own, when the Ask runs inside one.
func ReadOnly() TransactOption { return TransactOption{readOnly: true} }

// queryConfigure makes o a query's: its Ask runs in a transaction opened
// with it, folded with the options given before it.
func (o TransactOption) queryConfigure(q *queryOptions) {
	if o.isolation != stdsql.LevelDefault {
		q.tx.Isolation = o.isolation
	}
	q.tx.ReadOnly = q.tx.ReadOnly || o.readOnly
}

// txOptionsOf folds opts into what a database transaction is asked: the last
// level given wins, and read-only once asked stays.
func txOptionsOf(opts []TransactOption) plug.TxOptionsValue {
	var out plug.TxOptionsValue
	for _, o := range opts {
		if o.isolation != stdsql.LevelDefault {
			out.Isolation = o.isolation
		}
		out.ReadOnly = out.ReadOnly || o.readOnly
	}
	return out
}

// transact runs fn as a level of the transaction ctx carries, or as the
// outermost level of a new one. a is the app, when the caller knows it: a
// transaction learns its app at its first store call otherwise, and draws
// no span.
func transact(ctx context.Context, a *App, fn func(context.Context) error) error {
	return transactWith(ctx, a, fn, plug.TxOptionsValue{})
}

// transactWith is transact with the options the outermost level opens with:
// a nested level given any is refused before fn runs, its savepoint able to
// change neither the isolation level nor read-only. The outermost level runs
// again — fn from its start, in a new transaction — while it fails on an
// error its database calls transient and <name>-tx-retries allows (#1000);
// a nested level runs once, as its savepoint cannot run alone.
func transactWith(ctx context.Context, a *App, fn func(context.Context) error, opts plug.TxOptionsValue) error {
	nested := unitOf(ctx) != nil
	if opts != (plug.TxOptionsValue{}) && nested {
		return nestedRefusal()
	}
	for attempt := 0; ; attempt++ {
		t, err := transactOnce(ctx, a, fn, opts, attempt)
		if nested {
			return err
		}
		wait, again := t.retryAfter(ctx, err, attempt)
		if !again {
			return err
		}
		t.reportRetry(ctx, err, wait)
		if werr := t.waitRetry(ctx, wait); werr != nil {
			return errors.Join(err, werr)
		}
	}
}

// transactOnce runs fn as one level: the outermost of a new transaction, or
// one nested in the transaction ctx carries. attempt counts the runs of an
// outermost level before this one, which its span says.
func transactOnce(ctx context.Context, a *App, fn func(context.Context) error, opts plug.TxOptionsValue, attempt int) (ran *txn, err error) {
	ctx, l := beginTransaction(ctx, a)
	ran = l.u.tx
	ran.setOptions(opts)
	if attempt > 0 && l.sp != nil {
		l.sp.attr("retries", strconv.Itoa(attempt))
	}
	defer func() {
		if p := recover(); p != nil {
			if err := l.finish(ctx, errTransactionPanicked); err != nil && !errors.Is(err, errTransactionPanicked) && a != nil {
				logger.Warn(ctx, a.log, "a panicked transaction could not be rolled back", logger.String("error", describeText(err)))
			}
			panic(p)
		}
	}()
	return ran, l.finish(ctx, fn(ctx))
}

// retryAfter says whether the transaction t, whose outermost level ended
// with err after attempt runs before it, runs again, and after how long: on
// a database whose classifier calls err transient, while <name>-tx-retries
// allows, waiting <name>-tx-retry-delay grown by 2 with full jitter.
func (t *txn) retryAfter(ctx context.Context, err error, attempt int) (time.Duration, bool) {
	if err == nil || ctx.Err() != nil {
		return 0, false
	}
	t.mu.Lock()
	db, a := t.db, t.app
	t.mu.Unlock()
	if db == nil || a == nil || attempt >= resolvedSetting(a, db.d.txRetries) || a.inRoutine(ctx) {
		return 0, false
	}
	c, ok := db.database().(plug.Classifier)
	if !ok || !c.Transient(err) {
		return 0, false
	}
	curve := resilience.Backoff{BaseDelay: resolvedSetting(a, db.d.txRetryDelay), JitterMode: resilience.JitterFull}
	return curve.Delay(attempt + 1), true
}

// inRoutine reports whether ctx runs in a [Service.Go] body: the product's
// own loop, which the framework cannot know may run a function twice — so a
// transaction it opens is never run again (#1000).
func (a *App) inRoutine(ctx context.Context) bool {
	_, ok := a.findNode(currentNode(ctx)).(*Routine)
	return ok
}

// reportRetry puts the transaction's next run on the telemetry port, as a
// port's retry is (#1000): the node that runs it, the failure's code, the
// wait before the next run.
func (t *txn) reportRetry(ctx context.Context, err error, wait time.Duration) {
	t.mu.Lock()
	a := t.app
	t.mu.Unlock()
	ex := a.tel.Load()
	if ex == nil {
		return
	}
	ev := telemetry.Event{
		Kind: telemetry.KindRetry, Op: telemetry.OpCall, Outcome: telemetry.OutcomeError,
		Node: ex.Ref(currentNode(ctx)), Start: a.clock.Now().UnixNano(), Duration: int64(wait),
	}
	if code, ok := errs.CodeOf(err); ok {
		ev.Code = uint32(code)
	}
	ex.Emit(&ev)
}

// waitRetry waits d on the app's clock, or until ctx ends.
func (t *txn) waitRetry(ctx context.Context, d time.Duration) error {
	t.mu.Lock()
	a := t.app
	t.mu.Unlock()
	timer := a.clock.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// txLevel is a level begun and not yet finished: its unit, and its span
// when it draws one.
type txLevel struct {
	u  *unit
	sp *span
}

// beginTransaction begins a level of the transaction ctx carries, or the
// outermost level of a new one, and returns the context its calls run with:
// in a span of op transaction on the node ctx runs inside, when there is
// one and the app is known. finish ends it.
func beginTransaction(ctx context.Context, a *App) (context.Context, *txLevel) {
	l := &txLevel{u: newUnit(ctx, a)}
	if a != nil && currentNode(ctx) != "" {
		ctx, l.sp = a.begin(ctx, &spanStart{node: currentNode(ctx), op: model.OpTransaction, name: "Transact"})
	}
	return context.WithValue(ctx, unitKey{}, l.u), l
}

// finish ends the level with its function's outcome, draws it, and returns
// the level's own: err, or the database's refusal to commit.
func (l *txLevel) finish(ctx context.Context, err error) error {
	held := l.u.held()
	err = l.u.end(ctx, err)
	l.u.draw(l.sp, err, held)
	return err
}

// held is how many effects that leave the process the level holds.
func (u *unit) held() int {
	u.tx.mu.Lock()
	defer u.tx.mu.Unlock()
	n := 0
	for _, e := range u.tx.held[min(u.heldMark, len(u.tx.held)):] {
		if !e.inside {
			n++
		}
	}
	return n
}

// errTransactionPanicked ends a level whose function panicked: its writes
// are undone as an error's are, and the panic continues.
var errTransactionPanicked = errs.New(CodeTransactionPanic, "TRANSACTION_PANICKED", "the transaction's function panicked",
	"app: a transaction's function panicked; its writes are undone and the panic continues")

// unitKey carries the innermost level of the transaction a context runs in.
type unitKey struct{}

// unitOf is the level of the transaction ctx runs in, or nil — nil too for
// a transaction that has ended: a context that outlived its transaction
// writes as outside any.
func unitOf(ctx context.Context) *unit {
	u, _ := ctx.Value(unitKey{}).(*unit)
	if u == nil || u.tx.ended() {
		return nil
	}
	return u
}

// withoutUnit is ctx outside any transaction: what a released effect runs
// with.
func withoutUnit(ctx context.Context) context.Context {
	if ctx.Value(unitKey{}) == nil {
		return ctx
	}
	return context.WithValue(ctx, unitKey{}, (*unit)(nil))
}

// txn is one transaction: its outermost level and every level nested in it.
type txn struct {
	// base is the outermost level's context: a database's transaction
	// begins with it, and ends when it is cancelled.
	base context.Context

	mu  sync.Mutex
	app *App
	// db is the database the transaction belongs to, once a store call
	// reached one; local says it belongs to the data directory and memory,
	// once it wrote there.
	db    *databaseRun
	local bool
	// release gives the local writer turn back, once the transaction took
	// it.
	release func()
	// undo are its local writes, oldest first: what a rollback writes back.
	undo []undoStep
	// undid counts, per store and slot of undoneCounts, the writes its own
	// rollbacks — a savepoint's — wrote back: none of them undoes a write
	// another transaction read.
	undid map[undoneSlot]uint64
	// held are the effects waiting for the commit, in the order they were
	// made.
	held []heldEffect
	// retold are the keys its writes on a database announced, which a
	// rollback announces again: the workflows and loops over them read
	// them anew.
	retold []func()
	// ends run when the outermost level ends, whatever its outcome, before
	// the effects it held: the data keys' stripes its writes sealed under
	// (seal_store.go).
	ends []func()
	// done is set once the outermost level ended.
	done bool
	// opts are what the outermost level opened with: its isolation level and
	// read-only, which a store's write is refused under.
	opts plug.TxOptionsValue
}

// setOptions records the outermost level's options, once: a nested level
// never sets any (transactWith refuses it).
func (t *txn) setOptions(opts plug.TxOptionsValue) {
	if opts == (plug.TxOptionsValue{}) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.opts = opts
}

// nestedRefusal is the refusal of a nested Transact given options.
func nestedRefusal() error {
	cause := failure(CodeTransactionNested, "TRANSACTION_NESTED", "a nested transaction cannot change isolation or read-only", nil)
	return Invalid("a Transact inside another is a savepoint, which can change neither the isolation level nor read-only: give the options to the outermost Transact").Wrap(cause)
}

// readOnlyRefusal is the refusal of a store's write inside a read-only
// transaction.
func readOnlyRefusal(store string) error {
	cause := failure(CodeTransactionReadOnly, "TRANSACTION_READ_ONLY", "a read-only transaction cannot write", nil,
		errs.String("store", store))
	return Invalid(fmt.Sprintf("%s cannot be written: the transaction was opened read-only", store)).Wrap(cause)
}

// ended reports whether the transaction's outermost level returned.
func (t *txn) ended() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.done
}

// unit is one level of a transaction: what its end undoes, and the
// database's savepoint it opened.
type unit struct {
	tx     *txn
	parent *unit
	// the lengths of tx's lists when the level began: its own entries
	// follow them.
	undoMark, heldMark, retoldMark int
	// scope is the level's transaction or savepoint on its database, once
	// a store call on it needed one (transact_sql.go); scopeMu makes one,
	// when calls of the level run at once.
	scopeMu sync.Mutex
	scope   *sqlScope
}

// newUnit is a level of the transaction ctx carries, or the outermost level
// of a new one.
func newUnit(ctx context.Context, a *App) *unit {
	parent := unitOf(ctx)
	if parent == nil {
		return &unit{tx: &txn{base: ctx, app: a}}
	}
	t := parent.tx
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.app == nil {
		t.app = a
	}
	return &unit{tx: t, parent: parent, undoMark: len(t.undo), heldMark: len(t.held), retoldMark: len(t.retold)}
}

// end ends the level with fn's outcome: a savepoint released or rolled back,
// or the transaction committed — its effects then leave — or rolled back —
// they are dropped. It returns the level's outcome: fn's error, or the
// database's refusal to commit.
func (u *unit) end(ctx context.Context, err error) error {
	err = u.closeScope(err)
	t := u.tx
	if err != nil {
		t.rollback(ctx, u)
	}
	if u.parent != nil {
		return err
	}
	t.mu.Lock()
	t.done = true
	release, held, ends := t.release, t.held, t.ends
	t.release, t.held, t.undo, t.retold, t.ends = nil, nil, nil, nil, nil
	t.mu.Unlock()
	if release != nil {
		release()
	}
	for _, fn := range ends {
		fn()
	}
	if err == nil {
		t.let(held)
	}
	return err
}

// closeScope ends the level's transaction or savepoint on its database,
// when it opened one, with err: for the outermost level that commits, the
// effects whose queue lives on that database are published in it first
// (join), and a refusal is the outcome. It returns the outcome: err, the
// refusal, or the database's refusal to commit.
func (u *unit) closeScope(err error) error {
	if u.scope == nil {
		return err
	}
	if err == nil && u.parent == nil {
		err = u.tx.join(u.scope)
	}
	if serr := u.scope.close(err); err == nil {
		err = serr
	}
	return err
}

// rollback undoes what the level wrote on the data directory and in memory,
// newest first, drops the effects it held, and announces again what it wrote
// on a database.
func (t *txn) rollback(ctx context.Context, u *unit) {
	t.mu.Lock()
	undo := t.undo[min(u.undoMark, len(t.undo)):]
	t.undo = t.undo[:min(u.undoMark, len(t.undo))]
	dropped := t.held[min(u.heldMark, len(t.held)):]
	t.held = t.held[:min(u.heldMark, len(t.held))]
	retold := t.retold[min(u.retoldMark, len(t.retold)):]
	t.retold = t.retold[:min(u.retoldMark, len(t.retold))]
	a := t.app
	t.mu.Unlock()
	for _, step := range slices.Backward(undo) {
		if err := step.restore(withoutUnit(context.WithoutCancel(ctx))); err != nil && a != nil {
			logger.Warn(ctx, a.log, "a rolled back write could not be undone", logger.String("store", step.store),
				logger.String("error", describeText(err)))
		}
		t.counted(a, step.store, step.key)
	}
	for _, e := range dropped {
		if e.drop != nil {
			e.drop()
		}
	}
	for _, retell := range retold {
		retell()
	}
}

// draw ends the level's span: the database it belongs to, its outcome, the
// effects it held, and whether it is a savepoint.
func (u *unit) draw(sp *span, err error, held int) {
	if sp == nil {
		return
	}
	u.tx.drawBackend(sp)
	outcome := model.OutcomeCommit
	if err != nil {
		outcome = model.OutcomeRollback
	}
	sp.attr("outcome", outcome)
	if held > 0 {
		sp.attr("effects", strconv.Itoa(held))
	}
	if u.parent != nil {
		sp.attr("savepoint", "true")
	}
	sp.end(err)
}

// drawBackend says on sp where the transaction writes: its database, the
// data directory's files, or memory.
func (t *txn) drawBackend(sp *span) {
	t.mu.Lock()
	db, local := t.db, t.local
	t.mu.Unlock()
	switch {
	case db != nil:
		sp.attr("database", db.d.name)
		sp.attr("backend", db.d.engineName())
	case local && t.app != nil && t.app.data != nil:
		sp.attr("backend", "file")
	case local:
		sp.attr("backend", "memory")
	}
}

// The one database ------------------------------------------------------

// spanRefusal is the refusal of a write to a store of another database than
// the one the transaction belongs to.
func spanRefusal(store, belongs, other string) error {
	cause := failure(CodeTransactionSpan, "TRANSACTION_SPAN", "a transaction belongs to one database", nil,
		errs.String("store", store), errs.String("database", belongs), errs.String("other", other))
	return Invalid(fmt.Sprintf("%s is kept by %s, and this transaction belongs to %s: a transaction writes one database",
		store, other, belongs)).Wrap(cause)
}

// claimLocal makes the transaction the data directory's, when it belongs to
// no database yet, and takes the data's writer turn for it: at its first
// write there. A transaction that belongs to a database refuses the write.
func (u *unit) claimLocal(ctx context.Context, a *App, store string) error {
	t := u.tx
	t.mu.Lock()
	if t.app == nil {
		t.app = a
	}
	if t.opts.ReadOnly {
		t.mu.Unlock()
		return readOnlyRefusal(store)
	}
	switch {
	case t.db != nil:
		name := t.db.d.name
		t.mu.Unlock()
		return spanRefusal(store, fmt.Sprintf("database %q", name), localName)
	case t.release != nil:
		t.mu.Unlock()
		return nil
	}
	t.local = true
	t.mu.Unlock()
	release, err := a.turn.take(ctx, true)
	if err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done || t.release != nil {
		release()
		return nil
	}
	t.release = release
	return nil
}

// Held effects ----------------------------------------------------------

// heldEffect is what leaves the process at the commit: a publish, a mail, a
// notice, a hook. release runs it, once the commit stood, with the context
// releasing gives it; drop, when set, cleans up after one a rollback dropped.
type heldEffect struct {
	// node is the node that made it, what a refusal is reported on.
	node    string
	release func(ctx context.Context) error
	drop    func()
	// made is the context it was made in, which hold records: what its
	// release keeps the values of.
	made context.Context
	// inside marks an effect that stays in the process — a store's write
	// hook —: a transaction's span does not count it among what it held.
	inside bool
	// queue is the database the effect's queue lives on, nil for a file or
	// a memory queue. When it is the transaction's own, joined publishes the
	// effect in the transaction, just before its commit (ADR 0178 C1), with
	// a context that carries it, and release is not run; sent records that
	// it was.
	queue  *databaseRun
	joined func(ctx context.Context) error
	sent   bool
}

// hold keeps effect until the commit of the transaction ctx carries, and
// reports whether it did: false outside any, where the caller makes it now.
func hold(ctx context.Context, e heldEffect) bool {
	u := unitOf(ctx)
	if u == nil {
		return false
	}
	t := u.tx
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return false
	}
	e.made = ctx
	t.held = append(t.held, e)
	return true
}

// atEnd keeps fn for when the transaction ctx carries ends — committed or
// rolled back —, before the effects it held, and reports whether it did:
// false outside any, where the caller runs it now.
func atEnd(ctx context.Context, fn func()) bool {
	u := unitOf(ctx)
	if u == nil {
		return false
	}
	t := u.tx
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done {
		return false
	}
	t.ends = append(t.ends, fn)
	return true
}

// join publishes, in the transaction's scope s on its database just before
// the commit, the held effects whose queue lives on that database (ADR 0178
// C1), in the order they were made, each within <name>-timeout: the
// messages and the writes then stand or fall together. The first refusal is
// the transaction's outcome — the commit is not asked, every write and every
// message written before it rolls back, and a rollback drops the effects as
// any other. A publication never claims the transaction for a database: one
// made before the transaction's first write joins it all the same, and one
// whose queue is elsewhere waits for the commit.
func (t *txn) join(s *sqlScope) error {
	t.mu.Lock()
	db := t.db
	var due []int
	for i, e := range t.held {
		if !e.inside && db != nil && e.queue == db && e.joined != nil {
			due = append(due, i)
		}
	}
	held := slices.Clone(t.held)
	t.mu.Unlock()
	for _, i := range due {
		if err := letWithin(s.ctx, db.timeout(), held[i].joined); err != nil {
			return err
		}
		t.mu.Lock()
		t.held[i].sent = true
		t.mu.Unlock()
	}
	return nil
}

// letWithin releases one held effect within timeout of ctx: the deadline
// join gives each publication, cancelled as soon as the release returns.
func letWithin(ctx context.Context, timeout time.Duration, release func(ctx context.Context) error) error {
	call, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return letOne(call, heldEffect{release: release})
}

// let releases the effects a committed transaction held, in the order they
// were made — but those published in it (join). One that fails is logged
// and reported on its node: the commit stands.
func (t *txn) let(held []heldEffect) {
	for _, e := range held {
		if e.sent {
			continue
		}
		if err := letOne(t.releasing(e.made), e); err != nil && t.app != nil {
			t.app.problem(e.node, say("transaction.effect", "node", e.node, "detail", describeText(err)))
		}
	}
}

// letOne releases one effect with ctx, a panic said as its failure.
func letOne(ctx context.Context, e heldEffect) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = Unavailable(fmt.Sprintf("an effect held until the commit panicked: %v", clip(fmt.Sprint(p))))
		}
	}()
	return e.release(ctx)
}

// releasing is the context an effect made in made is released with: made's
// values — its trace, its user, its node — outside the transaction, and the
// life of the transaction's outermost level, whose commit releases it. Not
// made's own life: a keyed command's run ends — its key given back, its
// keepalive's context cancelled — before the transaction around it commits
// (issue #275), and what it held would leave already cancelled. The level's
// life is the one still running at the commit, and it ends only when the
// caller of the whole transaction gives up. A lost lease still reaches the
// keyed handler, through its own context, while it runs.
func (t *txn) releasing(made context.Context) context.Context {
	if made == nil {
		made = t.base
	}
	return withoutUnit(releasedContext{Context: context.WithoutCancel(made), life: t.base})
}

// releasedContext is a held effect's context at its release: the values of
// the context that made it — without its cancellation, which
// context.WithoutCancel removes, so that context.Cause does not reach it
// either — and the deadline, the end and the error of life.
type releasedContext struct {
	context.Context
	life context.Context
}

// Deadline is life's.
func (c releasedContext) Deadline() (time.Time, bool) { return c.life.Deadline() }

// Done is life's.
func (c releasedContext) Done() <-chan struct{} { return c.life.Done() }

// Err is life's.
func (c releasedContext) Err() error { return c.life.Err() }

// retell keeps a function that announces a write on a database again when
// the transaction ctx carries rolls it back.
func retell(ctx context.Context, fn func()) {
	u := unitOf(ctx)
	if u == nil {
		return
	}
	t := u.tx
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.done {
		t.retold = append(t.retold, fn)
	}
}

// The data's local transactions --------------------------------------------

// undoStep writes back what one local write replaced.
type undoStep struct {
	// store names the store, for a log line.
	store string
	// key is the entity the write wrote, "" when the funnel did not say
	// (undoKeyed): its write back then counts for every entity of the store.
	key     string
	restore func(ctx context.Context) error
}

// recordUndo keeps step, which a rollback of the transaction ctx carries
// runs; nothing outside one.
func recordUndo(ctx context.Context, step undoStep) {
	u := unitOf(ctx)
	if u == nil {
		return
	}
	t := u.tx
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.done {
		t.undo = append(t.undo, step)
	}
}

// inLocal reports whether ctx runs in a transaction that holds the data's
// writer turn: a local write then records what it replaces.
func inLocal(ctx context.Context) bool {
	u := unitOf(ctx)
	if u == nil {
		return false
	}
	u.tx.mu.Lock()
	defer u.tx.mu.Unlock()
	return u.tx.release != nil
}
