package entitlement

import (
	"crypto/rsa"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/kitsunium/sdk/internal/kernel/errs"

	coreent "github.com/kitsunium/sdk/framework/internal/core/entitlement"
)

// maxGitLabTokenLifetime bounds how long a GitLab job token may claim to be
// valid. GitLab sets a token's expiry to its job's timeout, so GitHub's bound
// would refuse ordinary jobs. ADR 0264 §5: to be confirmed on a real job.
const maxGitLabTokenLifetime time.Duration = 3 * time.Hour

// gitLabKeysPath is where every GitLab instance publishes its signing keys,
// under its issuer.
const gitLabKeysPath string = "/oauth/discovery/keys"

// gitLabClaims is the part of a GitLab job token this package reads.
//
// GitLab also sends the login, the email and the identities of whoever started
// the job, and paths that are a login for a personal namespace. None is declared
// here, `sub` included, so none can be kept, logged or put in a refusal.
type gitLabClaims struct {
	// Issuer is the instance that signed the token.
	Issuer string `json:"iss"`
	// Audience is who the token was minted for.
	Audience audienceClaim `json:"aud"`
	// NamespaceID is the entitlement key: the id of the project's namespace,
	// which a rename does not change.
	NamespaceID string `json:"namespace_id"`
	// JobNamespaceID is the namespace of the project running the job. GitLab
	// sends it since 18.4; a token without it is refused.
	JobNamespaceID string `json:"job_namespace_id"`
	// ExpiresAt, IssuedAt and NotBefore are NumericDate seconds.
	ExpiresAt int64 `json:"exp"`
	// IssuedAt is when the instance minted the token.
	IssuedAt int64 `json:"iat"`
	// NotBefore is when the token becomes usable.
	NotBefore int64 `json:"nbf"`
}

// issuerClaim is the one claim read before a signature is checked: it chooses
// which signed entry to check the token against, and nothing else.
type issuerClaim struct {
	// Issuer is what the token says of itself.
	Issuer string `json:"iss"`
}

// gitLabToken returns the job's ID token, from the variable the product names,
// or the empty string when this is not a GitLab job that declares one.
func (s *Service) gitLabToken() string {
	//: A product that names no variable has GitLab switched off.
	if s.product == nil || s.product.GitLabTokenVariable == "" {
		//: Nothing to read.
		return ""
	}
	//: GitLab writes the token here; nothing trusts it yet.
	return os.Getenv(s.product.GitLabTokenVariable)
}

// gitLabProof authenticates the job's token against the instance the vendor
// signed for.
//
// The order is the security property: the token's issuer is matched to the
// signed list before any request leaves, and the keys are fetched from the
// list's entry.
func (s *Service) gitLabProof(roster *coreent.RosterValue, now time.Time) (proof ciProof, err error) {
	raw := s.gitLabToken()
	issuer, host, issuerErr := signedGitLabIssuer(raw, roster)
	//: No signed instance, no request.
	if issuerErr != nil {
		//: Propagate the refusal.
		return ciProof{}, issuerErr
	}

	keys, keysErr := s.publishedKeys(directGetter{client: s.client}, issuer+gitLabKeysPath)
	//: A token that cannot be checked proves nothing.
	if keysErr != nil {
		//: Propagate the unverifiable case.
		return ciProof{}, keysErr
	}

	claims, verifyErr := verifyGitLabToken(raw, keys, issuer, s.product.audience(), now)
	//: Forged, minted for something else, or outside its window.
	if verifyErr != nil {
		//: Propagate the refusal.
		return ciProof{}, verifyErr
	}

	account := coreent.CIAccountValue{Provider: coreent.CIProviderGitLab, Host: host, ID: claims.NamespaceID}
	//: The subject is the account key: a path would name a person whenever the
	//: namespace is a personal one.
	return ciProof{
		account:   account,
		subject:   account.Key(),
		expiresAt: time.Unix(claims.ExpiresAt, 0),
	}, nil
}

// signedGitLabIssuer returns the roster's entry for the instance the token names
// and that instance's host, refusing a token of any other.
//
// The claim is read before the signature can be checked, so it is used for one
// thing only: choosing which signed entry to check the token against. A forged
// one chooses an instance whose keys did not sign it.
func signedGitLabIssuer(raw string, roster *coreent.RosterValue) (issuer, host string, err error) {
	_, header, payload, _, splitErr := jwtSegments(raw)
	//: Not a token.
	if splitErr != nil {
		//: Propagate the structural failure.
		return "", "", splitErr
	}
	//: An algorithm this verifier refuses is refused before a request too.
	if _, headerErr := checkHeader(header); headerErr != nil {
		//: Propagate the header failure.
		return "", "", headerErr
	}
	claimed, decodeErr := strictUnmarshal[issuerClaim](payload, "token issuer")
	//: No issuer to match.
	if decodeErr != nil {
		//: Propagate the decode failure.
		return "", "", decodeErr
	}

	host, usable := coreent.GitLabHost(claimed.Issuer)
	//: Byte for byte: a tolerance here would accept an instance nobody signed
	//: for. The host is named only when it is one, so a refusal never repeats
	//: arbitrary text out of an unverified token.
	if !usable || !slices.Contains(roster.GitLabIssuers, claimed.Issuer) {
		//: Refuse an instance the vendor did not list.
		return "", "", refuse(coreent.ErrCIUnverifiable,
			errs.String("stage", "check_issuer"),
			errs.String("condition", "the roster lists no such GitLab issuer"),
			errs.String("host", host),
			errs.Int("listed_issuers", len(roster.GitLabIssuers)))
	}
	//: An instance the vendor signed for.
	return claimed.Issuer, host, nil
}

// verifyGitLabToken authenticates a GitLab job token of one instance and returns
// the claims this package acts on.
func verifyGitLabToken(raw string, keys map[string]*rsa.PublicKey, issuer, audience string, now time.Time) (claims *gitLabClaims, err error) {
	payload, authErr := authenticatedPayload(raw, keys)
	//: Nothing in the payload is worth reading.
	if authErr != nil {
		//: Propagate the authentication failure.
		return nil, authErr
	}
	decoded, decodeErr := strictUnmarshal[gitLabClaims](payload, "token payload")
	//: A payload that does not decode cannot be acted on.
	if decodeErr != nil {
		//: Propagate the decode failure.
		return nil, decodeErr
	}
	//: The keys were this issuer's, so the token must be too.
	if decoded.Issuer != issuer {
		//: Refuse another instance.
		return nil, refuse(coreent.ErrCIUnverifiable,
			errs.String("stage", "check_claims"),
			errs.String("condition", "signed by one instance and issued by another"))
	}
	//: A token minted for another service must not be usable here.
	if audienceErr := checkAudience(&decoded.Audience, audience); audienceErr != nil {
		//: Propagate the refusal.
		return nil, audienceErr
	}
	//: The account must be one a roster key can name.
	if namespaceErr := checkNamespace(&decoded); namespaceErr != nil {
		//: Propagate the refusal.
		return nil, namespaceErr
	}
	times := tokenTimes{expiresAt: decoded.ExpiresAt, issuedAt: decoded.IssuedAt, notBefore: decoded.NotBefore}
	//: Timing last, under GitLab's own ceiling.
	if timingErr := times.check(maxGitLabTokenLifetime, now); timingErr != nil {
		//: Propagate the refusal.
		return nil, timingErr
	}
	//: A token this instance signed, minted for us, inside its window.
	return &decoded, nil
}

// checkNamespace refuses a token whose namespace cannot carry an entitlement.
func checkNamespace(claims *gitLabClaims) error {
	//: The host plays no part in an id's shape, so a fixed one asks the
	//: question. Nothing quotes the claim: if it is not an id, it may be a path.
	account := coreent.CIAccountValue{Provider: coreent.CIProviderGitLab, Host: "gitlab.com", ID: claims.NamespaceID}
	if account.Key() == "" {
		//: Refuse a token with no immutable id.
		return refuse(coreent.ErrCIUnverifiable,
			errs.String("stage", "check_claims"),
			errs.String("condition", "no decimal namespace id to match an entitlement against"))
	}
	//: The token has to name the namespace that runs the job.
	if claims.JobNamespaceID == "" {
		//: Refuse an instance older than the claim.
		return refuse(coreent.ErrCIUnverifiable,
			errs.String("stage", "check_claims"),
			errs.String("condition", "the token has no job_namespace_id, which needs GitLab 18.4 or later"))
	}
	//: The seat covers an account's own jobs.
	if claims.JobNamespaceID != claims.NamespaceID {
		//: Refuse a seat spent outside its own account.
		return refuse(coreent.ErrCIUnverifiable,
			errs.String("stage", "check_claims"),
			errs.String("condition", "the job runs in another namespace than the one it would be entitled by"))
	}
	//: One account, and the job is its own.
	return nil
}

// directGetter performs a GET that must be answered by the address it names.
//
// The key set's address comes from the signed roster; a redirect would replace it
// with one nobody signed.
type directGetter struct {
	// client performs the request.
	client Getter
}

// Get retrieves a URL, refusing an answer that came from another one.
func (d directGetter) Get(url string) (resp *http.Response, err error) {
	client := d.client
	//: The default client is told not to follow: the 3xx then comes back as an
	//: answer that is not a 200.
	if following, ok := client.(*http.Client); ok && following != nil {
		direct := *following
		direct.CheckRedirect = func(*http.Request, []*http.Request) error {
			//: Hand back the redirect itself.
			return http.ErrUseLastResponse
		}
		client = &direct
	}

	resp, getErr := client.Get(url)
	//: The transport's own failure.
	if getErr != nil {
		//: Propagate it: the caller names what it was fetching.
		return nil, getErr
	}
	//: An injected Getter that answers nothing must not panic the CI path.
	if resp == nil || resp.Body == nil {
		//: Refuse the empty answer.
		return nil, refuse(coreent.ErrCIUnverifiable,
			errs.String("stage", "fetch_jwks"),
			errs.String("condition", "the transport returned neither a response nor an error"))
	}
	//: Any other Getter may have followed one; its response says where it ended.
	if resp.Request != nil && resp.Request.URL != nil && resp.Request.URL.String() != url {
		closeBestEffort(resp.Body, url)
		//: Refuse keys the signed address did not serve.
		return nil, refuse(coreent.ErrCIUnverifiable,
			errs.String("stage", "fetch_jwks"),
			errs.String("condition", "the key set was answered by another address"))
	}
	//: The signed address's own answer.
	return resp, nil
}
