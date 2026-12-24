package oidc

import (
	"cmp"
	"context"
	"net/url"
	"strconv"
	"time"

	coreoidc "github.com/kitsunium/sdk/internal/core/security/oidc"
	"github.com/kitsunium/sdk/internal/core/security/secret"
	coresession "github.com/kitsunium/sdk/internal/core/security/session"
	coretoken "github.com/kitsunium/sdk/internal/core/security/token"
	"github.com/kitsunium/sdk/internal/kernel/errs"
)

// The session keys a sign-in in progress is kept under. Finish removes them
// before it makes a request.
const (
	keyState    string = "oidc.state"
	keyNonce    string = "oidc.nonce"
	keyVerifier string = "oidc.verifier"
	keyIssuer   string = "oidc.issuer"
	keyStarted  string = "oidc.started"
)

// callbackParameters are the parameters an authorization response may carry
// that this client reads. One of them sent twice has two meanings.
var callbackParameters = [...]string{"state", "code", "error", "iss"}

// Flow signs a browser in: a Provider, and a session store that remembers what
// was sent and forgets it the first time it comes back. It is safe for
// concurrent use.
//
// The browser is recognised by the session identifier, which travels in a
// cookie the application seals with a session.Sealer. Nothing here writes a
// cookie.
type Flow struct {
	// provider makes the requests.
	provider *Provider
	// store holds the sign-ins in progress, one anonymous session each.
	store coresession.Store
	// ttl is how long a sign-in may take.
	ttl time.Duration
	// path is the redirect URL's: a callback that arrived elsewhere is another
	// provider's.
	path string
}

// StartValue is a sign-in about to happen: the address to redirect to, and the
// session that has to come back.
type StartValue struct {
	// URL is where to send the browser. It holds the state and the nonce, which
	// only the matching session can use.
	URL string
	// Session is the anonymous session the callback must come back with. Seal its
	// identifier into a cookie; SameSite=Lax lets the provider's redirect carry it.
	Session coresession.SessionValue
}

// LoginValue is a sign-in that succeeded: what the provider issued, whom it
// identified, and the session to bind that user to.
type LoginValue struct {
	// Tokens are what the provider issued.
	Tokens coreoidc.TokensValue
	// Claims are the verified ID token's, zero when "openid" was not requested.
	Claims coretoken.ClaimsValue
	// Session is still anonymous, under a new identifier, with whatever the
	// application had stored in it. Store.Regenerate binds the user to it.
	Session coresession.SessionValue
}

// Identity is the key to store the user under and to bind the session to: the
// issuer, "#", and the subject. A subject is unique within its issuer only
// (OpenID Connect Core §5.7), and an issuer has no fragment, so two providers
// never give the same key.
//
// ok is false when no ID token identified anybody, as with GitHub: the key is
// then empty, and the application reads the user from the provider's own API.
func (l *LoginValue) Identity() (key string, ok bool) {
	issuer, subject := l.Claims.Issuer(), l.Claims.Subject()
	//: the zero claims, or a value no Flow returned.
	if issuer == "" || subject == "" {
		//: nobody.
		return "", false
	}
	//: the first "#" ends the issuer, whatever the subject holds.
	return issuer + "#" + subject, true
}

// NewFlow returns a flow over provider and store. The provider must have a
// redirect URL.
func NewFlow(provider *Provider, store coresession.Store, cfg FlowConfig) (flow *Flow, err error) {
	//: a nil dependency would fail at the first sign-in.
	if provider == nil || store == nil {
		//: name the pair.
		return nil, configInvalid("provider or store", "it is nil")
	}
	//: a client-credentials client signs nobody in.
	if provider.cfg.RedirectURL == "" {
		//: name the field.
		return nil, configInvalid("RedirectURL", "it is empty, so there is no authorization code flow")
	}
	ttl := cfg.TTL
	//: zero is the default, not "expired at once".
	if ttl == 0 {
		ttl = DefaultFlowTTL
	}
	//: a sign-in that never expires is a code waiting to be replayed.
	if ttl < 0 || ttl > MaxFlowTTL {
		//: name the field.
		return nil, configInvalid("TTL", "it is outside 0 to 1 hour")
	}
	redirect, rerr := parseAddress("RedirectURL", provider.cfg.RedirectURL)
	//: unreachable once the configuration was normalised; still typed.
	if rerr != nil {
		//: propagate.
		return nil, rerr
	}
	//: ready.
	return &Flow{provider: provider, store: store, ttl: ttl, path: pathOf(redirect)}, nil
}

// Start begins a sign-in: a new anonymous session holding a fresh state, nonce
// and code verifier, and the address to send the browser to.
//
// Every call creates a session, and a sign-in nobody finishes leaves one behind
// until it expires: run the store's session.Sweeper on a schedule, and limit
// how often one client may call the route.
func (f *Flow) Start(ctx context.Context) (start StartValue, err error) {
	state, nonce, verifier := NewState(), "", NewCodeVerifier()
	//: a nonce with no ID token to carry it back is refused by AuthCodeURL.
	if f.provider.cfg.wantsIDToken() {
		nonce = NewNonce()
	}
	address, aerr := f.provider.AuthCodeURL(state, nonce, verifier)
	//: built first: a refusal leaves no session behind.
	if aerr != nil {
		//: propagate.
		return StartValue{}, aerr
	}
	fresh, nerr := f.store.New(ctx)
	//: the store is unavailable.
	if nerr != nil {
		//: propagate the store's verdict.
		return StartValue{}, nerr
	}
	pending := fresh.
		Set(keyState, state).
		Set(keyNonce, nonce).
		Set(keyVerifier, verifier.RevealString()).
		Set(keyIssuer, f.provider.cfg.Issuer).
		Set(keyStarted, strconv.FormatInt(f.provider.cfg.Clock.Now().Unix(), 10))
	//: without this, no callback can ever match.
	if serr := f.store.Save(ctx, pending); serr != nil {
		//: propagate the store's verdict.
		return StartValue{}, serr
	}
	//: the caller seals the identifier and redirects.
	return StartValue{URL: address, Session: pending}, nil
}

// Finish completes the sign-in the callback answers. id names the browser's
// session. callback is the address the browser came back to: a handler passes
// its request's URL, and an application behind something that removes a path
// prefix, a proxy or http.StripPrefix, passes the public address instead,
// rebuilt from the path it received and never copied from RedirectURL.
//
// In order: the callback arrived at RedirectURL's path and is well formed; its state is this session's, compared
// in constant time; the session is consumed, so that a second callback finds
// nothing; the sign-in is recent; the issuer is the right one (RFC 9207); the
// provider reported no error. Only then is the code exchanged and, when
// "openid" was requested, the ID token verified. A refusal before that costs no
// request.
//
// A wrong state consumes nothing: otherwise anybody able to send a browser to
// the callback could cancel its sign-in.
func (f *Flow) Finish(ctx context.Context, id coresession.ID, callback *url.URL) (login LoginValue, err error) {
	//: RFC 9700 §4.4.2.2: another path is another provider's callback, or none.
	if callback == nil || pathOf(callback) != f.path {
		//: refused before the store is asked anything.
		return LoginValue{}, coreoidc.CallbackInvalid
	}
	query := callback.Query()
	//: RFC 6749 §3.1: no parameter more than once.
	for _, name := range callbackParameters {
		//: which of the two was meant is not guessed.
		if len(query[name]) > 1 {
			//: refused before the store is asked anything.
			return LoginValue{}, coreoidc.CallbackInvalid
		}
	}
	pending, consumed, cerr := f.consume(ctx, id, query.Get("state"))
	//: another browser, a forged state, a replay.
	if cerr != nil {
		//: propagate.
		return LoginValue{}, cerr
	}
	tokens, claims, lerr := f.complete(ctx, pending, query)
	//: the new session is known to nobody: remove it.
	if lerr != nil {
		//: even when the browser has already gone.
		if derr := f.store.Destroy(context.WithoutCancel(ctx), consumed.ID()); derr != nil {
			//: the refusal stays the verdict; the leftover expires on its own.
			lerr = errs.Wrap(lerr, errs.WrapParams{}, errs.String("leftover", "the consumed session was not destroyed"))
		}
		//: propagate.
		return LoginValue{}, lerr
	}
	//: still anonymous: who the user is for this application is its decision.
	return LoginValue{Tokens: tokens, Claims: claims, Session: consumed}, nil
}

// pathOf is u's path as it travels, "/" when it is empty: that is what a browser
// asks for then.
func pathOf(u *url.URL) string {
	//: escaped, so that "%2F" and "/" stay two paths.
	return cmp.Or(u.EscapedPath(), "/")
}

// consume checks the state against the session id names and takes the sign-in
// out of it. It returns the session as it was and the one that replaces it.
//
// Regenerate is what makes it happen once: it destroys the old identifier in
// one step, so that of two callbacks racing with the same cookie, one gets the
// verifier and the other a session that no longer exists.
func (f *Flow) consume(ctx context.Context, id coresession.ID, state string) (pending, consumed coresession.SessionValue, err error) {
	pending, lerr := f.store.Load(ctx, id)
	//: no cookie, a consumed sign-in, an expired one.
	if lerr != nil {
		//: a store that is down stays itself.
		return coresession.SessionValue{}, coresession.SessionValue{}, sessionGone(lerr)
	}
	expected, started := pending.Get(keyState)
	//: RFC 6749 §10.12. An empty state would match a session that never started
	//: a sign-in if it were not refused here.
	if !started || expected == "" || !sameText(state, expected) {
		//: nothing is consumed, nothing was requested.
		return coresession.SessionValue{}, coresession.SessionValue{}, coreoidc.StateMismatch
	}
	rotated, rerr := f.store.Regenerate(ctx, id, "")
	//: another callback got there first.
	if rerr != nil {
		//: a store that is down stays itself.
		return coresession.SessionValue{}, coresession.SessionValue{}, sessionGone(rerr)
	}
	consumed = rotated
	//: the verifier and the rest have served.
	for _, key := range [...]string{keyState, keyNonce, keyVerifier, keyIssuer, keyStarted} {
		consumed = consumed.Delete(key)
	}
	//: before any request: a crash must not leave them behind.
	if serr := f.store.Save(ctx, consumed); serr != nil {
		//: propagate the store's verdict.
		return coresession.SessionValue{}, coresession.SessionValue{}, serr
	}
	//: consumed.
	return pending, consumed, nil
}

// sessionGone turns "this session does not exist" into StateMismatch: to the
// application they are one event, a callback this browser did not start. Any
// other verdict of the store is returned as it is.
func sessionGone(err error) error {
	//: never minted, consumed, expired, or no cookie at all.
	if errs.HasCode(err, coresession.CodeNotFound) || errs.HasCode(err, coresession.CodeExpired) ||
		errs.HasCode(err, coresession.CodeInvalidID) {
		//: one verdict.
		return coreoidc.StateMismatch
	}
	//: the store is what failed.
	return err
}

// complete judges a callback whose state matched, and makes the requests.
func (f *Flow) complete(ctx context.Context, pending coresession.SessionValue, query url.Values) (tokens coreoidc.TokensValue, claims coretoken.ClaimsValue, err error) {
	//: too late, or from another issuer.
	if perr := f.checkPending(pending, query); perr != nil {
		//: propagate.
		return coreoidc.TokensValue{}, coretoken.ClaimsValue{}, perr
	}
	//: RFC 6749 §4.1.2.1: the user declined, or the client is misregistered.
	if query.Has("error") {
		//: a closed list of codes; the description is not copied.
		return coreoidc.TokensValue{}, coretoken.ClaimsValue{}, providerRefused(query.Get("error"))
	}
	code := query.Get("code")
	//: neither an error nor a code.
	if code == "" {
		//: nothing to exchange.
		return coreoidc.TokensValue{}, coretoken.ClaimsValue{}, coreoidc.CallbackInvalid
	}
	verifier, _ := pending.Get(keyVerifier)
	tokens, eerr := f.provider.Exchange(ctx, code, secret.FromString(verifier))
	//: refused by the provider, or by the client.
	if eerr != nil {
		//: propagate.
		return coreoidc.TokensValue{}, coretoken.ClaimsValue{}, eerr
	}
	//: plain OAuth 2.0 ends here: there is no ID token to verify, and one that
	//: came uninvited is left unverified in Tokens.
	if !f.provider.cfg.wantsIDToken() {
		//: the zero claims say nobody was identified.
		return tokens, coretoken.ClaimsValue{}, nil
	}
	nonce, _ := pending.Get(keyNonce)
	claims, verr := f.provider.VerifyIDToken(ctx, tokens.IDToken, nonce)
	//: the tokens are not returned beside a refusal.
	if verr != nil {
		//: propagate.
		return coreoidc.TokensValue{}, coretoken.ClaimsValue{}, verr
	}
	//: signed in.
	return tokens, claims, nil
}

// checkPending refuses a callback that came too late or from another issuer
// than the one the browser was sent to.
func (f *Flow) checkPending(pending coresession.SessionValue, query url.Values) error {
	text, _ := pending.Get(keyStarted)
	started, err := strconv.ParseInt(text, 10, 64)
	//: Start wrote it; anything else is a sign-in nobody can date.
	if err != nil || f.provider.cfg.Clock.Now().After(time.Unix(started, 0).Add(f.ttl)) {
		//: consumed all the same.
		return coreoidc.FlowExpired
	}
	issuer, _ := pending.Get(keyIssuer)
	//: two flows sharing a store: this callback is the other one's.
	if issuer != f.provider.cfg.Issuer {
		//: the mix-up RFC 9700 §4.4 describes.
		return coreoidc.IssuerMismatch
	}
	//: RFC 9207 §2.4: compared when it is there, required when announced or
	//: configured.
	if !query.Has("iss") {
		//: silence is only acceptable from a provider that promised nothing.
		if f.provider.returnsIssuer || f.provider.cfg.RequireResponseIssuer {
			//: refused.
			return coreoidc.IssuerMismatch
		}
		//: an older provider.
		return nil
	}
	//: exactly, as RFC 9207 §2.4 asks.
	if !sameText(query.Get("iss"), issuer) {
		//: the code belongs to another server.
		return coreoidc.IssuerMismatch
	}
	//: this sign-in's.
	return nil
}
