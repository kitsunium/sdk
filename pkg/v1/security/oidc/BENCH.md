<!-- generated from pkg/v1/security/oidc/oidc_bench_test.go — run `cd pkg/v1/security && GOWORK=off go test -run='^$' -bench=. -benchmem -benchtime=1s ./oidc/` to refresh -->
# Benchmarks — `pkg/v1/security/oidc`

An ID token is verified **once per sign-in** (ADR 0270); the requests that
follow carry a session, whose cost is `pkg/v1/security/session`'s. The figures
below are therefore a check that a refusal is not dearer than an acceptance,
more than a budget. The provider's 2048-bit RSA key is cached before the clock
starts: nothing here makes a request.

| | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| `VerifyIDToken` | 86 941 | 3 993 | 33 |
| `VerifyIDToken_Parallel` | 64 844 | 4 000 | 33 |
| `VerifyIDToken_WrongNonce` | 88 342 | 3 993 | 33 |
| `VerifyIDToken_Unsecured` | 1 201 | 168 | 5 |
| `AuthCodeURL` | 10 441 | 2 048 | 24 |

- An `alg` of `none` is refused about seventy times sooner than a good token is
  accepted: the header is compared with the configured algorithm before any key
  is looked up.
- A wrong nonce costs what a good one does, because the nonce is only read from
  claims whose signature verified.
- A sign-in is dominated by its two requests to the provider, which are not
  measured here.

Measured on a shared virtual machine, AMD EPYC 7351P, linux/amd64, two cores
(`GOMAXPROCS=2`), Go 1.27.5, on 2026-12-24. Other work was running: read the
ratios, not the absolute values.
