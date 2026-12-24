package oidc

import (
	"context"
	"encoding/json/jsontext"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	jsonv2 "encoding/json/v2"

	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	coretoken "github.com/kitsunium/sdk/internal/core/security/token"
	"github.com/kitsunium/sdk/internal/kernel/concur/singleflight"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/internal/service/crypto/key/jwk"
	svctoken "github.com/kitsunium/sdk/internal/service/security/token"
)

const (
	// defaultKeyLifetime is how long a key set is used when its response sets no
	// lifetime.
	defaultKeyLifetime time.Duration = time.Hour
	// maxKeyLifetime caps the lifetime a response may ask for: a withdrawn key
	// stops verifying within a day whatever the provider's cache headers say.
	maxKeyLifetime time.Duration = 24 * time.Hour
	// failedRetryWindow is the longest wait after a fetch that failed: until one
	// succeeds a rotated key, or every key, stays unknown, and a long
	// KeyRefreshWindow is meant for invented keys, not for an outage.
	failedRetryWindow time.Duration = 30 * time.Second
	// maxPublishedKeys bounds how many members of a set are read. Providers
	// publish a handful, and each one is parsed and bound.
	maxPublishedKeys int = 64
	// maxIDTokenLen bounds an ID token: a provider that lists a user's groups
	// outgrows the token package's 8 KiB default.
	maxIDTokenLen int = 64 << 10
)

// keySet is one fetched key set, bound to the verification policy.
type keySet struct {
	// verifier picks a key by the token's kid.
	verifier coretoken.Verifier
	// expires is when the set must be fetched again.
	expires time.Time
}

// keyCache verifies ID tokens against the provider's published keys, fetching
// them at most once per window whatever the tokens ask for.
type keyCache struct {
	// cfg is the provider's validated configuration.
	cfg *Config
	// calls fetches the set.
	calls transport
	// address is jwks_uri.
	address string
	// flight makes concurrent refreshes one fetch.
	flight singleflight.Group[struct{}, *keySet]
	// mu guards current, attempted and failed.
	mu sync.Mutex
	// current is the last set fetched, nil before the first.
	current *keySet
	// attempted is when the last fetch started, successful or not; zero before
	// the first.
	attempted time.Time
	// failed is set when a fetch starts and cleared when it succeeds, so that no
	// way of failing can be forgotten.
	failed bool
}

// newKeyCache returns an empty cache: the first verification fills it.
func newKeyCache(cfg *Config, calls transport, address string) *keyCache {
	//: nothing is fetched for a provider nobody signs in with.
	return &keyCache{cfg: cfg, calls: calls, address: address}
}

// verify authenticates raw against the published keys and returns its claims.
//
// A token naming a key the cached set lacks causes one refresh, which is how a
// rotation is noticed; tokens naming keys that exist nowhere cause no more than
// that until the window passes.
func (k *keyCache) verify(ctx context.Context, raw string) (claims coretoken.ClaimsValue, err error) {
	keys, kerr := k.usable(ctx)
	//: no set, and none to be had: nothing is accepted.
	if kerr != nil {
		//: propagate.
		return coretoken.ClaimsValue{}, kerr
	}
	claims, verr := keys.verifier.Verify(raw)
	//: accepted, or refused for a reason another key set would not change.
	if verr == nil || !errs.HasCode(verr, coretoken.CodeKeyNotFound) {
		//: the token package's own verdict.
		return claims, verr
	}
	newer, rerr := k.refresh(ctx, keys)
	//: the window is closed: this key was not published a moment ago.
	if rerr != nil && errs.HasCode(rerr, coreoidc.CodeKeysUnavailable) {
		//: the key is what is wrong, not the cache.
		return coretoken.ClaimsValue{}, coreoidc.KeyUnknown
	}
	//: the fetch itself failed.
	if rerr != nil {
		//: propagate.
		return coretoken.ClaimsValue{}, rerr
	}
	claims, verr = newer.verifier.Verify(raw)
	//: the fresh set does not have it either.
	if verr != nil && errs.HasCode(verr, coretoken.CodeKeyNotFound) {
		//: refused, and no second refresh.
		return coretoken.ClaimsValue{}, coreoidc.KeyUnknown
	}
	//: the token package's own verdict.
	return claims, verr
}

// usable returns the cached set while it is fresh and fetches one otherwise. An
// expired set is not used, even when the provider cannot be reached: a key it
// withdrew must stop verifying.
func (k *keyCache) usable(ctx context.Context) (keys *keySet, err error) {
	k.mu.Lock()
	held := k.current
	k.mu.Unlock()
	//: the common case takes no request.
	if held != nil && k.cfg.Clock.Now().Before(held.expires) {
		//: fresh.
		return held, nil
	}
	//: absent or expired.
	return k.refresh(ctx, held)
}

// refresh returns a set newer than seen, fetching it if no other caller just
// did and the window allows it.
func (k *keyCache) refresh(ctx context.Context, seen *keySet) (keys *keySet, err error) {
	keys, _, ferr := k.flight.Do(ctx, struct{}{}, func(shared context.Context) (*keySet, error) {
		newer, allowed := k.admit(seen)
		//: another caller fetched it between this one's look and this call.
		if newer != nil {
			//: nothing to fetch.
			return newer, nil
		}
		//: one attempt per wait, whatever became of it.
		if !allowed {
			//: the caller decides what it means.
			return nil, coreoidc.KeysUnavailable
		}
		//: a caller that gives up must not spend the window for the others.
		return k.fetch(context.WithoutCancel(shared))
	})
	//: a refusal, already typed, or this caller's own cancellation.
	if ferr != nil {
		//: name the wait when the cause is a bare context error.
		return nil, waitError(ferr)
	}
	//: shared by every caller that waited.
	return keys, nil
}

// admit reports the set that replaced seen, if one did, and otherwise whether a
// fetch may start now, in which case the window closes behind it. The window is
// KeyRefreshWindow after a fetch that succeeded, and at most failedRetryWindow
// after one that failed, whether a set is held or not.
func (k *keyCache) admit(seen *keySet) (newer *keySet, allowed bool) {
	now := k.cfg.Clock.Now()
	k.mu.Lock()
	defer k.mu.Unlock()
	//: replaced since the caller looked, and still fresh.
	if k.current != nil && k.current != seen && now.Before(k.current.expires) {
		//: use it.
		return k.current, false
	}
	window := k.cfg.KeyRefreshWindow
	//: the provider is asked again soon, and still at a bounded rate.
	if k.failed {
		window = min(window, failedRetryWindow)
	}
	//: the last attempt is too recent.
	if !k.attempted.IsZero() && now.Before(k.attempted.Add(window)) {
		//: closed.
		return nil, false
	}
	k.attempted, k.failed = now, true
	//: open, and closed again from here.
	return nil, true
}

// fetch reads the key set and makes it current.
func (k *keyCache) fetch(ctx context.Context) (keys *keySet, err error) {
	members, header, ferr := k.calls.fetchDocument(ctx, k.address, "jwks_uri")
	//: the previous set, if any, stays until it expires.
	if ferr != nil {
		//: propagate.
		return nil, ferr
	}
	set, serr := readKeys(members, k.cfg.SigningAlgorithm)
	//: no "keys" member, or too many of them.
	if serr != nil {
		//: propagate.
		return nil, serr
	}
	verifier, verr := svctoken.NewSetVerifier(set, svctoken.VerifierConfig{
		Issuer: k.cfg.Issuer, Audience: k.cfg.ClientID, Leeway: k.cfg.Leeway,
		MaxTokenLen: maxIDTokenLen, Clock: k.cfg.Clock,
	})
	//: a set holding no key of the configured algorithm with a kid.
	if verr != nil {
		//: every token would be refused; say why.
		return nil, metadataInvalid("keys", "none has a kid and is usable with the configured algorithm")
	}
	now := k.cfg.Clock.Now()
	keys = &keySet{verifier: verifier, expires: now.Add(k.lifetime(header))}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.current, k.failed = keys, false
	//: published to every caller.
	return keys, nil
}

// lifetime is how long a response may be used: its max-age less its age (RFC
// 9111 §4.2.1), never under the refresh window, which would leave a gap with no
// usable set, and never over a day.
func (k *keyCache) lifetime(header http.Header) time.Duration {
	lifetime := defaultKeyLifetime
	//: the directives that say something about freshness.
	for directive := range strings.SplitSeq(strings.Join(header.Values("Cache-Control"), ","), ",") {
		name, value, _ := strings.Cut(strings.ToLower(strings.TrimSpace(directive)), "=")
		//: one of them is enough to stop reading.
		if name == "no-store" || name == "no-cache" {
			//: as short as the window allows.
			return k.cfg.KeyRefreshWindow
		}
		//: another directive says nothing here.
		if name != "max-age" {
			continue
		}
		//: a lifetime that is no number is ignored, as a cache would.
		if seconds, ok := deltaSeconds(strings.Trim(value, "\"")); ok {
			lifetime = seconds
		}
	}
	//: a shared cache on the way already spent part of it.
	if age, ok := deltaSeconds(header.Get("Age")); ok {
		lifetime -= age
	}
	//: clamped at both ends.
	return min(max(lifetime, k.cfg.KeyRefreshWindow), maxKeyLifetime)
}

// deltaSeconds reads an RFC 9111 §1.2.2 delta-seconds, capped at the longest
// lifetime used so that no number overflows a duration.
func deltaSeconds(text string) (seconds time.Duration, ok bool) {
	count, err := strconv.ParseUint(text, 10, 32)
	//: a sign, a fraction, a word, or more than an age can be.
	if err != nil {
		//: not a number of seconds.
		return 0, false
	}
	//: the cap keeps the subtraction meaningful.
	return min(time.Duration(count)*time.Second, maxKeyLifetime), true
}

// readKeys reads the members of a JWK Set this client can verify with.
//
// jwk.ParseSet refuses a whole set for one member it does not model, so that a
// caller never holds fewer keys than were published. Here the set is a
// stranger's and it changes without notice: a provider that adds a post-quantum
// key must not lock everybody out. A member that is not a public key of the
// configured algorithm is skipped, and a token naming it is refused by its kid.
func readKeys(members document, algorithm coretoken.Algorithm) (set jwk.Set, err error) {
	var published []jsontext.Value
	//: RFC 7517 §5: "keys" is required, and is an array.
	if !members.has("keys") || jsonv2.Unmarshal(members["keys"], &published) != nil {
		//: name the member.
		return jwk.Set{}, metadataInvalid("keys", "it is absent or not an array")
	}
	//: a length chosen by the publisher.
	if len(published) > maxPublishedKeys {
		//: refused rather than cut: which keys were dropped would be a guess.
		return jwk.Set{}, metadataInvalid("keys", "it holds more than 64 members")
	}
	kept := make([]jwk.KeyValue, 0, len(published))
	//: each on its own.
	for _, raw := range published {
		key, perr := jwk.Parse(raw)
		//: a family, a curve or a size this client does not use.
		if perr != nil || key.IsPrivate() || !signsWith(key, algorithm) {
			continue
		}
		kept = append(kept, key)
	}
	//: judged usable or not by the verifier's constructor.
	return jwk.NewSet(kept...), nil
}

// signsWith reports whether key's family is the one algorithm uses. A key's own
// "use" and "alg" are enforced by the token package when it binds the key.
func signsWith(key jwk.KeyValue, algorithm coretoken.Algorithm) bool {
	//: the configuration decides, never the key.
	switch algorithm {
	//: RFC 7518 §3.3.
	case coretoken.AlgorithmRS256:
		//: any RSA key within jwk's bounds.
		return key.Kty() == jwk.TypeRSA
	//: RFC 7518 §3.4.
	case coretoken.AlgorithmES256:
		//: P-256 alone.
		return key.Kty() == jwk.TypeEC && key.Crv() == jwk.CurveP256
	//: RFC 8037 §3.1.
	case coretoken.AlgorithmEdDSA:
		//: Ed25519 alone.
		return key.Kty() == jwk.TypeOKP && key.Crv() == jwk.CurveEd25519
	//: refused by the configuration already.
	default:
		//: no key.
		return false
	}
}

// waitError types a bare context error met while waiting for another caller's
// fetch, and hands anything already typed back unchanged.
func waitError(err error) error {
	//: a refusal of this SDK keeps its identity.
	if _, typed := errs.CodeOf(err); typed {
		//: unchanged.
		return err
	}
	//: the context's error stays reachable by errors.Is.
	return errs.Wrap(err, coreoidc.KeysUnavailable.Params())
}
