package oidc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/kitsunium/sdk/pkg/v1/security/oidc"
	"github.com/kitsunium/sdk/pkg/v1/security/secret"
	"github.com/kitsunium/sdk/pkg/v1/security/token"
)

// claim is one of the issuer's own claims and the value it must have.
type claim struct{ name, value string }

// jobGate lets the jobs of one project in, on one ref, by the token the CI
// gives a job.
type jobGate struct {
	issuer *oidc.Provider
	// project is compared by its numeric identifier: a name can be given up and
	// taken by somebody else.
	project claim
	// ref is compared fully qualified: a short name may be a branch's or a tag's.
	ref claim
}

// newJobGate reads the issuer's metadata. audience is what the job asks its
// token for, and names this server alone.
func newJobGate(ctx context.Context, issuer, audience string, project, ref claim) (*jobGate, error) {
	provider, err := oidc.Discover(ctx, oidc.Config{
		Issuer: issuer, ClientID: audience,
		AllowMissingNonce: true, // no sign-in asked for this token
	})
	if err != nil {
		return nil, err
	}
	return &jobGate{issuer: provider, project: project, ref: ref}, nil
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

// admit runs next for a job of the project, on the ref, and for nobody else.
func (g *jobGate) admit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		presented, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		claims, err := g.issuer.VerifyIDToken(r.Context(), secret.FromString(presented), "")
		if err != nil {
			http.Error(w, "the token was refused", http.StatusUnauthorized)
			return
		}
		//: a valid token says which job is asking; every project has some.
		if !g.project.holds(claims) || !g.ref.holds(claims) {
			http.Error(w, "this job may not deploy", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Verifying the token of a CI job, with no sign-in. The two issuers name their
// claims differently: GitHub's "ref" is fully qualified, and GitLab's is a short
// name that a tag can share with a branch, so there the claim is "ref_path".
func ExampleProvider_VerifyIDToken() {
	const audience = "https://deploy.example.com" // what the job asks its token for
	gitHub := func(ctx context.Context) (*jobGate, error) {
		return newJobGate(ctx, "https://token.actions.githubusercontent.com", audience,
			claim{"repository_id", "123456"}, claim{"ref", "refs/heads/main"})
	}
	gitLab := func(ctx context.Context) (*jobGate, error) {
		return newJobGate(ctx, "https://gitlab.com", audience,
			claim{"project_id", "42"}, claim{"ref_path", "refs/heads/main"})
	}
	_, _ = gitHub, gitLab // called once, at start: they read the issuer's metadata

	fmt.Println("POST /deploy, for one project and one ref")
	// Output: POST /deploy, for one project and one ref
}
