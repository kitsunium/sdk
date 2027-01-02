<!-- updated: 2027-01-02T00:00:00Z -->
# framework/internal/service/selfupdate/

## Purpose

Implements the `core/selfupdate` contract: fetch a release, authenticate it, and
replace the running binary (ADR 0077). Internal service behind `framework/selfupdate`.

It was the SDK library's `internal/service/selfupdate` until ADR 0158 made it the
framework's; its range `0.3.66.*` kept its value (ADR 0160), and a code added since
is layer 4, range `0.4.6.*` (ADR 0158 §4). It reaches the SDK
through `pkg/v1/*` and `internal/kernel/errs` alone (framework/CLAUDE.md rule
1).

It depends on no module outside the SDK. Versions are compared through
`pkg/v1/data/semver` — `Compare`, `IsValid`, `Prerelease`, with the names and answers
of `golang.org/x/mod/semver`, which it replaced (ADR 0156 §4) — the SDK's own
semver that ADR 0158 §2 routes every version through.

## Contents

| File | Role |
|---|---|
| `updater.go` | `Service`, the update flow, the atomic replacement |
| `source.go` | `SourceValue` — the whole of what the original hard-coded |
| `signature.go` | authenticity: detached ed25519 over the manifest, `WithVendorKey`; the check itself is `keys.go`'s, through `pkg/v1/crypto/sign` |
| `keys.go` | ADR 0150: `WithVendorKeys` (an ordered list, at most four, any key verifies, through `pkg/v1/crypto/sign`), `WithSignatureDomain` (the signed bytes are domain + NUL + manifest, and the manifest must say `# tag` and `# expires`), `checkStatement` — the expiry read against the Service's `pkg/v1/clock` clock, the system one unless a suite injects a manual one |
| `probe.go` | ADR 0150: `WithProbe` — the previous binary kept as `<binary>.prev` by a hard link (the `linker` sibling of the FileSystem port), the new one run with the product's arguments, `PROBE_FAILED` (`0.3.66.8`) and the rollback |
| `companions.go` | `WithCompanions` — the other executables of the release archive, replaced with the binary from the same verified bytes as one set: `installedCompanions`, `replaceSet` (stage all, keep all as `.prev`, rename in order, put back on a failed rename or probe) |
| `checksum.go` | integrity: SHA-256, through `pkg/v1/crypto/hash`, against the ALREADY-AUTHENTICATED manifest |
| `transport.go` | bounded, https-only redirects and the response read cap |
| `consent.go` | whether an unrequested upgrade may proceed, and the advice when it may not |
| `consent_product.go` | ADR 0150: `Service.WithAutomaticConsent` (the product's consent; an explicit `<PREFIX>_AUTO_UPGRADE=0` still refuses) `Service.WithoutElevation` (never escalate), and `Service.AuthoriseUnattendedUpgrade` (the environment's answer, then the product's, then the source's prompt) |
| `elevation.go` | the second, separate opt-in for a non-writable install directory |
| `junction.go` | ADR 0288: `throughJunctions` — the program's path when a Windows junction is in it, which `filepath.EvalSymlinks` does not cross |
| `replace.go` | ADR 0288: `replaceFile`, the one way an installed file is replaced, forward or back — the port's `Rename`, and on a Windows target the steps its kernel accepts for a program that runs; `discard` and `sweepAside` for what still runs, `whileHeld` for what a scanner holds |
| `candidate.go` | the release-candidate channel, and `fetchReleaseByTag`, which `upgrade_to.go` shares |
| `upgrade_to.go` | ADR 0286: `UpgradeTo` — the stable release the caller names, older or not: no `isNewer`, every other check `Upgrade`'s; its `ready` step runs from `finalizeReplacement` or `replaceSet`, every new file staged and nothing installed changed, `<binary>.prev` included, and its error leaves as it is (`runReady`) |
| `gen_codes.go` | this package's own ranges `0.3.66.*` and `0.4.6.*` and their sentinels — written by kit gen from `design/framework/selfupdate.yaml` (ADR 0164) |
| `wrap.go` | `refuse` and `classify` — the only two ways an error is built here |
| `diagnose.go` | the half of an error `Error()` never renders, for the reader entitled to it |
| `release_info.go` | `releaseInfo` / `releaseAsset` — the release host's JSON shape |
| `update_info.go` | `UpdateValue`, an alias of the core value |
| `interfaces.go` | the ports `Getter`, `FileSystem`, `Copier`, aliased from core |
| `osfilesystem.go`, `stdiocopier.go` (+ `osfilesystem_compliance.go`, `stdiocopier_compliance.go`) | the port implementations, and the compile-time assertions that they still satisfy the ports |

## How it works

This prose was the package's hand-written README. The README is now
written by `tools/genindex` from `docs/api`, as every framework package's is
(framework/CLAUDE.md rule 3), so it lives here.

### The update flow

1. Fetch the latest release from `StableRepo`.
2. Compare with the running version (`semver.Compare`).
3. Download the platform archive into a size-capped buffer.
4. **Authenticate, in this order, before anything touches the disk:**
   1. the detached ed25519 signature over `checksums.txt`, against the vendor key;
   2. the archive's SHA-256 against the now-trusted manifest entry.
5. Extract the inner binary from the verified bytes.
6. Replace atomically: temp file → `chmod 0755` → `replaceFile` (`os.Rename`, and
   what Windows needs around it).
   With `WithCompanions` and at least one companion installed beside the
   binary, step 6 replaces the SET instead (see "Companions" below).

Step 4's order is load-bearing and the suite asserts it. `UpgradeTo` replaces
steps 1 and 2 with a lookup by tag in `StableRepo`, and keeps the rest; step 6 first
calls the caller's `ready`, the one error here that is not built by `wrap.go`.

### Errors

Twenty typed sentinels in `core/selfupdate`, in three classes:

| Class | Codes |
|---|---|
| transient — retry | `DownloadFailed`, `UnexpectedStatus` |
| recoverable by opt-in | `ElevationNotAuthorised` |
| supply chain — do not retry, do not install by hand | `SignatureMissing`, `SignatureInvalid`, `ChecksumMismatch`, `ChecksumMissing`, `NoVendorKey` |

Nine more are this package's own, ranges `0.3.66.*` and `0.4.6.*`, for the failures an
implementation has and a contract does not:

| Sentinel | Raised when |
|---|---|
| `CandidateTagRequired` | `DownloadCandidate` was given no tag |
| `ReleaseMetadataUnreadable` | the release API answered whole, and not as release metadata |
| `ArchiveUnreadable` | the already-verified archive would not buffer or unpack |
| `ExecutablePathUnresolved` | the process cannot name the file it runs from |
| `StagingFailed` | the replacement failed BEFORE the rename — installed binary untouched |
| `ReplacementFailed` | the rename over the running executable did not land |
| `ElevationFailed` | an authorised `sudo -n mv` was refused by the system |
| `ProbeFailed` | the replaced binary did not answer its probe |
| `ReleaseTagRequired` | `UpgradeTo` was given no tag |

Every public sentence is wire-safe: none names a tag, an asset, a path, a URL,
a status code or anything the host said. Those live in `Fields` and in the
cause, which `diagnose` renders and `ExplainUpgradeFailure` prints — so an
operator still gets "no space left on device" while a response body does not.
`TestNoParticularReachesThePublicSentence` is the guard.

### Configuration

Everything product-specific lives in `SourceValue`: the release host, the two
repositories, and the product name — which is both the asset stem
(`<product>_<goos>_<goarch>.tar.gz`) and, uppercased with punctuation folded, the
prefix of the two opt-in environment variables.

### See also

- `framework/selfupdate` — the public facade
- `framework/internal/core/selfupdate` — the ports, values and sentinels
- ADR 0077 — the decision and its limits

## Errors: two shapes, and which half a fact goes in

Every error here is built by one of two functions in `wrap.go`, and the choice
between them is whether this package DECIDED the failure or was TOLD about one.

- `refuse(sentinel, fields...)` — a refusal reached on our own. The sentinel is
  the cause, so `errors.Is` finds it by unwrapping as well as by (Code, Reason).
- `classify(sentinel, cause, fields...)` — a failure from outside, under the
  sentinel that says what it means here. The sentinel's Code, Reason, Public,
  Private and exit status are READ from it rather than restated at the call
  site, because thirteen sites in five files reach `DownloadFailed` — ten of
  them through `classify` — and four hand-copied strings drift. `TestClassifyCarriesTheSentinelVerbatim` is what
  makes that impossible rather than unlikely.

`classify` relies on origin-wins (SDK rule 6): when the cause is already one of
ours, the sentinel named at the wrap site contributes a trail entry and nothing
else. That is why every call site can name its most specific classification
without first asking whether the cause has one — and why `decodeJSONBody`'s
`APIBodyTooLarge` survives a caller wrapping it as `ReleaseMetadataUnreadable`.

**Which half.** A public sentence names no tag, no asset, no path, no URL, no
environment variable and not one word the host said. Not squeamishness: the
public half is the one documented safe to put in a response body, and this
package's inputs are a release host and a filesystem. Those facts are not lost,
they are moved — to `Fields`, and to the cause, which stays in the chain.
`TestNoParticularReachesThePublicSentence` asserts both directions at once: the
particular is absent from `err.Error()` AND present in `diagnose(err)`, because
leaking it and losing it are both defects.

**Where the detail comes back.** `diagnose(err)` renders fields plus the first
cause this SDK did not write, and `ExplainUpgradeFailure` prints it under the
public sentence. That is the whole answer to "the operator lost `no space left
on device`": they did not, it just stopped travelling in the half that crosses
boundaries. `TestExplainUpgradeFailurePrintsTheDiagnosticHalf` pins it.

**The ranges.** `0.3.66.*`, and `0.4.6.*` for a code added since the move,
allocated in `codeRangeOwners` (ADR 0035). The domain's own `0.2.34.*` and `0.4.5.*` hold every refusal the CONTRACT names and none of them
is redeclared here; this range holds only what an implementation has and a
contract does not — a body that will not decode, a tar that will not open, a
temp file that cannot be created next to the running binary.

## Do NOT

- Give an older version a way in that no caller named: no default, no empty tag
  read as a version, no `isNewer` dropped from `Upgrade` (ADR 0286).
- Swap `newReleaseHTTPClient` for `pkg/v1/net/client` while the guarded transport
  ignores the environment's proxy (see the section above).
- Hand `newReleaseHTTPClient` a nil `Transport` or `http.DefaultTransport`
  itself: its connection pool is the process's to empty (issue #304).
- Rename over an installed file, or remove a `<file>.prev`, other than through
  `replaceFile` and `discard`: the plain call works on every Unix host and is
  refused on Windows as soon as the program runs.
- Wait, or do anything else, between the two renames of `replaceMoved`: the
  program has no name there.
- Widen the form `isAsideOf` accepts: the sweep deletes what it matches.
- Reorder the trust chain, or check a digest against a manifest whose signature
  has not been verified.
- Reintroduce a product name, a repository or an environment variable as a
  package constant. That is `SourceValue`'s job, and the suite injects a source
  naming a product the implementation never mentioned so a reintroduced constant
  fails rather than passes.
- Add a second signature scheme. One algorithm — a second would be a second
  thing to get right and a second thing to downgrade to. Several KEYS of that
  one algorithm are a rotation (ADR 0150), bounded at four.
- Call `fmt.Errorf` or `errors.New`. There are none left, the package is inside
  `//:audit_sources`, and the AST audit fails the build on the first one back.
- Put a tag, an asset name, a path, a URL, a status or a host's own words into a
  `Public` string. It is the half that may cross a wire, and there is a field
  for every one of those.
- Restate a sentinel's four strings in a `WrapParams` literal. `classify` reads
  them from the sentinel precisely so no copy exists to drift.

## Verification

```sh
bazel test --config=race //framework/internal/service/selfupdate:selfupdate_test
(cd framework && GOWORK=off go test -race ./internal/service/selfupdate/...)

# the two audits this package is now subject to (ADR 0005 + ADR 0035)
bazel test //internal/kernel/errs:errs_test
bash scripts/pre-commit/check-audit-coverage.sh
```

## Reference in NOTES.md

Moved unchanged to `framework/internal/service/selfupdate/NOTES.md`, under the same titles, and read only by a change that needs its mechanics: `Why-this-shape`; `The order, again`; `SourceValue is the versement's whole point`; `Two opt-ins, never one`; `The replacement is atomic, and one-way unless a probe is declared`; `Companions: one archive, one check, one set`; `Keys rotate, a signature names its release, the product may consent`; `Windows: a second name, then the rename (ADR 0288)`; `The suite builds every Service for one platform`; `Where ADR 0158 §2 is not followed, and why`.
