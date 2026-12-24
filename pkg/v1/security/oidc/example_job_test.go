package oidc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/kitsunium/sdk/pkg/v1/security/oidc"
	"github.com/kitsunium/sdk/pkg/v1/security/secret"
	"github.com/kitsunium/sdk/pkg/v1/security/token"
)

// claim is one of the issuer's own claims and the value it must have.
type claim struct{ name, value string }

// jobGate lets in the jobs whose token, given by the CI, carries every required
// claim.
type jobGate struct {
	issuer   *oidc.Provider
	required []claim
}

// newJobGate reads the issuer's metadata. audience is what the job asks its
// token for, and names this server alone. required is what the job must be: at
// least the project, the ref and the event that started it.
func newJobGate(ctx context.Context, issuer, audience string, required ...claim) (*jobGate, error) {
	//: every job of every project has a valid token.
	if len(required) == 0 {
		return nil, errors.New("a gate that requires no claim is open")
	}
	provider, err := oidc.Discover(ctx, oidc.Config{
		Issuer: issuer, ClientID: audience,
		AllowMissingNonce: true, // no sign-in asked for this token
	})
	if err != nil {
		return nil, err
	}
	return &jobGate{issuer: provider, required: slices.Clone(required)}, nil
}

// holds reports whether the token carries c. An absent claim is a refusal, even
// when no value was configured.
func (c claim) holds(claims token.Claims) bool {
	got := text(claims, c.name)
	return got != "" && got == c.value
}

// text reads one of the issuer's own claims, "" when it is absent or no string.
func text(claims token.Claims, name string) string {
	var value string
	raw, _ := claims.PrivateRaw(name)
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}

// admit runs next for a job that carries every required claim, and for nobody
// else.
func (g *jobGate) admit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, presented, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "Bearer") { // a scheme has no case (RFC 9110 §11.1)
			http.Error(w, "the token was refused", http.StatusUnauthorized)
			return
		}
		claims, err := g.issuer.VerifyIDToken(r.Context(), secret.FromString(presented), "")
		if err != nil {
			http.Error(w, "the token was refused", http.StatusUnauthorized)
			return
		}
		//: a valid token says which job is asking; every project has some.
		for _, required := range g.required {
			if !required.holds(claims) {
				http.Error(w, "this job may not deploy", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Verifying the token of a CI job, with no sign-in. Three claims decide: the
// project, by its number; the ref, fully qualified, which is "ref" at GitHub and
// "ref_path" at GitLab; and the event, because a push is not the only thing that
// starts a job on the main branch.
func ExampleProvider_VerifyIDToken() {
	const audience = "https://deploy.example.com" // what the job asks its token for
	gitHub := func(ctx context.Context) (*jobGate, error) {
		return newJobGate(ctx, "https://token.actions.githubusercontent.com", audience,
			claim{"repository_id", "123456"}, claim{"ref", "refs/heads/main"}, claim{"event_name", "push"})
	}
	gitLab := func(ctx context.Context) (*jobGate, error) {
		return newJobGate(ctx, "https://gitlab.com", audience,
			claim{"project_id", "42"}, claim{"ref_path", "refs/heads/main"}, claim{"pipeline_source", "push"})
	}
	_, _ = gitHub, gitLab // called once, at start: they read the issuer's metadata

	fmt.Println("POST /deploy, for one project, one ref and one event")
	// Output: POST /deploy, for one project, one ref and one event
}
