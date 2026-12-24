package app_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/kitsunium/sdk/framework/app"
	_ "github.com/kitsunium/sdk/framework/app/jobs"
	_ "github.com/kitsunium/sdk/framework/app/server"
	"github.com/kitsunium/sdk/pkg/v1/security/oidc"
	"github.com/kitsunium/sdk/pkg/v1/security/session"
)

const (
	// callbackPath is where the provider sends the browser back: the route of
	// the second endpoint, and the path of the provider's RedirectURL.
	callbackPath = "/login/callback"
	// userCookie holds the session of somebody who is signed in; pendingCookie
	// a sign-in under way, so that starting one leaves the open session alone.
	userCookie, pendingCookie = "sid", "signin"
)

// SignIn is what the endpoints of a sign-in share.
type SignIn struct {
	Flow   *oidc.Flow
	Store  session.Store
	Sealer session.Sealer
}

// Callback is the request the provider sends the browser back with. Each
// parameter keeps every value it was given: the flow refuses one given twice.
// They are secrets, which the framework then leaves out of what it shows.
type Callback struct {
	Code    []string `json:"-" query:"code" app:"secret"`
	State   []string `json:"-" query:"state" app:"secret"`
	Issuer  []string `json:"-" query:"iss"`
	Error   []string `json:"-" query:"error"`
	Pending string   `json:"-" cookie:"signin"`
	Current string   `json:"-" cookie:"sid"`
}

// address is the address the browser came back to, for the flow to check: the
// path the router matched, never the configured one, which would be compared
// with itself.
func (c *Callback) address() *url.URL {
	query := url.Values{"code": c.Code, "state": c.State, "iss": c.Issuer, "error": c.Error}
	return &url.URL{Path: callbackPath, RawQuery: query.Encode()}
}

// Credentials is the cookie of a signed-in browser.
type Credentials struct {
	Session string `json:"-" cookie:"sid"`
}

// Me is who is signed in.
type Me struct {
	User string `json:"user"`
}

// Start sends the browser to the provider.
func (s *SignIn) Start(ctx context.Context, _ app.Empty) (app.Empty, error) {
	start, err := s.Flow.Start(ctx)
	if err != nil {
		return app.Empty{}, app.Unavailable("the sign-in cannot start").Wrap(err)
	}
	if err := s.remember(ctx, pendingCookie, start.Session.ID(), int(oidc.DefaultFlowTTL.Seconds())); err != nil {
		return app.Empty{}, err
	}
	return app.Empty{}, app.RedirectExternal(ctx, start.URL)
}

// Finish opens the user's session and sends the browser home.
func (s *SignIn) Finish(ctx context.Context, in Callback) (app.Empty, error) {
	login, err := s.Flow.Finish(ctx, s.open(in.Pending), in.address())
	if err != nil {
		return app.Empty{}, app.Unauthenticated("the sign-in failed").Wrap(err)
	}
	key, ok := login.Identity()
	if !ok {
		return app.Empty{}, app.Unauthenticated("the sign-in identified nobody")
	}
	// The identifier changes with the privilege, which is what stops fixation.
	user, err := s.Store.Regenerate(ctx, login.Session.ID(), key)
	if err != nil {
		return app.Empty{}, err
	}
	// The session this browser had before is over.
	if err := s.Store.Destroy(ctx, s.open(in.Current)); err != nil {
		return app.Empty{}, err
	}
	if err := s.remember(ctx, userCookie, user.ID(), 0); err != nil {
		return app.Empty{}, err
	}
	app.ClearCookie(ctx, pendingCookie)
	return app.Empty{}, app.Redirect(ctx, "/me")
}

// Authenticate names the user of a session. One that merely loads proves
// nothing: a sign-in under way has one too, without a subject.
func (s *SignIn) Authenticate(ctx context.Context, in Credentials) (app.UID, app.Empty, error) {
	current, err := s.Store.Load(ctx, s.open(in.Session))
	if err != nil {
		return "", app.Empty{}, app.Unauthenticated("the session is not valid").Wrap(err)
	}
	return app.UID(current.Subject()), app.Empty{}, nil
}

// Me answers who is signed in.
func (s *SignIn) Me(ctx context.Context, _ app.Empty) (Me, error) {
	uid, _ := app.UserID(ctx)
	return Me{User: string(uid)}, nil
}

// Sweep drops the sessions that expired. A sign-in nobody finishes leaves one
// behind, which no request will load again: only this removes it.
func (s *SignIn) Sweep(ctx context.Context) error {
	sweeper, ok := s.Store.(session.Sweeper)
	if !ok {
		return nil // a store that expires its records by itself
	}
	_, err := sweeper.Sweep(ctx)
	return err
}

// remember keeps a session's identifier in the browser, sealed, for maxAge
// seconds, or until it closes when maxAge is zero. The framework makes the
// cookie HttpOnly, SameSite Lax — the provider's redirect has to carry it —
// and, outside dev, Secure.
func (s *SignIn) remember(ctx context.Context, name string, id session.ID, maxAge int) error {
	sealed, err := s.Sealer.Seal(id)
	if err != nil {
		return err
	}
	app.SetCookie(ctx, &http.Cookie{Name: name, Value: sealed, MaxAge: maxAge})
	return nil
}

// open reads the identifier a cookie holds. No cookie, or one this product
// did not seal, is the zero ID, which names no session.
func (s *SignIn) open(sealed string) session.ID {
	id, err := s.Sealer.Open(sealed)
	if err != nil {
		return session.ID{}
	}
	return id
}

// Service declares the two endpoints of the sign-in, one that asks for a user,
// and the job that sweeps the sessions. Each sign-in started creates one: the
// rate limit bounds how fast a client makes them and frees none, the job frees
// those that expired.
func (s *SignIn) Service() *app.Service {
	svc := app.NewService("accounts", "Signs users in with an identity provider.")
	svc.AuthHandler("session", s.Authenticate)
	svc.Endpoint("GET /login", s.Start, app.Name("login"), app.RateLimitPerClient(1, 10))
	svc.Endpoint("GET "+callbackPath, s.Finish, app.Name("callback"))
	svc.Endpoint("GET /me", s.Me, app.Name("me"), app.Auth())
	svc.Every("sweep-sessions", time.Hour, s.Sweep)
	return svc
}

// A sign-in is two endpoints that redirect: to the provider, and back into the
// product. Its Flow, Store and Sealer are built once, before the app starts.
func Example_signIn() {
	signIn := &SignIn{}
	a := app.NewApp("shop", signIn.Service())
	for _, n := range a.Graph().Nodes {
		if n.Endpoint != nil {
			fmt.Println(n.Endpoint.Method, n.Endpoint.Path)
		}
	}
	// Unordered output:
	// GET /login
	// GET /login/callback
	// GET /me
}
