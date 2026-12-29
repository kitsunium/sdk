# ADR 0286 — a binary may go back to a version its caller names

- **Status**: Proposed on 2026-12-29 — implemented in the same change (`framework/internal/core/selfupdate`, `framework/internal/service/selfupdate`, `framework/selfupdate`), for the owner to accept or refuse before it is published; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2026-12-29
- **Deciders**: kitsunium maintainers
- **Area**: framework
- **Need**: decision
- **Related**: [ADR 0077](0077-a-self-update-is-an-order-of-operations-and-a-product-name-is-not-part-of-it.md) (the order of the checks), [ADR 0150](0150-a-release-names-its-tag-keys-rotate-and-a-replacement-answers-before-it-stands.md) (the signature domain and the probe), [ADR 0095](0095-windows-runs-every-test-and-gates.md) (the Windows refusal)

## Context

`Service.Upgrade` installs the latest stable release, and only when it is newer.
`Service.DownloadCandidate` installs a named release, and refuses a stable one. Nothing
installs a named stable release, so a user whom a new version does not suit has to unpack
an archive by hand, which skips the signature and the checksum.

## Decision

1. **`Service.UpgradeTo(tag, ready)` installs the stable release its caller names, older or not.**

2. **An older version is allowed because the caller names it.** Nothing chooses one by
   default: an empty tag is refused (`RELEASE_TAG_REQUIRED`, `0.4.6.1`), never read as "the
   latest", and `Upgrade` still installs nothing that is not newer.

3. **Naming a version removes no check.** The vendor key, the signature over the manifest,
   the SHA-256 of the archive, the refusal on Windows, the companions and the probe are the
   ones of `Upgrade`, by the same code.

4. **Only a published stable release is installed**, read by its tag from
   `Source.StableRepo`, and refused before any archive is fetched otherwise.

   | Case | Result |
   |---|---|
   | the running version | success, `Available` false, nothing fetched |
   | an empty tag | `RELEASE_TAG_REQUIRED` (`0.4.6.1`) |
   | a malformed tag | `INVALID_TAG` (`0.2.34.15`) |
   | a prerelease, by its tag or by what the host reports | `NOT_STABLE` (`0.4.5.2`) |
   | a draft | `DRAFT_RELEASE` (`0.2.34.14`) |
   | no such release | `RELEASE_NOT_FOUND` (`0.4.5.1`) |

5. **`ready` is the caller's last step before its files change.** A product whose files on
   disk change their form between two versions writes them in the older form there. It is
   called once, after the archive was authenticated and every new file staged, and before
   the first rename, so that nothing installed has changed, `<binary>.prev` included. It is
   not called for the running version, nor for a release a check refuses. `nil` is no step.

6. **Its error stops the replacement and comes back as it is**, neither wrapped nor
   classified: the caller matches its own value. The staged files are removed.

7. **It is an argument, not a setting of the `Service`.** It belongs to one installation of
   one version. `Upgrade` and `DownloadCandidate` have none.

## Consequences / Semantics

- Without `WithSignatureDomain`, the signed manifest does not carry the release tag, as for
  `Upgrade`.
- The SDK does not undo what `ready` did. A replacement may still fail after it (a refused
  rename, an escalation that is not allowed, a failed probe): the caller learns it from the
  error and puts its own files back.

- With `WithSignatureDomain`, a signed manifest expires. A release past its expiry is
  refused here as in `Upgrade`, so a product whose users may go back signs with an expiry
  long enough for it.
- A version published before its releases were signed is refused `SIGNATURE_MISSING`, as
  by `DownloadCandidate` for a candidate. That is intended, and nothing lifts it.
- `DEV_BUILD` stays the answer of a version check. A build with no release version may
  install a named one, if it carries a vendor key.
- `UpdateValue.Available` is true after an installation, older or not.

- The three codes are the framework's new ones, so they are layer 4 (ADR 0158 §4): the
  ranges `0.4.5` for the contract's package and `0.4.6` for the engine's. The codes these
  packages already had keep their values.
- A tag may carry build metadata (`v1.45.2+mirror-build.1`); `DownloadCandidate`, which
  reads tags by the same pattern, accepts it too.

## Breaking changes

None. One method, three codes and their sentinels are added.

## Alternatives considered

- **An option that lets `Upgrade` go back.** An option is set once and stays: an installation
  that follows the latest release would then follow it down as well.
- **`DownloadCandidate` accepting a stable tag.** It reads the repository of the candidates,
  which can differ, and its refusal of a stable release is published behaviour.
- **A step declared on the `Service`** (`WithBeforeReplace`), run by every way to install.
  A lasting setting for what one call needs, and `Upgrade` would run a step written for
  going back.
- **The step after the replacement.** The new binary would first run beside files it cannot
  read, and the probe would judge it in that state.
- **A minimum version signed by the vendor, below which nothing goes back.** The signed
  manifest has no such statement today, and adding one changes what every publisher signs.

## Deferred

None.

## References

- `framework/internal/service/selfupdate/upgrade_to.go` (`UpgradeTo`, `runReady`)
- `framework/internal/service/selfupdate/updater.go` (`finalizeReplacement`), `companions.go` (`replaceSet`)
