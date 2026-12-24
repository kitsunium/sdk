package oidc_test

import (
	"fmt"
	"net/http"

	"github.com/kitsunium/sdk/pkg/v1/security/oidc"
	"github.com/kitsunium/sdk/pkg/v1/security/session"
)

// signIn is an application's two handlers: the flow, the session store, and the
// sealer that turns a session identifier into a cookie value.
type signIn struct {
	flow   *oidc.Flow
	store  session.Store
	sealer session.Sealer
}

// setCookie remembers id in the browser. Lax, not Strict: the provider's
// redirect to /callback comes from another site and has to carry it.
func (s signIn) setCookie(w http.ResponseWriter, id session.ID) error {
	sealed, err := s.sealer.Seal(id)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: "__Host-sid", Value: sealed, Path: "/",
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	return nil
}

// login sends the browser to the provider.
func (s signIn) login(w http.ResponseWriter, r *http.Request) {
	start, err := s.flow.Start(r.Context())
	if err == nil {
		err = s.setCookie(w, start.Session.ID())
	}
	if err != nil {
		http.Error(w, "the sign-in failed", http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, start.URL, http.StatusFound)
}

// callback completes the sign-in and opens the user's session.
func (s signIn) callback(w http.ResponseWriter, r *http.Request) {
	//: no cookie, or one this application did not seal, is the zero ID, which
	//: Finish refuses as StateMismatch.
	var id session.ID
	if cookie, err := r.Cookie("__Host-sid"); err == nil {
		id, _ = s.sealer.Open(cookie.Value)
	}
	login, err := s.flow.Finish(r.Context(), id, r.URL.Query())
	if err != nil {
		http.Error(w, "the sign-in failed", http.StatusUnauthorized)
		return
	}
	//: the identifier changes with the privilege, which is what stops fixation.
	user, err := s.store.Regenerate(r.Context(), login.Session.ID(), login.Claims.Subject())
	if err == nil {
		err = s.setCookie(w, user.ID())
	}
	if err != nil {
		http.Error(w, "the sign-in failed", http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

// The two handlers of a sign-in. Building the flow takes a Provider, from
// Discover, and a session store.
func Example() {
	var app signIn // flow, store and sealer are built once, at start

	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", app.login)
	mux.HandleFunc("GET /callback", app.callback)
	fmt.Println("GET /login, GET /callback")
	// Output: GET /login, GET /callback
}
