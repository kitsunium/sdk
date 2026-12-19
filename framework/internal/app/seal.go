package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/fnv"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/kitsunium/sdk/framework/internal/app/plug"
	"github.com/kitsunium/sdk/framework/model"
	"github.com/kitsunium/sdk/pkg/v1/errs"
	"github.com/kitsunium/sdk/pkg/v1/observe/logger"
	"github.com/kitsunium/sdk/pkg/v1/security/secret"
)

// Sealing at rest (ADR 0006 §4, step 3). What kit keeps at rest — a store's
// records on disk, a message in a queue on disk — has its personal, special
// and secret members sealed, unless they are plain, and opened when kit
// reads them: the product's code, its indexes and its workflows see plain
// values. A store or a queue kept in memory keeps nothing at rest, and seals
// nothing.
//
// A member's value is replaced by a JSON string, "sealed:v1:" and the box,
// in base64url: the SDK's subject box (pkg/v1/security/secret, ADR 0142 there),
// whose header names the data key that sealed it — secret.SubjectOf reads
// it — and which is bound to where the value lies: the store's node ID, the
// record's key and the member's JSON pointer. A box copied into another
// record or field does not open. The value is padded to a multiple of 16
// bytes before it is sealed, so that a box does not tell true from false.
//
// A record is sealed under its subject's data key — "s:" and the subject's
// reference —, or, without a subject, under a data key of its own — "r:"
// and the record's reference. An entry of the privacy journal is sealed
// under the journal's key for the month of its instant, in UTC — "j:" and
// the month, "j:2026-10" (ADR 0178 §C3) —: twelve keys a year, never one
// per entry; an entry sealed before under its own key names that key in
// its box, and keeps opening. A message is sealed under its subject's, the
// dispatcher's for a queued command without one, or under data-key itself
// — a box "sealed:v1:root:" — when it has no subject at all. Every data key
// is 32 random bytes, wrapped under kit's generated secret data-key — a
// keyring rotated every 30 days, 3 versions kept, pinned by <PRODUCT>_DATA_KEY —
// and filed in kit's own store, app.privacy/store/keys. data-key's
// rotation re-wraps the data keys, never a box, and never prunes a version
// a key still needs (secret.RotatorConfig.InUse).
//
// Destroying a data key is a cryptographic erase: every box it sealed stops
// opening, wherever it was copied — a store's former values, a dead letter,
// a backup — and kit reads such a member as its zero value, never as an
// error. app.Erase destroys the person's key (privacy_erase.go); a
// retention, or Store.Erase, destroys it once no record of that person is
// left; a record's own key goes with the record.

// The words of sealing.
const (
	// dataKeySecret is kit's generated secret the data keys are wrapped
	// under: <PRODUCT>_DATA_KEY, or app-data-key in the environment's store
	// — kit-data-key under a former release, re-wrapped (renamed_secrets.go).
	dataKeySecret = "data-key"
	// dataKeyBytes is a data key's length.
	dataKeyBytes int = 32
	// boxPrefix starts a member sealed under a data key; rootPrefix one
	// sealed under data-key itself.
	boxPrefix  = "sealed:v1:"
	rootPrefix = boxPrefix + "root:"
	// personKey, ownKey and journalKey start the reference of a data key: a
	// person's, a record's own, and the privacy journal's for one month.
	personKey  = "s:"
	ownKey     = "r:"
	journalKey = "j:"
	// journalMonth is the layout of a journal key's month, in UTC.
	journalMonth = "2006-01"
	// keyCacheSize and keyCacheTTL bound the data keys a run keeps opened.
	// The TTL is how long a key another process destroyed keeps opening
	// here: a store belongs to one process, and this one destroys through
	// the cache.
	keyCacheSize int           = 4096
	keyCacheTTL  time.Duration = 10 * time.Minute
	// sealPad is the block a sealed value is padded to.
	sealPad int = 16
	// sealStripes is how many stripes order the data keys' writes and
	// destructions (sealLocks).
	sealStripes int = 64
	// aloneFor bounds how long a destruction waits for the writes sealing
	// under its key's stripe.
	aloneFor time.Duration = 10 * time.Second
)

// errErased says a sealed value's data key is gone: an erasure destroyed it,
// or — a message sealed under data-key itself — the version that sealed it
// was pruned. kit reads the value as its zero value.
var (
	errErased = errs.New(CodeSealErased, "SEAL_ERASED", "a sealed value's key is destroyed",
		"app: a sealed value's data key is destroyed, or the data-key version that sealed it was pruned")
	// errNotCurrent ends a replacement of a key that changed meanwhile.
	errNotCurrent = errs.New(CodeSealKeyMoved, "SEAL_KEY_MOVED", "the wrapped key changed meanwhile",
		"app: a data key's replacement found the wrapped key changed by another write")
)

// sealer seals and opens the members of an app's data at rest, in one run:
// the data keys, filed in kit's own store and wrapped under data-key, and
// data-key's keyring itself — and former, kit-data-key's, when a former
// release kept one: what it wrapped or sealed still opens, and nothing is
// sealed under it (renamed_secrets.go).
type sealer struct {
	keys   *secret.SubjectKeys
	root   *secret.Keyring
	former *secret.Keyring
	refs   *referenceKeys
	// dual are the present and the former reference keys: a person's or a
	// record's two data keys, both destroyed by an erasure (ADR 0180 step
	// 5c).
	dual  *derivedKeys
	locks *sealLocks
	// onWait, nil but in a test, runs when a destruction first finds a
	// stripe it needs taken (alone).
	onWait func()
}

// sealLocks order, per data key, the writes that seal under it and its
// destruction: a write holds its key's stripe shared from its seal to its
// commit, and a destruction holds it alone while it checks that nothing
// kept still needs the key (alone).
type sealLocks [sealStripes]sync.RWMutex

// of is the stripe of the data key ref.
func (l *sealLocks) of(ref string) *sync.RWMutex {
	return &l[l.index(ref)]
}

// index is the stripe's position of the data key ref.
func (l *sealLocks) index(ref string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(ref))
	return h.Sum32() % uint32(len(l))
}

// stripes are the stripes of refs, each once, in their order in l: two
// takers of several never take them in two orders.
func (l *sealLocks) stripes(refs []string) []*sync.RWMutex {
	at := make([]uint32, 0, len(refs))
	for _, r := range refs {
		at = append(at, l.index(r))
	}
	slices.Sort(at)
	at = slices.Compact(at)
	out := make([]*sync.RWMutex, len(at))
	for i, n := range at {
		out[i] = &l[n]
	}
	return out
}

// alone takes the stripes of the data keys refs alone, for their
// destruction, and returns what releases them: all of them or none, each
// stripe once — two keys may share one. It never waits as a writer the
// mutex knows of: a write holding a stripe shared may wait on another write
// — a workflow's transition its store's hook reaches — that takes it shared
// too, and a waiting writer would stop that one, and both. It tries, and
// sleeps between tries; past aloneFor, or ctx's end, it is kit's
// CodeSealShred and the keys stay.
func (z *sealer) alone(ctx context.Context, refs ...string) (func(), error) {
	locks := z.locks.stripes(refs)
	deadline := time.Now().Add(aloneFor)
	wait := 100 * time.Microsecond
	for tries := 0; !tryAll(locks); tries++ {
		if tries == 0 && z.onWait != nil {
			z.onWait()
		}
		if time.Now().After(deadline) {
			return nil, failure(CodeSealShred, "SEAL_SHRED_BUSY", "a data key could not be destroyed: writes under it did not end", nil)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		wait = min(2*wait, 20*time.Millisecond)
	}
	return func() {
		for _, l := range locks {
			l.Unlock()
		}
	}, nil
}

// shared takes the stripes of the data keys refs shared, each once, and
// returns what releases them: a pass that re-seals under them holds off
// their destruction while it does.
func (z *sealer) shared(refs ...string) func() {
	locks := z.locks.stripes(refs)
	for _, l := range locks {
		l.RLock()
	}
	return func() {
		for _, l := range locks {
			l.RUnlock()
		}
	}
}

// tryAll takes every lock alone, or none: false when one is taken.
func tryAll(locks []*sync.RWMutex) bool {
	for i, l := range locks {
		if !l.TryLock() {
			for _, held := range locks[:i] {
				held.Unlock()
			}
			return false
		}
	}
	return true
}

// personRef is the reference of a person's data key.
func (k *referenceKeys) personRef(identity string) string {
	return personKey + k.subjectRef(identity)
}

// ownRef is the reference of a record's own data key.
func (k *referenceKeys) ownRef(store, key string) string {
	return ownKey + k.recordRef(store, key)
}

// journalRef is the reference of the privacy journal's data key for the
// month at falls in, in UTC: "j:2026-10" (ADR 0178 §C3). It names a month,
// never a person nor a record, so no erasure ever destroys it.
func journalRef(at time.Time) string {
	return journalKey + at.UTC().Format(journalMonth)
}

// seal seals plaintext, a member's JSON, under the data key ref — data-key
// itself when ref is "" — bound to bind, and returns the member's value: a
// JSON string.
func (z *sealer) seal(ctx context.Context, ref string, plaintext []byte, bind ...string) ([]byte, error) {
	padded := padded(plaintext)
	var box []byte
	var err error
	prefix := boxPrefix
	if ref == "" {
		prefix = rootPrefix
		box, err = z.root.Seal(ctx, padded, bindAAD(sealDomain, bind))
	} else {
		box, err = z.keys.Seal(ctx, ref, padded, bind...)
	}
	clear(padded)
	if err != nil {
		return nil, explain(CodeSealWrite, "SEAL_WRITE", "a member could not be sealed: the framework's data keys could not be read or written", err)
	}
	out := make([]byte, 0, len(prefix)+base64.RawURLEncoding.EncodedLen(len(box))+2)
	out = base64.RawURLEncoding.AppendEncode(append(append(out, '"'), prefix...), box)
	return append(out, '"'), nil
}

// boxBytes reads a member's value, a box: whether it is one under data-key
// itself, and the SDK's box. ok is false for anything that is no box.
func boxBytes(value []byte) (root bool, box []byte, ok bool) {
	text, ok := unquote(value)
	if !ok || !bytes.HasPrefix(text, []byte(boxPrefix)) {
		return false, nil, false
	}
	b64 := text[len(boxPrefix):]
	if root = bytes.HasPrefix(text, []byte(rootPrefix)); root {
		b64 = text[len(rootPrefix):]
	}
	box = make([]byte, base64.RawURLEncoding.DecodedLen(len(b64)))
	n, err := base64.RawURLEncoding.Decode(box, b64)
	if err != nil {
		return false, nil, false
	}
	return root, box[:n], true
}

// open opens a member's value, a box, bound to bind, and returns the
// member's JSON. A box whose key is destroyed is errErased; one that is
// altered, or bound elsewhere, or whose key does not unwrap, is kit's
// CodeSealOpen.
func (z *sealer) open(ctx context.Context, value []byte, bind ...string) ([]byte, error) {
	return z.openIn(ctx, value, bind)
}

// openIn is open under the first of binds the box opens under: a box sealed
// bound to a former place — a former release's, read where it lies for as
// long as it is kept (ADR 0180 step 5c) — opens all the same. Only a box
// none of them opens is altered or moved.
func (z *sealer) openIn(ctx context.Context, value []byte, binds ...[]string) ([]byte, error) {
	root, raw, ok := boxBytes(value)
	if !ok {
		return nil, sealInvalid(nil)
	}
	plain, err := z.openFirst(ctx, root, raw, binds)
	if root && errors.Is(err, secret.SealInvalid) {
		// A version pruned since, or a box altered: a message outliving
		// data-key's kept versions reads as empty (ADR 0006 §4).
		return nil, errErased
	}
	switch {
	case err == nil:
		return unpadded(plain), nil
	case errors.Is(err, secret.KeyDestroyed):
		return nil, errErased
	case errors.Is(err, secret.SealInvalid):
		return nil, sealInvalid(err)
	case errors.Is(err, secret.SubjectKeyUnreadable):
		return nil, explain(CodeSealOpen, "SEAL_KEY_UNREADABLE",
			"a data key does not unwrap under the framework's data-key: it was replaced, or the version that wrapped it was pruned", err)
	}
	return nil, explain(CodeSealKey, "SEAL_KEYS", "the framework's data keys could not be read", err)
}

// openFirst opens raw, a box — under data-key itself when root — under each
// of binds in turn, until one is not secret.SealInvalid: the SDK's answer
// for the first binding the box opens under, or for the last it tried.
func (z *sealer) openFirst(ctx context.Context, root bool, raw []byte, binds [][]string) ([]byte, error) {
	var plain []byte
	var err error = secret.SealInvalid
	for _, bind := range binds {
		if !errors.Is(err, secret.SealInvalid) {
			break
		}
		if root {
			plain, err = z.openRoot(ctx, raw, bind)
		} else {
			plain, err = z.keys.Open(ctx, raw, bind...)
		}
	}
	return plain, err
}

// openRoot opens a box sealed under data-key itself, bound to bind: under
// the present label, then — a box a former release sealed, read for two
// minors (ADR 0180 step 5b, Q12) — under the former label, by data-key's
// keyring — pinned by its variable, its name did not change — and by
// kit-data-key's. Only a box none of them opens is secret.SealInvalid.
func (z *sealer) openRoot(ctx context.Context, raw []byte, bind []string) ([]byte, error) {
	plain, err := z.root.Open(ctx, raw, bindAAD(sealDomain, bind))
	if !errors.Is(err, secret.SealInvalid) {
		return plain, err
	}
	former := bindAAD(formerSealDomain, bind)
	plain, err = z.root.Open(ctx, raw, former)
	if !errors.Is(err, secret.SealInvalid) || z.former == nil {
		return plain, err
	}
	return z.former.Open(ctx, raw, former)
}

// sealInvalid is a box that does not open where it lies: altered, or moved
// from another record or field.
func sealInvalid(cause error) error {
	return explain(CodeSealOpen, "SEAL_INVALID", "a sealed member does not open: it was altered, or moved from where it was sealed", cause)
}

// boxRef is the data key a member's value names; false when it is no box
// under a data key.
func boxRef(value []byte) (string, bool) {
	root, raw, ok := boxBytes(value)
	if !ok || root {
		return "", false
	}
	ref, err := secret.SubjectOf(raw)
	if err != nil {
		return "", false
	}
	return ref, true
}

// padded is plaintext, a JSON value, padded with spaces to a multiple of
// sealPad bytes: JSON ignores them, and the box no longer tells a short
// value from another.
func padded(plaintext []byte) []byte {
	n := (len(plaintext)/sealPad + 1) * sealPad
	out := make([]byte, n)
	copy(out, plaintext)
	for i := len(plaintext); i < n; i++ {
		out[i] = ' '
	}
	return out
}

// unpadded is a sealed value without its padding.
func unpadded(plain []byte) []byte { return bytes.TrimRight(plain, " ") }

// bindAAD is what a box under data-key itself is bound to: the label domain,
// then each part behind its length, as the SDK binds a subject box.
func bindAAD(domain string, parts []string) []byte {
	out := []byte(domain)
	for _, p := range parts {
		out = binary.BigEndian.AppendUint32(out, uint32(len(p)))
		out = append(out, p...)
	}
	return out
}

// destroy destroys the data key ref: every box it sealed stops opening. The
// caller holds ref's stripe alone.
func (z *sealer) destroy(ctx context.Context, ref string) (bool, error) {
	done, err := z.keys.Destroy(ctx, ref)
	if err != nil {
		return false, failure(CodeSealShred, "SEAL_SHRED", "a data key could not be destroyed", err)
	}
	return done, nil
}

// kit's own store of data keys -------------------------------------------------

// wrappedKey is one data key as kit keeps it, in app.privacy/store/keys:
// its reference, and the key wrapped under data-key, which nothing but
// data-key opens.
type wrappedKey struct {
	Ref     string `json:"ref"`
	Wrapped []byte `json:"wrapped"`
}

// key is the data key's reference, the store's key.
func (w wrappedKey) key() string { return w.Ref }

// keyStore is the SDK's secret.SubjectKeyStore over kit's own store: an
// insertion refused over a key taken, a replacement that compares first,
// both atomic under the store's writers' lock, a deletion that removes.
type keyStore struct{ s *StoreService[wrappedKey] }

// Get reads the wrapped key ref; false when there is none.
func (k keyStore) Get(ctx context.Context, ref string) ([]byte, bool, error) {
	w, err := k.s.read(ctx, ref)
	switch {
	case isNotFound(err):
		return nil, false, nil
	case err != nil:
		return nil, false, err
	}
	return w.Wrapped, true, nil
}

// Insert files the wrapped key ref; false when ref is taken.
func (k keyStore) Insert(ctx context.Context, ref string, wrapped []byte) (bool, error) {
	err := k.s.write(ctx, wrappedKey{Ref: ref, Wrapped: bytes.Clone(wrapped)}, plug.WriteInsert)
	if isConflict(err) {
		return false, nil
	}
	return err == nil, err
}

// Replace replaces the wrapped key ref when it is still current; false when
// it changed meanwhile or is gone.
func (k keyStore) Replace(ctx context.Context, ref string, current, next []byte) (bool, error) {
	_, err := k.s.modify(ctx, ref, func(w *wrappedKey) error {
		if !bytes.Equal(w.Wrapped, current) {
			return errNotCurrent
		}
		w.Wrapped = bytes.Clone(next)
		return nil
	})
	if errors.Is(err, errNotCurrent) || isNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// Delete removes the wrapped key ref; false when there was none.
func (k keyStore) Delete(ctx context.Context, ref string) (bool, error) {
	err := k.s.remove(ctx, ref)
	if isNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// All are every wrapped key kit keeps.
func (k keyStore) All(ctx context.Context) iter.Seq2[secret.WrappedKey, error] {
	return func(yield func(secret.WrappedKey, error) bool) {
		all, err := k.s.all(ctx)
		if err != nil {
			yield(secret.WrappedKey{}, err)
			return
		}
		for _, w := range all {
			if !yield(secret.WrappedKey{Subject: w.Ref, Wrapped: w.Wrapped}, nil) {
				return
			}
		}
	}
}

// The app's side ---------------------------------------------------------------

// sealing is the app's sealer for this run, made the first time something
// seals or opens: kit's own store of data keys open, data-key found — made
// when kit keeps it and it is not there yet.
func (a *App) sealing(ctx context.Context) (*sealer, error) {
	keys := a.privacyKeyStore()
	a.privacy.mu.Lock()
	z, dataKey := a.privacy.sealer, a.privacy.dataKey
	a.privacy.mu.Unlock()
	if z != nil {
		return z, nil
	}
	if keys == nil || dataKey == nil {
		return nil, failure(CodeSealKey, "SEAL_NO_KEYS", "this app keeps no data keys: nothing of it is sealed", nil)
	}
	root, err := a.dataKeyring(ctx, dataKey)
	if err != nil {
		return nil, err
	}
	dual, err := a.derivedKeys(ctx)
	if err != nil {
		return nil, err
	}
	former, err := a.formerDataKeyring(ctx)
	if err != nil {
		return nil, err
	}
	sk, err := secret.NewSubjectKeys(secret.SubjectKeysConfig{
		Root: root, Former: former, Store: keyStore{s: keys},
		CacheSize: keyCacheSize, CacheTTL: keyCacheTTL, Clock: a.clock,
	})
	if err != nil {
		return nil, failure(CodeSealKey, "SEAL_KEYS", "the framework's data keys could not be set up", err)
	}
	z = &sealer{keys: sk, root: root, former: former, refs: dual.present, dual: dual, locks: &a.privacy.locks}
	a.privacy.mu.Lock()
	defer a.privacy.mu.Unlock()
	if a.privacy.sealer == nil {
		a.privacy.sealer = z
	}
	return a.privacy.sealer, nil
}

// dataKeyring is data-key's keyring: the running secret's, or — for the
// command line, which runs no secret's rotation — the secret found where
// the environment keeps it, made when kit keeps it and it is not yet.
func (a *App) dataKeyring(ctx context.Context, sec *Secret) (*secret.Keyring, error) {
	if r := sec.running(); r != nil {
		return r.keyring, nil
	}
	r, err := a.secretsNow().resolve(ctx, a, sec)
	if err != nil {
		return nil, err
	}
	if sec.opts.generated && !r.pinned {
		rotator, err := secret.NewRotator(secret.RotatorConfig{
			Store: r.store, Name: r.name, Clock: a.clock,
			Policy: secret.Policy{Every: sec.opts.every, Keep: sec.opts.keep, Generate: secret.Random(sec.opts.bytes)},
		})
		if err == nil {
			_, err = rotator.Ensure(ctx)
		}
		if err != nil {
			return nil, failure(CodeSecretRotate, "SECRET_CREATE", "a generated secret could not be made", err, errs.String("secret", sec.id))
		}
	}
	keyring, err := secret.NewKeyring(r.store, r.name)
	if err != nil {
		return nil, failure(CodeSecretStore, "SECRET_KEYRING", "a secret's keyring could not be built", err, errs.String("secret", sec.id))
	}
	return keyring, nil
}

// dataKeysInUse is data-key's rotation's InUse: the oldest version a data
// key is still wrapped under, which the rotation does not prune.
func (a *App) dataKeysInUse(ctx context.Context) (int, error) {
	z, err := a.sealing(ctx)
	if err != nil {
		return 0, err
	}
	return z.keys.OldestRoot(ctx)
}

// rewrapDataKeys moves every data key to data-key's newest version: after
// a rotation, and at the start, to finish a pass a stop interrupted — and
// every data key a former release wrapped under kit-data-key with them, the
// first start of this release (ADR 0180 step 5b). It touches no box. What it
// cannot re-wrap is said on the app's log and to the Studio; nothing else
// is refused for it.
func (a *App) rewrapDataKeys(ctx context.Context) {
	z, err := a.sealing(ctx)
	if err == nil {
		var report secret.RewrapReport
		report, err = z.keys.Rewrap(ctx)
		if err == nil {
			a.saidRewrapped(ctx, report)
			a.retireFormerDataKey(ctx, z, report)
			return
		}
		public, _ := errs.PublicOf(err)
		logger.Warn(ctx, a.log, "some of the framework's data keys could not be re-wrapped", logger.Int("unreadable", report.Unreadable),
			logger.Int("rewrapped", report.Rewrapped), logger.String("error", public))
	}
	if keys := a.privacyKeyStore(); keys != nil {
		a.problem(keys.id, say("seal.rewrap", "secret", privacyService+"/secret/"+dataKeySecret, "detail", describeText(
			failure(CodeSealRewrap, "SEAL_REWRAP", "data-key's rotation could not re-wrap every data key", err))))
	}
}

// saidRewrapped says on the app's log what a re-wrap pass moved: to
// data-key's newest version, and from kit-data-key.
func (a *App) saidRewrapped(ctx context.Context, report secret.RewrapReport) {
	if report.FromFormer > 0 {
		logger.Info(ctx, a.log, "the framework's data keys a former release wrapped moved to the present data-key (ADR 0180 step 5b)",
			logger.String("from", formerSecretPrefix+dataKeySecret), logger.String("to", ownSecretPrefix+dataKeySecret),
			logger.Int("moved", report.FromFormer), logger.Int("version", report.Root))
	}
	if moved := report.Rewrapped - report.FromFormer; moved > 0 {
		logger.Info(ctx, a.log, "the framework's data keys moved to data-key's newest version",
			logger.Int("rewrapped", moved), logger.Int("version", report.Root))
	}
}

// privacyKeyStore is kit's own store of data keys, nil when the app keeps
// none.
func (a *App) privacyKeyStore() *StoreService[wrappedKey] {
	if own := a.ownStoresOf(); own != nil {
		return own.keys
	}
	return nil
}

// sealingSource is a building block that keeps values at rest — a store, a
// topic, a queued command — and says whether it seals them.
type sealingSource interface {
	sealsAtRest(a *App) bool
}

// sealsAnything reports whether the app keeps something sealed at rest: a
// store, a topic or a queued command of the product's whose values have a
// member kit seals, kept on disk — or a data directory that already holds
// kit's data keys, whatever an earlier version of the product sealed. Only
// such an app, or one that keeps personal data, gains kit's own service.
func (a *App) sealsAnything() bool {
	if !a.sealsOnDisk() {
		return false
	}
	if _, err := os.Stat(filepath.Join(a.dataDir, privacyService, "keys.json")); err == nil {
		return true
	}
	for _, svc := range a.services {
		if svc == nil || frameworkOwn(svc) {
			continue
		}
		nodes, _ := svc.snapshot()
		for _, n := range nodes {
			if s, ok := n.(sealingSource); ok && s.sealsAtRest(a) {
				return true
			}
		}
	}
	return false
}

// sealsOnDisk reports whether a's queues and stores are on disk: what a
// message or a record sealed needs. A queue or a store on a database is
// one only with a data directory (placementOf, queueKeptOn), so a message
// queued in a database's table is sealed as in a file queue (ADR 0178 C1).
func (a *App) sealsOnDisk() bool { return a != nil && a.dataDir != "" && !a.opts.memory }

// measureOf is the register's measure for a store's sealing: sealed when it
// seals at rest, not sealed otherwise — in memory, or its members plain.
func measureOf(seals bool) string {
	if seals {
		return model.MeasureSealed
	}
	return model.MeasureNotSealed
}
