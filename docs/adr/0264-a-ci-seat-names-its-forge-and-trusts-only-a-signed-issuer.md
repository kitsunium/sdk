# ADR 0264 — a CI seat names its forge, and trusts only a signed issuer

- **Status**: Proposed on 2026-12-19 — implemented in the same change (`framework/internal/core/entitlement/ciaccount.go`, `framework/internal/core/entitlement/roster.go`, `framework/internal/service/entitlement/gitlab.go`, `framework/internal/service/entitlement/ciseat.go`, `framework/entitlement`), for the owner to accept or refuse before it merges; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-19
- **Deciders**: kitsunium maintainers
- **Area**: framework
- **Need**: decision
- **Amends**: [ADR 0079](0079-the-entitlement-split-x-sys-was-never-in-the-mechanism.md) (the CI seat, GitHub Actions only until now)
- **Related**: [ADR 0091](0091-a-single-trust-anchor-is-a-key-with-no-way-out.md) (what may choose a trust anchor), [ADR 0158](0158-distribution-mechanisms-are-the-frameworks-not-the-sdks.md) §2 (RS256 stays local to the CI seat)

## Context

A CI seat lets a run prove which account it belongs to with an OIDC token its
forge signed, so no key is stored on a runner. Only GitHub Actions had one: one
issuer, one key-set address, one 30-minute ceiling, and roster accounts keyed
by a bare number. A GitLab job was refused unless it carried a device key.

What GitLab does, from its documentation ("OpenID Connect (OIDC) Authentication
Using ID Tokens", read on 2026-12-19, see References):

- the job declares `id_tokens:` with a name and an `aud`, and the token arrives
  in the environment variable of that name — there is no mint request;
- `iss` is the domain of the GitLab **instance**: there are as many issuers as
  instances, and anyone can run one;
- the token is signed with RS256;
- it expires at the job's timeout, or after 5 minutes when there is none — far
  past GitHub's few minutes;
- `namespace_id` is a string, stable across renames; the paths are not;
- it carries `user_login`, `user_email` and `user_identities`.

An instance being anyone's is the whole difference. Reading the issuer out of
the token and fetching its keys would let a token nominate its own trust anchor.

## Decision

1. **A CI provider is a set of parameters over one verifier.** Structure,
   header, signature, audience and times are checked by the same code for both
   forges. What differs is named: where the token comes from, which issuer is
   accepted, where its keys are, how long it may claim to live, and which claim
   is the account. The verifier imposes RS256; the token never chooses it.

2. **GitHub Actions does not change**: its issuer, its key-set address, its
   mint request, its 30-minute ceiling and its grant `Subject` are what they
   were. When both environments are present, GitHub Actions answers.

3. **The product names the GitLab variable** (`Product.GitLabTokenVariable`).
   Empty, the default, switches GitLab off. A product that names one and a job
   that fills it is a CI run: strict unless the roster relaxes it
   (`CIRelaxed`), exactly as GitHub Actions is.

4. **The accepted GitLab issuers are a list the vendor signs**, the new roster
   field `gitlab_issuers`.
   - The token's `iss` is compared to it **byte for byte, before any request**.
     No folding, no trailing-slash tolerance, no prefix rule.
   - An entry is usable only if it is `https://host[:port]`: no path, query,
     fragment or userinfo. An entry of another shape accepts nothing.
   - An absent or empty list accepts no GitLab token.
   - The keys are read at `<signed entry>/oauth/discovery/keys`. Neither the
     token nor the discovery document is asked where they are. A redirect is
     refused, and the read is bounded.

5. **A GitLab token may claim at most 3 hours** (`exp − iat`). The value is the
   author's starting point and is **to be confirmed**: the gap of a real
   gitlab.com job has not been measured (it needs a gitlab.com account).
   GitLab sets it to the job's timeout, so a job with a longer timeout is refused and has to lower `timeout:`. The grant still ends
   at the token's `exp`, so a leaked GitLab token is worth one seat per verifier
   for up to 3 h 02, against 32 minutes for a GitHub one.

6. **A CI account is keyed by its forge**: `github:<id>` and
   `gitlab:<host>:<id>`, in the existing `ci` map.
   - `<id>` is `repository_owner_id` for GitHub and `namespace_id` for GitLab,
     never a path, which somebody else can take over.
   - `<host>` is the issuer's, lower-cased, with a default `:443` dropped and
     any other port kept. A GitLab id is a decimal number, so the last colon
     always separates it and no two accounts share a key.
   - **A key with no prefix is read as `github:<id>`**, and never as a GitLab
     account.
   - **When both spellings of one GitHub account are present, the earliest
     recorded term wins** (a zero term is "none recorded" and never wins over a
     date). Between two terms, a stale entry can therefore shorten a seat and
     never extend it.
   - **Revoking by removal means removing both spellings.** The one left behind
     still grants the seat.

7. **The roster only gains a field.** Nothing is renamed. The decoder of
   v0.62.15 ignores unknown members and looks a bare number up, so it still
   reads the document — and does not find an account published only as
   `github:<id>`. While such binaries are in service the vendor publishes both
   spellings, with the same term.

8. **The grant says which account was proven**: `Grant.CI` carries the provider,
   the host and the id, and is zero for a device. A GitLab seat's `Subject` is
   `ci:` followed by the account key.

9. **A personal claim is never decoded.** The GitLab claim set declares only
   `iss`, `aud`, `exp`, `iat`, `nbf`, `namespace_id` and `job_namespace_id`.
   `user_*` is absent, and so are `sub` and the paths, since a personal
   namespace's path is its owner's login. No refusal quotes a claim's value,
   except the host of an unlisted issuer and the account id, which travel as
   fields.

10. **A token is refused unless it carries a `job_namespace_id` equal to its
    `namespace_id`**, so the GitLab CI seat needs **GitLab 18.4 or later**. The
    token has to name the namespace that runs the job, and GitLab sends that claim
    since 18.4 (its `lib/gitlab/ci/jwt.rb`). An absent claim is refused like a
    different one, with its own condition. The seat covers an account's own work:
    a job whose two ids differ is refused, and that is intended.

## Consequences / Semantics

- A product opts in with one field, and the vendor with one roster field.
- **A listed instance is trusted whole**, since the administrators of a forge
  issue its tokens.
- The key set is authenticated by TLS alone, so it rests on the host's trust
  store, as fetching the roster does: a limit the package already states.
- **The roster names each customer's instance.** `gitlab_issuers` and the
  `gitlab:` keys carry the host of every self-managed instance. Where the roster
  is publicly readable, a customer must be told before its host is listed.
- A subgroup has its own `namespace_id`: covering a group does not cover its
  subgroups, each needs an entry.
- An instance under a path (`https://example.com/gitlab`) is not supported,
  since its host alone would not identify it.
- GitLab's keys are fetched on each verification and never cached, for the
  reason `publishedJWKS` gives.
- The redirect refusal is enforced on the default client, and by comparing the
  answered URL on an injected `Getter`. A `Getter` that follows a redirect and
  hides it from its response is its author's responsibility.

## Breaking changes

None for a consumer that names its fields. `Roster`, `Grant` and `Product` gain
one field each, so an unkeyed literal of one stops compiling (v0, ADR 0040). A
roster's existing keys keep their meaning.

## Alternatives considered

- **Take the issuer from the token and let the account id decide.** Refused: an
  id is only unique within an instance, and the token would choose the instance.
- **Compile the issuer list into the product.** Refused: adding a customer's
  instance would need a release of every binary. The signed roster is already
  the vendor's word.
- **Normalise the issuer before comparing.** Refused: two spellings that compare
  equal here may not be one document to another reader. Only the account key's
  host is normalised, after the match.
- **Read the keys' address from `/.well-known/openid-configuration`.** Refused:
  one more document nobody signed, able to send the fetch elsewhere.
- **A second roster map for GitLab accounts.** Refused: the prefix is enough,
  and two maps are two places to look a revocation up.
- **Refuse a roster carrying both spellings of one account.** Refused: that is
  exactly the roster the migration needs.
- **Raise one shared ceiling to 3 hours.** Refused: it would weaken GitHub's.

## Deferred

- Confirming, or lowering, the 3-hour ceiling on a real gitlab.com job.
- GitLab instances under a path, and instances that publish no reachable key
  set.

## References

- GitLab, *OpenID Connect (OIDC) Authentication Using ID Tokens* — token
  payload, RS256, expiry: <https://docs.gitlab.com/ci/secrets/id_token_authentication/>
- The key-set address as gitlab.com publishes it (`jwks_uri`):
  <https://gitlab.com/.well-known/openid-configuration>
- GitLab, `lib/gitlab/ci/jwt.rb`, read on 2026-12-19:
  <https://gitlab.com/gitlab-org/gitlab-foss/-/blob/v18.4.0/lib/gitlab/ci/jwt.rb>
- RFC 7519 (JWT), RFC 8725 (JWT best practices)
