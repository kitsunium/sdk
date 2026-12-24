package oidc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/kitsunium/sdk/pkg/v1/security/oidc"
	"github.com/kitsunium/sdk/pkg/v1/security/secret"
	"github.com/kitsunium/sdk/pkg/v1/security/session"
)

// gitHubSite is where GitHub answers: the pages a browser sees, and the API.
type gitHubSite struct {
	web string
	api string
}

// issuer is the identifier GitHub's metadata gives, https://github.com/login/oauth,
// and the one its callback names. It is part of the key users are stored under.
func (g gitHubSite) issuer() string { return g.web + "/login/oauth" }

// flow returns the flow of a GitHub OAuth application. GitHub's discovery
// document is not written for one, so the endpoints are written here, and "openid" is not
// requested because no ID token would come.
func (g gitHubSite) flow(id string, password secret.Value, redirectURL string, store session.Store) (*oidc.Flow, error) {
	provider, err := oidc.NewProvider(oidc.Config{
		Issuer: g.issuer(), ClientID: id, ClientSecret: password,
		RedirectURL: redirectURL, Scopes: []string{"read:user", "user:email"},
		ClientAuth: oidc.ClientAuthPost,
	}, oidc.Endpoints{
		Authorization: g.issuer() + "/authorize",
		Token:         g.issuer() + "/access_token",
	})
	if err != nil {
		return nil, err
	}
	return oidc.NewFlow(provider, store, oidc.FlowConfig{})
}

// who asks GitHub's API whose access token this is. The key is made of the
// numeric id: a login can be renamed, and then taken by somebody else.
func (g gitHubSite) who(ctx context.Context, login oidc.Login) (key string, ok bool) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, g.api+"/user", http.NoBody)
	if err != nil {
		return "", false
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("Authorization", "Bearer "+login.Tokens.Access.RevealString())
	client := http.Client{
		Timeout: 10 * time.Second,
		//: the token goes to the API and nowhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		return "", false
	}
	defer func() { _ = response.Body.Close() }()
	var user struct {
		ID int64 `json:"id"`
	}
	err = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&user)
	if err != nil || response.StatusCode != http.StatusOK || user.ID <= 0 {
		return "", false
	}
	return g.issuer() + "#" + strconv.FormatInt(user.ID, 10), true
}

// Signing in with GitHub, which gives no ID token: Login.Identity names nobody,
// and the user is read from GitHub's API before the session is bound to it. The
// handlers are the package example's.
func Example_gitHub() {
	site := gitHubSite{web: "https://github.com", api: "https://api.github.com"}

	store, err := session.NewMemoryStore(session.Config{IdleTimeout: 30 * time.Minute, AbsoluteTimeout: 12 * time.Hour})
	if err != nil {
		fmt.Println("the session store was refused")
		return
	}
	flow, err := site.flow("client-id", secret.FromString("client-secret"), "https://app.example/callback", store)
	if err != nil {
		fmt.Println("the client was refused")
		return
	}

	app := signIn{flow: flow, store: store, who: site.who} // and the application's sealer
	mux := http.NewServeMux()
	app.routes(mux)
	fmt.Println("GET /login, GET /callback, GET /")
	// Output: GET /login, GET /callback, GET /
}
