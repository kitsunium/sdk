package oidc_test

import (
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	corenet "github.com/kitsunium/sdk/internal/core/net"
	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	"github.com/kitsunium/sdk/internal/core/security/secret"
	coretoken "github.com/kitsunium/sdk/internal/core/security/token"
	"github.com/kitsunium/sdk/internal/kernel/clock"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/internal/service/security/oidc"
)

// TestVerifyIDTokenHoldsTheClaims walks OpenID Connect Core §3.1.3.7. Each row
// changes one claim of a token that verifies.
func TestVerifyIDTokenHoldsTheClaims(t *testing.T) {
	t.Parallel()
	nonce := oidc.NewNonce()
	missing := func(cfg *oidc.Config) { cfg.AllowMissingNonce = true }
	trusted := func(cfg *oidc.Config) { cfg.TrustedAudiences = []string{"api"} }
	skewed := func(cfg *oidc.Config) { cfg.Leeway = time.Minute }
	at := func(offset time.Duration) int64 { return epoch.Add(offset).Unix() }
	for name, tc := range map[string]struct {
		claims map[string]any
		change func(*oidc.Config)
		want   errs.Code // zero accepts
	}{
		"as minted":        {},
		"another issuer":   {claims: map[string]any{"iss": "https://evil.example"}, want: coretoken.CodeIssuerMismatch},
		"no issuer":        {claims: map[string]any{"iss": nil}, want: coretoken.CodeIssuerMismatch},
		"another audience": {claims: map[string]any{"aud": "client-2"}, want: coretoken.CodeAudienceMismatch},
		"an untrusted second audience": {
			claims: map[string]any{"aud": []string{clientID, "api"}, "azp": clientID}, want: coreoidc.CodeClaimsInvalid,
		},
		"a trusted second audience": {
			claims: map[string]any{"aud": []string{clientID, "api"}, "azp": clientID}, change: trusted,
		},
		"two audiences and no azp": {
			claims: map[string]any{"aud": []string{clientID, "api"}}, change: trusted, want: coreoidc.CodeClaimsInvalid,
		},
		"azp naming another client": {claims: map[string]any{"azp": "client-2"}, want: coreoidc.CodeClaimsInvalid},
		"azp that is a number":      {claims: map[string]any{"azp": 1}, want: coreoidc.CodeClaimsInvalid},
		"expired":                   {claims: map[string]any{"exp": at(-time.Second)}, want: coretoken.CodeExpired},
		"expired within the leeway": {claims: map[string]any{"exp": at(-30 * time.Second)}, change: skewed},
		"expired past the leeway": {
			claims: map[string]any{"exp": at(-2 * time.Minute)}, change: skewed, want: coretoken.CodeExpired,
		},
		"no expiry":                  {claims: map[string]any{"exp": nil}, want: coretoken.CodeExpiryRequired},
		"not valid yet":              {claims: map[string]any{"nbf": at(time.Minute * 2)}, change: skewed, want: coretoken.CodeNotYetValid},
		"no iat":                     {claims: map[string]any{"iat": nil}, want: coreoidc.CodeClaimsInvalid},
		"iat in the future":          {claims: map[string]any{"iat": at(time.Second)}, want: coreoidc.CodeClaimsInvalid},
		"iat within the leeway":      {claims: map[string]any{"iat": at(30 * time.Second)}, change: skewed},
		"no subject":                 {claims: map[string]any{"sub": nil}, want: coreoidc.CodeClaimsInvalid},
		"a subject of 256":           {claims: map[string]any{"sub": strings.Repeat("s", 256)}, want: coreoidc.CodeClaimsInvalid},
		"another sign-in's nonce":    {claims: map[string]any{"nonce": oidc.NewNonce()}, want: coreoidc.CodeNonceMismatch},
		"a nonce that is a number":   {claims: map[string]any{"nonce": 1}, want: coreoidc.CodeNonceMismatch},
		"no nonce":                   {claims: map[string]any{"nonce": nil}, want: coreoidc.CodeNonceMissing},
		"no nonce, accepted by name": {claims: map[string]any{"nonce": nil}, change: missing},
		"a wrong nonce, whatever the setting": {
			claims: map[string]any{"nonce": oidc.NewNonce()}, change: missing, want: coreoidc.CodeNonceMismatch,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeProvider(t)
			change := tc.change
			if change == nil {
				change = func(*oidc.Config) {}
			}
			raw := mint(t, signingKeys()[0], "k1", fake.claims(nonce, tc.claims))
			claims, err := fake.discover(t, change).VerifyIDToken(t.Context(), secret.FromString(raw), nonce)
			if tc.want == 0 {
				if err != nil || claims.Subject() != "alice" {
					t.Fatalf("VerifyIDToken = (%v, %v), want alice", claims, err)
				}
				return
			}
			if !errs.HasCode(err, tc.want) || !claims.IsZero() {
				t.Errorf("VerifyIDToken = (%v, %v), want code %v", claims, err, tc.want)
			}
		})
	}
}

// TestASubjectIsBoundedWhereItNamesAUser pins which bound applies: 255
// characters for a sign-in, whose subject becomes a key, and the token's own
// size for one no sign-in asked for, whose subject may spell a long path.
func TestASubjectIsBoundedWhereItNamesAUser(t *testing.T) {
	t.Parallel()
	nonce, long := oidc.NewNonce(), strings.Repeat("s", 300)
	missing := func(cfg *oidc.Config) { cfg.AllowMissingNonce = true }
	for name, tc := range map[string]struct {
		subject any
		carried any
		nonce   string
		change  func(*oidc.Config)
		want    errs.Code // zero accepts
	}{
		"no sign-in":                {subject: long, change: missing},
		"a sign-in":                 {long, nonce, nonce, func(*oidc.Config) {}, coreoidc.CodeClaimsInvalid},
		"a sign-in, nonce optional": {long, nonce, nonce, missing, coreoidc.CodeClaimsInvalid},
		"a sign-in, nonce dropped":  {long, nil, nonce, missing, coreoidc.CodeClaimsInvalid},
		"no sign-in, no subject":    {change: missing, want: coreoidc.CodeClaimsInvalid},
		"no sign-in, past the token's size": {
			subject: strings.Repeat("s", 64<<10), change: missing, want: coretoken.CodeTooLarge,
		},
	} {
		fake := newFakeProvider(t)
		raw := mint(t, signingKeys()[0], "k1", fake.claims(nonce, map[string]any{"sub": tc.subject, "nonce": tc.carried}))
		claims, err := fake.discover(t, tc.change).VerifyIDToken(t.Context(), secret.FromString(raw), tc.nonce)
		if tc.want == 0 {
			if err != nil || claims.Subject() != tc.subject {
				t.Errorf("%s: VerifyIDToken = (%v, %v), want the subject", name, claims, err)
			}
			continue
		}
		if !errs.HasCode(err, tc.want) || !claims.IsZero() {
			t.Errorf("%s: VerifyIDToken err = %v, want code %v", name, err, tc.want)
		}
	}
}

// TestVerifyIDTokenBindsTheAlgorithm is algorithm confusion against a provider
// whose RSA key is published, by definition.
func TestVerifyIDTokenBindsTheAlgorithm(t *testing.T) {
	t.Parallel()
	fake := newFakeProvider(t)
	provider := fake.discover(t)
	nonce := oidc.NewNonce()
	claims := encodePart(t, fake.claims(nonce, nil))
	confused := encodePart(t, map[string]string{"alg": "HS256", "kid": "k1"}) + "." + claims
	mac := hmac.New(sha256.New, x509.MarshalPKCS1PublicKey(&signingKeys()[0].PublicKey))
	mac.Write([]byte(confused))
	for name, tc := range map[string]struct {
		raw  string
		want errs.Code
	}{
		"HS256 keyed by the RSA key": {
			confused + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), coretoken.CodeAlgorithmMismatch,
		},
		"none": {
			encodePart(t, map[string]string{"alg": "none", "kid": "k1"}) + "." + claims + ".", coretoken.CodeAlgorithmNone,
		},
		"another key under the published kid": {
			mint(t, signingKeys()[1], "k1", fake.claims(nonce, nil)), coretoken.CodeSignatureInvalid,
		},
		"no kid": {mint(t, signingKeys()[0], "", fake.claims(nonce, nil)), coretoken.CodeKeyIDMissing},
	} {
		if _, err := provider.VerifyIDToken(t.Context(), secret.FromString(tc.raw), nonce); !errs.HasCode(err, tc.want) {
			t.Errorf("%s: err = %v, want code %v", name, err, tc.want)
		}
	}
	if _, err := provider.VerifyIDToken(t.Context(), secret.Value{}, nonce); !errs.HasCode(err, coreoidc.CodeIDTokenMissing) {
		t.Errorf("no token: err = %v, want IDTokenMissing", err)
	}
	valid := secret.FromString(mint(t, signingKeys()[0], "k1", fake.claims(nonce, nil)))
	if _, err := provider.VerifyIDToken(t.Context(), valid, ""); !errs.HasCode(err, coreoidc.CodeParameterInvalid) {
		t.Errorf("no expected nonce: err = %v, want ParameterInvalid", err)
	}
	if fake.count("/keys") != 1 {
		t.Errorf("the key set was fetched %d times, want 1", fake.count("/keys"))
	}
}

// keyScene is one provider with a clock a test moves.
type keyScene struct {
	fake     *fakeProvider
	provider *oidc.Provider
	clock    *clock.ManualClock
	nonce    string
}

// newKeyScene builds one whose refresh window is a minute.
func newKeyScene(t *testing.T) *keyScene {
	t.Helper()
	scene := &keyScene{fake: newFakeProvider(t), clock: clock.NewManualClock(epoch), nonce: oidc.NewNonce()}
	scene.provider = scene.fake.discover(t, func(cfg *oidc.Config) {
		cfg.Clock, cfg.KeyRefreshWindow = scene.clock, time.Minute
	})
	return scene
}

// verify mints a long-lived token under kid and verifies it.
func (s *keyScene) verify(t *testing.T, key *rsa.PrivateKey, kid string) error {
	t.Helper()
	raw := mint(t, key, kid, s.fake.claims(s.nonce, map[string]any{"exp": epoch.Add(96 * time.Hour).Unix()}))
	_, err := s.provider.VerifyIDToken(t.Context(), secret.FromString(raw), s.nonce)
	return err
}

// TestARotatedKeyRefreshesTheSetOnce is the acceptance row: a kid the cache
// lacks costs one fetch, and a stream of invented ones costs no more.
func TestARotatedKeyRefreshesTheSetOnce(t *testing.T) {
	t.Parallel()
	scene := newKeyScene(t)
	keys := signingKeys()
	if err := scene.verify(t, keys[0], "k1"); err != nil {
		t.Fatalf("the first key: %v", err)
	}
	scene.fake.set(func() { scene.fake.keys = map[string]*rsa.PrivateKey{"k1": keys[0], "k2": keys[1]} })
	scene.clock.Advance(time.Minute)
	for range 3 {
		if err := scene.verify(t, keys[1], "k2"); err != nil {
			t.Fatalf("the rotated key: %v", err)
		}
	}
	if got := scene.fake.count("/keys"); got != 2 {
		t.Fatalf("the key set was fetched %d times, want 2", got)
	}
	for range 5 {
		if err := scene.verify(t, keys[1], "invented"); !errs.HasCode(err, coreoidc.CodeKeyUnknown) {
			t.Fatalf("an invented kid: err = %v, want KeyUnknown", err)
		}
	}
	if got := scene.fake.count("/keys"); got != 2 {
		t.Errorf("invented kids inside the window cost %d fetches", got-2)
	}
	scene.clock.Advance(time.Minute)
	for range 5 {
		_ = scene.verify(t, keys[1], "invented")
	}
	if got := scene.fake.count("/keys"); got != 3 {
		t.Errorf("one window later: %d fetches, want 3", got)
	}
}

// TestAFailedFetchIsRetriedWithoutAUsableSet pins the two waits: after a failure
// a client that holds no key asks again in 30 seconds however long the window
// is, and after a success it keeps to its window.
func TestAFailedFetchIsRetriedWithoutAUsableSet(t *testing.T) {
	t.Parallel()
	scene := &keyScene{fake: newFakeProvider(t), clock: clock.NewManualClock(epoch), nonce: oidc.NewNonce()}
	scene.provider = scene.fake.discover(t, func(cfg *oidc.Config) {
		cfg.Clock, cfg.KeyRefreshWindow = scene.clock, time.Hour
	})
	key := signingKeys()[0]
	scene.fake.set(func() {
		scene.fake.handlers["/keys"] = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://[bad?text=planted")
			w.WriteHeader(http.StatusFound)
		}
	})
	err := scene.verify(t, key, "k1")
	if !errs.HasCode(err, corenet.CodeCallFailed) {
		t.Fatalf("the failing fetch: err = %v, want CallFailed", err)
	}
	noLeak(t, err)
	scene.fake.set(func() { delete(scene.fake.handlers, "/keys") })
	scene.clock.Advance(29 * time.Second)
	if err := scene.verify(t, key, "k1"); !errs.HasCode(err, coreoidc.CodeKeysUnavailable) {
		t.Fatalf("29 seconds later: err = %v, want KeysUnavailable", err)
	}
	scene.clock.Advance(time.Second)
	if err := scene.verify(t, key, "k1"); err != nil {
		t.Fatalf("30 seconds later, the provider answers: %v", err)
	}
	scene.clock.Advance(59 * time.Minute)
	if err := scene.verify(t, key, "invented"); !errs.HasCode(err, coreoidc.CodeKeyUnknown) {
		t.Fatalf("an invented kid: err = %v, want KeyUnknown", err)
	}
	if got := scene.fake.count("/keys"); got != 2 {
		t.Errorf("%d fetches, want 2", got)
	}
}

// TestAFailedRefreshIsRetriedWithAUsableSet pins a rotation the provider fails
// to publish at first: the new key is asked for again after 30 seconds, not a
// whole window later, and the held set serves meanwhile.
func TestAFailedRefreshIsRetriedWithAUsableSet(t *testing.T) {
	t.Parallel()
	scene := &keyScene{fake: newFakeProvider(t), clock: clock.NewManualClock(epoch), nonce: oidc.NewNonce()}
	scene.provider = scene.fake.discover(t, func(cfg *oidc.Config) {
		cfg.Clock, cfg.KeyRefreshWindow = scene.clock, 10*time.Minute
	})
	keys := signingKeys()
	if err := scene.verify(t, keys[0], "k1"); err != nil {
		t.Fatalf("the first key: %v", err)
	}
	scene.clock.Advance(10 * time.Minute)
	scene.fake.set(func() {
		scene.fake.keys = map[string]*rsa.PrivateKey{"k1": keys[0], "k2": keys[1]}
		scene.fake.handlers["/keys"] = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})
	if err := scene.verify(t, keys[1], "k2"); err == nil || errs.HasCode(err, coreoidc.CodeKeyUnknown) {
		t.Fatalf("the failing refresh: err = %v, want the fetch's own failure", err)
	}
	scene.fake.set(func() { delete(scene.fake.handlers, "/keys") })
	scene.clock.Advance(29 * time.Second)
	if err := scene.verify(t, keys[1], "k2"); !errs.HasCode(err, coreoidc.CodeKeyUnknown) {
		t.Fatalf("29 seconds later: err = %v, want KeyUnknown", err)
	}
	if err := scene.verify(t, keys[0], "k1"); err != nil {
		t.Fatalf("the held key: %v", err)
	}
	scene.clock.Advance(time.Second)
	if err := scene.verify(t, keys[1], "k2"); err != nil {
		t.Fatalf("30 seconds later, the provider answers: %v", err)
	}
	scene.clock.Advance(9 * time.Minute)
	if err := scene.verify(t, keys[1], "invented"); !errs.HasCode(err, coreoidc.CodeKeyUnknown) {
		t.Fatalf("an invented kid: err = %v, want KeyUnknown", err)
	}
	if got := scene.fake.count("/keys"); got != 3 {
		t.Errorf("%d fetches, want 3", got)
	}
}

// TestConcurrentVerificationsShareOneFetch pins the first sign-ins of a
// process: they arrive together and ask once.
func TestConcurrentVerificationsShareOneFetch(t *testing.T) {
	t.Parallel()
	scene := newKeyScene(t)
	raw := secret.FromString(mint(t, signingKeys()[0], "k1", scene.fake.claims(scene.nonce, nil)))
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			if _, err := scene.provider.VerifyIDToken(t.Context(), raw, scene.nonce); err != nil {
				t.Errorf("VerifyIDToken: %v", err)
			}
		})
	}
	group.Wait()
	if got := scene.fake.count("/keys"); got != 1 {
		t.Errorf("the key set was fetched %d times, want 1", got)
	}
}

// TestTheKeySetExpires covers the lifetime: the provider's max-age is honoured,
// and an expired set verifies nothing when the provider is unreachable.
func TestTheKeySetExpires(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		cacheControl string
		lifetime     time.Duration
	}{
		"no header":           {"", time.Hour},
		"max-age":             {"public, max-age=600", 10 * time.Minute},
		"a quoted max-age":    {`max-age="600"`, 10 * time.Minute},
		"max-age=0":           {"max-age=0", time.Minute},
		"no-store":            {"no-store, max-age=600", time.Minute},
		"a year":              {"max-age=31536000", 24 * time.Hour},
		"a max-age of a word": {"max-age=soon", time.Hour},
		"a negative max-age":  {"max-age=-5", time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scene := newKeyScene(t)
			scene.fake.cacheControl = tc.cacheControl
			key := signingKeys()[0]
			if err := scene.verify(t, key, "k1"); err != nil {
				t.Fatalf("first: %v", err)
			}
			scene.fake.set(func() {
				scene.fake.handlers["/keys"] = func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			})
			scene.clock.Advance(tc.lifetime - time.Second)
			if err := scene.verify(t, key, "k1"); err != nil {
				t.Fatalf("one second before: %v", err)
			}
			scene.clock.Advance(time.Second)
			if err := scene.verify(t, key, "k1"); err == nil {
				t.Fatal("an expired key set still verifies")
			}
			if err := scene.verify(t, key, "k1"); !errs.HasCode(err, coreoidc.CodeKeysUnavailable) {
				t.Errorf("inside the window: err = %v, want KeysUnavailable", err)
			}
			if got := scene.fake.count("/keys"); got != 2 {
				t.Errorf("%d fetches, want 2", got)
			}
		})
	}
}

// TestKeysWithoutAnIdentifierAreRefusedByName covers a provider that publishes
// no "kid": the refusal says that is what is missing.
func TestKeysWithoutAnIdentifierAreRefusedByName(t *testing.T) {
	t.Parallel()
	scene := newKeyScene(t)
	key := publicKeys(map[string]*rsa.PrivateKey{"": signingKeys()[0]})[0]
	delete(key, "kid")
	scene.fake.handlers["/keys"] = func(w http.ResponseWriter, _ *http.Request) {
		scene.fake.writeJSON(w, http.StatusOK, map[string]any{"keys": []any{key}})
	}
	err := scene.verify(t, signingKeys()[0], "")
	if !errs.HasCode(err, coreoidc.CodeMetadataInvalid) ||
		!hasField(err, "why", "none has a kid and is usable with the configured algorithm") {
		t.Errorf("err = %v %v, want MetadataInvalid naming the kid", err, errs.FieldsOf(err))
	}
}

// TestTheKeySetIsReadMemberByMember pins what one provider's novelty may cost:
// a member this client does not model is skipped, and a set with none it can
// use is refused with a reason.
func TestTheKeySetIsReadMemberByMember(t *testing.T) {
	t.Parallel()
	good := publicKeys(map[string]*rsa.PrivateKey{"k1": signingKeys()[0]})[0]
	encryption := map[string]string{"kty": good["kty"], "n": good["n"], "e": good["e"], "kid": "enc", "use": "enc"}
	many := make([]any, 65)
	for i := range many {
		many[i] = good
	}
	for name, tc := range map[string]struct {
		document any
		want     errs.Code
	}{
		"beside a post-quantum, a symmetric and an encryption key": {document: map[string]any{"keys": []any{
			map[string]string{"kty": "AKP", "alg": "ML-DSA-44", "kid": "pq", "pub": "AQAB"},
			map[string]string{"kty": "oct", "kid": "k1", "k": strings.Repeat("A", 43)},
			encryption, good,
		}}},
		"no keys member":          {map[string]any{}, coreoidc.CodeMetadataInvalid},
		"keys that are an object": {map[string]any{"keys": good}, coreoidc.CodeMetadataInvalid},
		"an empty set":            {map[string]any{"keys": []any{}}, coreoidc.CodeMetadataInvalid},
		"an encryption key only":  {map[string]any{"keys": []any{encryption}}, coreoidc.CodeMetadataInvalid},
		"sixty-five members":      {map[string]any{"keys": many}, coreoidc.CodeMetadataInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scene := newKeyScene(t)
			scene.fake.handlers["/keys"] = func(w http.ResponseWriter, _ *http.Request) {
				scene.fake.writeJSON(w, http.StatusOK, tc.document)
			}
			err := scene.verify(t, signingKeys()[0], "k1")
			if tc.want == 0 && err != nil || tc.want != 0 && !errs.HasCode(err, tc.want) {
				t.Errorf("err = %v, want code %v", err, tc.want)
			}
		})
	}
}

// TestACancelledCallerDoesNotSpendTheWindow pins the shared fetch: a browser
// that goes away while the keys load must not lock the next one out.
func TestACancelledCallerDoesNotSpendTheWindow(t *testing.T) {
	t.Parallel()
	scene := newKeyScene(t)
	arrived, release := make(chan struct{}), make(chan struct{})
	scene.fake.handlers["/keys"] = func(w http.ResponseWriter, _ *http.Request) {
		close(arrived)
		<-release
		scene.fake.writeJSON(w, http.StatusOK, map[string]any{"keys": publicKeys(scene.fake.keys)})
	}
	raw := secret.FromString(mint(t, signingKeys()[0], "k1", scene.fake.claims(scene.nonce, nil)))
	ctx, cancel := contextWithCancel(t)
	left := make(chan error, 1)
	go func() {
		_, err := scene.provider.VerifyIDToken(ctx, raw, scene.nonce)
		left <- err
	}()
	<-arrived
	cancel()
	if err := <-left; !errs.HasCode(err, coreoidc.CodeKeysUnavailable) {
		t.Errorf("the cancelled caller: err = %v, want KeysUnavailable", err)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := scene.provider.VerifyIDToken(t.Context(), raw, scene.nonce)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the next caller is locked out: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
	if got := scene.fake.count("/keys"); got != 1 {
		t.Errorf("%d fetches, want 1", got)
	}
}
