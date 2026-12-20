# S03 public errors

[SDK #1686](https://github.com/kitsunium/sdk/issues/1686) tracks the change.
[ADR 0266](../../adr/0266-public-sentinels-and-provider-codes.md) records
the ownership and visibility rules.

## Reproduce

Use a checkout with the S02 merge commit
`6d9e3ec42d673cd12b31be813502042f5ed48700` available, Node.js and the Go
toolchain pinned in `go.work`. Run from the SDK root.

```sh
make api-check
node docs/migration/errors/run.mjs --check
```

The check compares each affected baseline symbol with the current API index
and verifies the committed [manifest](changes.tsv). It creates a separate
Go module under the system temporary directory with local replacements for
the workspace modules. It disables the workspace, module proxy and automatic
toolchain downloads. Its imports are public. This checks the working tree
before publication. It does not certify resolution of release tags.

The generated consumer takes the address of all 631 variables as `*error`
and checks the actual code and reason of every binding. The provider tests
exercise an independent declaration, wrapping, comparison, joined errors,
status overrides, invalid inputs, defensive field copies and redaction.
Missing, skipped and failed tests fail the check. Regenerate the TSV only
with `node docs/migration/errors/run.mjs --write` after rebuilding the API
index. Re-run the check after writing.

## Changes and remaining users

| Baseline | New use | Count |
| --- | --- | ---: |
| Inferred kernel pointer | `error` and `errs.CodeOf(sentinel)` | 631 |
| Reassignable function variable | Call `ReasonOf`, `PublicOf` or `PrivateOf` directly | 3 |

The 631 bindings span 70 packages. The design generates 625 explicit
re-exports, including the nine declarations moved to core. Six bindings
are hand-written. The 1,028 allocated numbers remain unchanged. The SDK
catalog and negative tests in `tools/genindex` guard against numeric
collisions and concrete error signatures. The public provider API adds
`FrameworkMajor` and `Define`. A returned validation error has its own code
and reason, so check both when accepting a provider declaration.

The S02 tree has 15 production packages in `framework/` that import
`internal/kernel/errs`. Fourteen belong to the root module and one to
`framework/connectors/ssh`. The [S01 graph](../imports.tsv) gives the same
set when filtered to production edges. Recount against the execution commit
with the command below. These are SDK-resident products awaiting their own
destination tests. The standalone Framework must never import the kernel.

```sh
git grep -l '"github.com/kitsunium/sdk/internal/kernel/errs"' HEAD -- 'framework/*.go' |
  grep -v '_test.go$' | sed 's|/[^/]*$||' | sort -u
```

## Rollback

Before other changes depend on this API, revert the S03 change as one unit,
including design, generated artifacts, catalog and callers. Recheck the
baseline above. If versions were published, issue corrected versions and
retain every existing tag.

## Text lookup cost

Compare the existing `BenchmarkFacade` cases at the S02 baseline and this
change. Build each test binary from `pkg/v1/errs` with `GOWORK=off`,
`GOPROXY=off`, `GOMAXPROCS=1`, `CGO_ENABLED=0` and Go 1.27.5. Run ten
pairs on the same host, reversing the order in every other pair. Save
each revision's output separately and compare with benchstat.

```sh
go test -p=1 -c -o "$binary" .
"$binary" -test.run '^$' -test.bench '^BenchmarkFacade_(ReasonOf|PublicOf|PrivateOf)$' \
  -test.benchmem -test.benchtime=300ms -test.count=1
```

| Accessor | S02 ns/op | S03 ns/op | Change |
| --- | ---: | ---: | ---: |
| ReasonOf | 18.03 | 10.71 | −40.58% |
| PublicOf | 17.95 | 11.00 | −38.74% |
| PrivateOf | 17.78 | 10.64 | −40.14% |

Linux/amd64, AMD EPYC 7351P, ten samples per side, p < 0.001 for each
time comparison. Both sides report zero allocations per lookup. This
fixture wraps a typed SDK error with one ordinary Go wrapper. Joined
errors and custom As methods have separate correctness tests. The compiler
reports inline cost 78 for each public accessor against its budget of 80.
