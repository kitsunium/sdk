package oidc_test

import (
	"context"
	"fmt"
	"net/http"

	"github.com/kitsunium/sdk/pkg/v1/security/oidc"
	"github.com/kitsunium/sdk/pkg/v1/security/session"
)

const (
	// userCookie holds the session of somebody who is signed in.
	userCookie = "__Host-sid"
	// flowCookie holds a sign-in under way. It has a name of its own so that
	// starting a sign-in does not end the session already open.
	flowCookie = "__Host-signin"
)

// signIn is an application's handlers: the flow, the session store, and the
// sealer that turns a session identifier into a cookie value.
type signIn struct {
	flow   *oidc.Flow
	store  session.Store
	sealer session.Sealer
	// who names the user a sign-in identified, and says when it identified
	// nobody.
	who func(ctx context.Context, login oidc.Login) (key string, ok bool)
}

// byIDToken is who for a provider that issues ID tokens: the issuer and the
// subject, because a subject alone is unique at one provider only.
func byIDToken(_ context.Context, login oidc.Login) (key string, ok bool) {
	return login.Identity()
}

// setCookie remembers id in the browser for maxAge seconds, or until it closes
// when maxAge is zero. Lax, not Strict: the provider's redirect to /callback
// comes from another site and has to carry it.
func (s signIn) setCookie(w http.ResponseWriter, name string, id session.ID, maxAge int) error {
	sealed, err := s.sealer.Seal(id)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: sealed, Path: "/", MaxAge: maxAge,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	return nil
}

// cookie reads the identifier a cookie holds. No cookie, or one this
// application did not seal, is the zero ID, which names no session.
func (s signIn) cookie(r *http.Request, name string) session.ID {
	var id session.ID
	if cookie, err := r.Cookie(name); err == nil {
		id, _ = s.sealer.Open(cookie.Value)
	}
	return id
}

// login sends the browser to the provider.
func (s signIn) login(w http.ResponseWriter, r *http.Request) {
	start, err := s.flow.Start(r.Context())
	if err == nil {
		err = s.setCookie(w, flowCookie, start.Session.ID(), int(oidc.DefaultFlowTTL.Seconds()))
	}
	if err != nil {
		http.Error(w, "the sign-in failed", http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, start.URL, http.StatusFound)
}

// callback completes the sign-in and opens the user's session.
func (s signIn) callback(w http.ResponseWriter, r *http.Request) {
	login, err := s.flow.Finish(r.Context(), s.cookie(r, flowCookie), r.URL)
	if err != nil {
		http.Error(w, "the sign-in failed", http.StatusUnauthorized)
		return
	}
	key, ok := s.who(r.Context(), login)
	if !ok {
		_ = s.store.Destroy(r.Context(), login.Session.ID())
		http.Error(w, "the sign-in identified nobody", http.StatusUnauthorized)
		return
	}
	//: the identifier changes with the privilege, which is what stops fixation.
	user, err := s.store.Regenerate(r.Context(), login.Session.ID(), key)
	if err == nil {
		//: the session this browser had before is over.
		err = s.store.Destroy(r.Context(), s.cookie(r, userCookie))
	}
	if err == nil {
		err = s.setCookie(w, userCookie, user.ID(), 0)
	}
	if err != nil {
		http.Error(w, "the sign-in failed", http.StatusBadGateway)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: flowCookie, Path: "/", MaxAge: -1, Secure: true, HttpOnly: true})
	http.Redirect(w, r, "/", http.StatusFound)
}

// home is a page for signed-in users. A session is not enough: an anonymous
// one loads as well, and only a subject says who it belongs to.
func (s signIn) home(w http.ResponseWriter, r *http.Request) {
	current, err := s.store.Load(r.Context(), s.cookie(r, userCookie))
	if err != nil || current.Subject() == "" {
		http.Error(w, "nobody is signed in", http.StatusUnauthorized)
		return
	}
	_, _ = fmt.Fprint(w, current.Subject())
}

// routes registers the three handlers. /callback is the flow's RedirectURL; a
// second provider has a flow, a /login and a /callback of its own.
func (s signIn) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /login", s.login)
	mux.HandleFunc("GET /callback", s.callback)
	mux.HandleFunc("GET /{$}", s.home)
}

// The handlers of a sign-in. Building the flow takes a Provider, from Discover,
// and a session store.
func Example() {
	app := signIn{who: byIDToken} // flow, store and sealer are built once, at start

	mux := http.NewServeMux()
	app.routes(mux)
	fmt.Println("GET /login, GET /callback, GET /")
	// Output: GET /login, GET /callback, GET /
}
