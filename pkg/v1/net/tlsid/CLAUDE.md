<!-- updated: 2026-10-05T12:00:00Z -->
# pkg/v1/net/tlsid/

## Purpose

Public façade for TLS and mutual-TLS identities (ADRs 0029 and 0174).
The opaque HTTP identity and the reloadable peer credentials have separate
lifetimes. Constructors delegate to the core and service packages.

Shared by **both** faces of the network domain: `pkg/v1/net/client` uses an Identity
for outbound mTLS, `pkg/v1/net/server` uses the same type for inbound. One identity
type means the validation and redaction rules cannot drift between them.

## Surface

| Symbol | Role |
|---|---|
| `PeerCredentials`, `NewPeerCredentials`, `LoadReloadable`, `FilesConfig` | private to a peer transport, passed by pointer, reloadable in place |
| `Verify`, `PeerIdentity`, `PeerOf` | caller-owned identity constraints after chain verification, plus access to the peer of a completed handshake |
| `Identity` | alias of `corenet.IdentityValue` — opaque, redacting |
| `Params` | alias of `corenet.IdentityParams` — in-memory material |
| `FileParams` | alias of `corenet.IdentityFileParams` — on-disk material; `Load` reads it through `internal/service/net/tlsid` |
| `New(Params) (Identity, error)` | validate in-memory material |
| `Load(FileParams) (Identity, error)` | read + validate on-disk material |
| `MaterialInvalid` | sentinel `0.2.11.15` — missing/malformed/unusable material |
| `HandshakeFailed` | sentinel `0.2.11.16` — handshake did not complete |

`Identity.ClientConfig()` / `.ServerConfig()` mint a **fresh** `*tls.Config` per
call. There is deliberately **no** accessor for the raw certificates, private key
or PEM bytes.

## Why-this-shape

- **The sentinels are re-exported as vars** so a consumer can write
  `errors.Is(err, tlsid.MaterialInvalid)` without reaching into `internal/*`,
  which Go's `internal/` firewall forbids anyway. `TestSentinelIsMatchable`
  pins it.
- **`README.md` is written by `tools/genindex`** from the committed `docs/api`
  (`make docs-readme`, ADR 0167). The package comment is in `doc.go`, which kit
  writes from the design (`design/net.yaml`): edit the design, run `kit gen`,
  then `make api` and `make docs-readme`. Do not hand-edit the README.
- **Consumer-facing prose lives in the package doc comment**, maintainer
  rationale lives here. That is why the godoc carries the runnable examples and
  the explanation of the `AppendCertsFromPEM` trap.
- **The tests do a real handshake.** `TestMutualTLSRoundTrip` stands up a real
  `tls.Listener`, dials it, and asserts TLS 1.3 plus a presented peer
  certificate. Asserting struct fields alone would have passed while the
  identity was unusable — the handshake test immediately caught a fixture
  relying on the legacy CommonName field, which Go refuses to verify.

## Do NOT

- Add validation here. It belongs in `internal/core/net`.
- Add raw-material accessors to the opaque HTTP identity. Keep peer
  credentials private to the transport. Their Certificate method returns a
  certificate with its key. Never log the result or mutate shared roots.
- Rely on PeerOf to validate identity. The peer transport must pass a Verify
  callback enforcing its peer policy during the handshake.
- Hand-edit `README.md` — regenerate it.
- Log an `Identity` expecting redaction to be enough justification for logging
  it at all; it renders `"<redacted>"` under every verb, so it carries no
  information worth a log line.

## Generated

`gen_facade.go` is kit's (ADR 0166): every alias, re-exported constant and variable, and forwarder of this package is declared in the `facade:` of `design/net.yaml`, doc comments included, and kit writes it. Where this file names another file as holding one of them, read `gen_facade.go`: the hand-written files keep the declarations of their own, and `doc.go` — kit's too (ADR 0167) — the package comment. Change a re-export, or its doc comment, in the design and run `kit gen` (then `make api` and `make docs-readme`); `make api-check` fails on a `gen_facade.go` edited by hand.

## Verification

```
bazel test --config=race //pkg/v1/net/tlsid:tlsid_test
# Fallback:
cd pkg && GOWORK=off go test -race -cover ./v1/net/tlsid/...
# expected: coverage 100%
```

## Reference

- ADR 0029 — `docs/adr/0029-sdk-net-domain.md`
- `internal/core/net/CLAUDE.md` (contract), `internal/service/net/tlsid/CLAUDE.md` (I/O)
