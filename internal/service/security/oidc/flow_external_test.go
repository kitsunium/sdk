package oidc_test

import (
	"cmp"
	"context"
	"crypto/rsa"
	"errors"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	coresession "github.com/kitsunium/sdk/internal/core/security/session"
	"github.com/kitsunium/sdk/internal/kernel/clock"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/internal/service/security/oidc"
	svcsession "github.com/kitsunium/sdk/internal/service/security/session"
)

// contextWithCancel is the test's context, cancellable.
func contextWithCancel(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	return ctx, cancel
}

// signIn is one browser between Start and Finish.
type signIn struct {
	fake  *fakeProvider
	flow  *oidc.Flow
	store coresession.Store
	clock *clock.ManualClock
	id    coresession.ID
	query url.Values
	// path is where the callback arrives, "/callback" when empty.
	path string
}

// callback is the address the provider sent the browser to, as a handler sees
// it: a path and a query.
func (s *signIn) callback() *url.URL {
	return &url.URL{Path: cmp.Or(s.path, "/callback"), RawQuery: s.query.Encode()}
}

// begin starts a sign-in and prepares the callback the provider would send.
func begin(t *testing.T, changes ...func(*oidc.Config)) *signIn {
	t.Helper()
	scene := &signIn{fake: newFakeProvider(t), clock: clock.NewManualClock(epoch)}
	store, err := svcsession.NewMemoryStore(svcsession.Config{
		IdleTimeout: 2 * time.Hour, AbsoluteTimeout: 8 * time.Hour, Clock: scene.clock,
	})
	if err != nil {
		t.Fatalf("NewMemoryStore: %v", err)
	}
	scene.store = store
	changes = append(changes, func(cfg *oidc.Config) { cfg.Clock = scene.clock })
	scene.flow, err = oidc.NewFlow(scene.fake.discover(t, changes...), store, oidc.FlowConfig{})
	if err != nil {
		t.Fatalf("NewFlow: %v", err)
	}
	start, err := scene.flow.Start(t.Context())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	sent, err := url.Parse(start.URL)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	scene.id = start.Session.ID()
	scene.query = url.Values{"state": {sent.Query().Get("state")}, "code": {plantedCode}}
	scene.fake.token["id_token"] = mint(t, signingKeys()[0], "k1", scene.fake.claims(sent.Query().Get("nonce"), nil))
	return scene
}

// TestFlowSignsIn is the ordinary path, and what is left of it: a new
// identifier, no trace of the sign-in, and the application's own data.
func TestFlowSignsIn(t *testing.T) {
	t.Parallel()
	scene := begin(t)
	pending, err := scene.store.Load(t.Context(), scene.id)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := scene.store.Save(t.Context(), pending.Set("return_to", "/inbox")); err != nil {
		t.Fatalf("Save: %v", err)
	}
	login, err := scene.flow.Finish(t.Context(), scene.id, scene.callback())
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if login.Claims.Subject() != "alice" || login.Tokens.Access.RevealString() != plantedAccess {
		t.Errorf("Finish = %v", login)
	}
	if login.Session.ID().Equal(scene.id) || login.Session.Subject() != "" {
		t.Error("the session was not rotated, or the flow named the user itself")
	}
	stored, err := scene.store.Load(t.Context(), login.Session.ID())
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if data := stored.Data(); len(data) != 1 || data["return_to"] != "/inbox" {
		t.Errorf("keys left in the session: %v", stored.Keys())
	}
}

// TestFlowRefusesBeforeAnyRequest covers the callbacks that must cost the
// provider nothing.
func TestFlowRefusesBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		change func(*testing.T, *signIn)
		want   errs.Code
		// alive says the sign-in survives, for the browser it belongs to.
		alive bool
	}{
		"a forged state": {func(_ *testing.T, s *signIn) { s.query.Set("state", oidc.NewState()) }, coreoidc.CodeStateMismatch, true},
		"no state":       {func(_ *testing.T, s *signIn) { s.query.Del("state") }, coreoidc.CodeStateMismatch, true},
		"an empty state": {func(_ *testing.T, s *signIn) { s.query.Set("state", "") }, coreoidc.CodeStateMismatch, true},
		"two states":     {func(_ *testing.T, s *signIn) { s.query.Add("state", "x") }, coreoidc.CodeCallbackInvalid, true},
		"two codes":      {func(_ *testing.T, s *signIn) { s.query.Add("code", "x") }, coreoidc.CodeCallbackInvalid, true},
		"another browser": {func(t *testing.T, s *signIn) {
			other, err := s.flow.Start(t.Context())
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			s.id = other.Session.ID()
		}, coreoidc.CodeStateMismatch, true},
		"no cookie": {func(_ *testing.T, s *signIn) { s.id = coresession.ID{} }, coreoidc.CodeStateMismatch, true},
		"a session that started nothing": {func(t *testing.T, s *signIn) {
			fresh, err := s.store.New(t.Context())
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			s.id = fresh.ID()
			s.query.Set("state", "")
		}, coreoidc.CodeStateMismatch, true},
		"another provider's path": {func(_ *testing.T, s *signIn) { s.path = "/callback/other" }, coreoidc.CodeCallbackInvalid, true},
		"too late":                {func(_ *testing.T, s *signIn) { s.clock.Advance(11 * time.Minute) }, coreoidc.CodeFlowExpired, false},
		"another issuer":          {func(_ *testing.T, s *signIn) { s.query.Set("iss", "https://evil.example") }, coreoidc.CodeIssuerMismatch, false},
		"no code":                 {func(_ *testing.T, s *signIn) { s.query.Del("code") }, coreoidc.CodeCallbackInvalid, false},
		"the user declined": {func(_ *testing.T, s *signIn) {
			s.query.Set("error", "access_denied")
			s.query.Set("error_description", "planted")
		}, coreoidc.CodeProviderRefused, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scene := begin(t)
			original, before := scene.id, scene.fake.count("")
			tc.change(t, scene)
			login, err := scene.flow.Finish(t.Context(), scene.id, scene.callback())
			if !errs.HasCode(err, tc.want) || !login.Tokens.Access.IsZero() {
				t.Errorf("Finish = (%v, %v), want code %v", login, err, tc.want)
			}
			noLeak(t, err)
			if got := scene.fake.count("") - before; got != 0 {
				t.Errorf("the callback cost %d requests", got)
			}
			if _, lerr := scene.store.Load(t.Context(), original); (lerr == nil) != tc.alive {
				t.Errorf("the sign-in is alive = %t, want %t", lerr == nil, tc.alive)
			}
		})
	}
}

// TestAReplayedCallbackIsRefused plays the same callback twice, then many times
// at once: one exchange, whoever wins.
func TestAReplayedCallbackIsRefused(t *testing.T) {
	t.Parallel()
	scene := begin(t)
	if _, err := scene.flow.Finish(t.Context(), scene.id, scene.callback()); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	before := scene.fake.count("")
	if _, err := scene.flow.Finish(t.Context(), scene.id, scene.callback()); !errs.HasCode(err, coreoidc.CodeStateMismatch) {
		t.Errorf("replay: err = %v, want StateMismatch", err)
	}
	if got := scene.fake.count("") - before; got != 0 {
		t.Errorf("the replay cost %d requests", got)
	}

	raced := begin(t)
	var won atomic.Int32
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			_, err := raced.flow.Finish(t.Context(), raced.id, raced.callback())
			if err == nil {
				won.Add(1)
			} else if !errs.HasCode(err, coreoidc.CodeStateMismatch) {
				t.Errorf("a loser: err = %v, want StateMismatch", err)
			}
		})
	}
	group.Wait()
	if won.Load() != 1 || raced.fake.count("/token") != 1 {
		t.Errorf("%d callbacks won and %d codes were exchanged, want 1 and 1", won.Load(), raced.fake.count("/token"))
	}
}

// TestFlowRequiresWhatWasAsked covers an exchange that succeeds and identifies
// nobody.
func TestFlowRequiresWhatWasAsked(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		idToken func(*testing.T, *signIn) any
		want    errs.Code
	}{
		"no ID token": {func(*testing.T, *signIn) any { return nil }, coreoidc.CodeIDTokenMissing},
		"another sign-in's ID token": {func(t *testing.T, s *signIn) any {
			return mint(t, signingKeys()[0], "k1", s.fake.claims(oidc.NewNonce(), nil))
		}, coreoidc.CodeNonceMismatch},
		"an ID token under an unknown key": {func(t *testing.T, s *signIn) any {
			var key *rsa.PrivateKey = signingKeys()[1]
			return mint(t, key, "k9", s.fake.claims(oidc.NewNonce(), nil))
		}, coreoidc.CodeKeyUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scene := begin(t)
			scene.fake.token["id_token"] = tc.idToken(t, scene)
			login, err := scene.flow.Finish(t.Context(), scene.id, scene.callback())
			if !errs.HasCode(err, tc.want) || !login.Tokens.Access.IsZero() {
				t.Errorf("Finish = (%v, %v), want code %v", login, err, tc.want)
			}
			noLeak(t, err)
		})
	}
}

// TestTheResponseIssuerIsRequiredWhenAnnounced is RFC 9207 §2.4: silence from a
// provider that promised to name itself is a refusal.
func TestTheResponseIssuerIsRequiredWhenAnnounced(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		announced bool
		required  bool
		iss       string
		accepted  bool
	}{
		"announced and right":  {announced: true, iss: "own", accepted: true},
		"announced and absent": {announced: true},
		"required and right":   {required: true, iss: "own", accepted: true},
		"required and absent":  {required: true},
		"silent and right":     {iss: "own", accepted: true},
		"silent and absent":    {accepted: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeProvider(t)
			fake.discovery["authorization_response_iss_parameter_supported"] = tc.announced
			store, err := svcsession.NewMemoryStore(svcsession.Config{IdleTimeout: time.Hour, AbsoluteTimeout: 2 * time.Hour})
			if err != nil {
				t.Fatalf("NewMemoryStore: %v", err)
			}
			flow, err := oidc.NewFlow(fake.discover(t, func(cfg *oidc.Config) {
				cfg.Scopes, cfg.RequireResponseIssuer = []string{"email"}, tc.required
			}), store, oidc.FlowConfig{})
			if err != nil {
				t.Fatalf("NewFlow: %v", err)
			}
			start, err := flow.Start(t.Context())
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			sent, err := url.Parse(start.URL)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			query := url.Values{"state": sent.Query()["state"], "code": {plantedCode}}
			if tc.iss != "" {
				query.Set("iss", fake.issuer())
			}
			_, err = flow.Finish(t.Context(), start.Session.ID(), &url.URL{Path: "/callback", RawQuery: query.Encode()})
			if tc.accepted && err != nil || !tc.accepted && !errs.HasCode(err, coreoidc.CodeIssuerMismatch) {
				t.Errorf("Finish err = %v, accepted = %t", err, tc.accepted)
			}
		})
	}
}

// TestTheCallbackIsTheRedirectURL covers the spellings of one path, and an
// address that is not there.
func TestTheCallbackIsTheRedirectURL(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		redirect string
		callback string
		accepted bool
	}{
		"the same path":             {"https://app.example/callback/a", "/callback/a", true},
		"no path is the root":       {"https://app.example", "/", true},
		"a public address":          {"https://app.example/callback/a", "https://app.example/callback/a", true},
		"another case":              {"https://app.example/callback/a", "/callback/A", false},
		"a trailing slash":          {"https://app.example/callback/a", "/callback/a/", false},
		"an escaped slash":          {"https://app.example/callback/a", "/callback%2Fa", false},
		"the path without a prefix": {"https://app.example/auth/callback", "/callback", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			scene := begin(t, func(cfg *oidc.Config) { cfg.RedirectURL = tc.redirect })
			callback, err := url.Parse(tc.callback)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			callback.RawQuery = scene.query.Encode()
			_, err = scene.flow.Finish(t.Context(), scene.id, callback)
			if tc.accepted && err != nil || !tc.accepted && !errs.HasCode(err, coreoidc.CodeCallbackInvalid) {
				t.Errorf("Finish err = %v, accepted = %t", err, tc.accepted)
			}
		})
	}
	scene := begin(t)
	if _, err := scene.flow.Finish(t.Context(), scene.id, nil); !errs.HasCode(err, coreoidc.CodeCallbackInvalid) {
		t.Errorf("no address: err = %v, want CallbackInvalid", err)
	}
}

// TestIdentityNamesTheIssuer pins the key a user is stored under: the same
// subject at two providers is two people, and nobody is not a key.
func TestIdentityNamesTheIssuer(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for range 2 {
		scene := begin(t)
		login, err := scene.flow.Finish(t.Context(), scene.id, scene.callback())
		if err != nil {
			t.Fatalf("Finish: %v", err)
		}
		key, ok := login.Identity()
		if !ok || key != scene.fake.issuer()+"#alice" {
			t.Errorf("Identity = (%q, %t), want the issuer, # and alice", key, ok)
		}
		seen[key] = true
	}
	if len(seen) != 2 {
		t.Errorf("two providers gave %d keys", len(seen))
	}
	scene := begin(t, func(cfg *oidc.Config) { cfg.Scopes = []string{"read:user"} })
	login, err := scene.flow.Finish(t.Context(), scene.id, scene.callback())
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if key, ok := login.Identity(); ok || key != "" {
		t.Errorf("with no ID token, Identity = (%q, %t)", key, ok)
	}
}

// TestNewFlowRefusals covers the constructor.
func TestNewFlowRefusals(t *testing.T) {
	t.Parallel()
	scene := begin(t)
	provider := scene.fake.discover(t)
	machine := scene.fake.discover(t, func(cfg *oidc.Config) { cfg.RedirectURL = "" })
	for name, build := range map[string]func() (*oidc.Flow, error){
		"no provider":     func() (*oidc.Flow, error) { return oidc.NewFlow(nil, scene.store, oidc.FlowConfig{}) },
		"no store":        func() (*oidc.Flow, error) { return oidc.NewFlow(provider, nil, oidc.FlowConfig{}) },
		"no redirect URL": func() (*oidc.Flow, error) { return oidc.NewFlow(machine, scene.store, oidc.FlowConfig{}) },
		"two hours": func() (*oidc.Flow, error) {
			return oidc.NewFlow(provider, scene.store, oidc.FlowConfig{TTL: 2 * time.Hour})
		},
	} {
		if _, err := build(); !errs.HasCode(err, coreoidc.CodeConfigInvalid) {
			t.Errorf("%s: err = %v, want ConfigInvalid", name, err)
		}
	}
}

// brokenStore is a store whose backend is gone.
type brokenStore struct{ coresession.Store }

// New fails.
func (brokenStore) New(context.Context) (coresession.SessionValue, error) {
	return coresession.SessionValue{}, coresession.StoreUnavailable
}

// Load fails.
func (brokenStore) Load(context.Context, coresession.ID) (coresession.SessionValue, error) {
	return coresession.SessionValue{}, coresession.StoreUnavailable
}

// TestABrokenStoreIsNotAForgedState pins that an outage is reported as one:
// telling every user "this is not your sign-in" would hide it.
func TestABrokenStoreIsNotAForgedState(t *testing.T) {
	t.Parallel()
	scene := begin(t)
	flow, err := oidc.NewFlow(scene.fake.discover(t), brokenStore{}, oidc.FlowConfig{})
	if err != nil {
		t.Fatalf("NewFlow: %v", err)
	}
	if _, err := flow.Start(t.Context()); !errors.Is(err, coresession.StoreUnavailable) {
		t.Errorf("Start err = %v, want StoreUnavailable", err)
	}
	if _, err := flow.Finish(t.Context(), scene.id, scene.callback()); !errors.Is(err, coresession.StoreUnavailable) {
		t.Errorf("Finish err = %v, want StoreUnavailable", err)
	}
}
