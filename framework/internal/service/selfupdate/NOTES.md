# framework/internal/service/selfupdate/ — reference

Moved unchanged from `framework/internal/service/selfupdate/CLAUDE.md` (ADR 0253); each section keeps its title.

## Why-this-shape

### The order, again

`verifyArchive` runs the signature check BEFORE the digest comparison, and the
suite asserts the order rather than trusting a comment. Verifying the digest
against a manifest nothing vouched for is decoration: an attacker substituting
the archive substitutes the manifest beside it.

### SourceValue is the versement's whole point

The implementation this came from hard-coded `repoOwner`, `stableRepo`,
`devRepo`, the asset name pattern, the inner binary name, and two environment
variables. Every one is a property of one product's distribution rather than of
the update mechanism, and together they made a good implementation serve exactly
one binary.

`SourceValue.envPrefix` uppercases the product and folds punctuation to
underscore, which is not a free choice: the original pinned
`KTN_LINTER_AUTO_UPGRADE` and `KTN_LINTER_ALLOW_SUDO` against renaming, because
"a renamed variable strands every environment already setting it". `ktn-linter`
folds to `KTN_LINTER`, so those two survive the parameterisation exactly.
`TestEnvNamesAreDerivedNotInvented` pins it.

`StableRepo` and `DevRepo` can differ because a project whose source repository
goes private still has to serve already-installed binaries an update path: a
public mirror for stable releases, candidates left behind credentials the public
binary does not carry. An empty `DevRepo` means one repository serves both.

### Two opt-ins, never one

Authorising an unattended upgrade must not grant privilege escalation.
`AutoUpgradeEnv` and `SudoOptInEnv` derive separately and a test pins that they
never collide.

### The replacement is atomic, and one-way unless a probe is declared

Temp file in the target directory → `chmod 0755` → `os.Rename` (on Windows, the
steps of ADR 0288 around it). There is no
window where the binary is half-written. Without `WithProbe` there is no
rollback: once the rename lands the previous version is gone. With it, the
previous binary is hard-linked to `<binary>.prev` BEFORE the rename — so the
binary's own name is never absent, which a rename-aside would make it for a
moment — and a probe that fails renames it back (ADR 0150). A FileSystem
without the `Link` sibling keeps nothing, and a failed probe then says
`rolled_back=false`.

### Companions: one archive, one check, one set

A release archive may carry more than the product binary — ktn-linter ships a
thin hook client, `ktn-hook`, beside it — and replacing only the running binary
left the two at different versions. `WithCompanions(names...)` names the other
members. Rules, each pinned in `companions_internal_test.go`:

- **Same verified bytes.** The companions come out of the archive
  `verifyArchive` already passed; nothing is downloaded a second time, so the
  one signature and the one digest cover every file installed.
- **Installed only.** A companion is replaced at its real path (symlinks
  resolved, as the binary is) when it exists beside the binary; one that does
  not is never created — installing it is the product's installer's job.
- **One entry per real file.** `installedCompanions` keeps a set of resolved
  paths seeded with the (already resolved) `execPath`. A companion that links
  to the binary IS the binary and is skipped — it used to be renamed over it
  with the companion's bytes; a name declared twice, or two names reaching one
  file, used to put two entries in the set, and the second restore failed on
  the `.prev` the first had consumed, reporting `rolled_back=false` for a set
  that was back.
- **All or none.** Every file is staged (temp in its own directory, closed,
  `chmod 0755`) before any rename; every installed file is then hard-linked to
  `<file>.prev`; the renames run binary first; a failed rename, or a failed
  probe, renames the kept links back over every file already replaced
  (`ReplacementFailed` / `ProbeFailed`, `rolled_back=` saying whether it all
  came back). A member the archive lacks is `BinaryNotInArchive` with nothing
  replaced. Without a probe the `.prev` links are dropped once all stand; with
  one they are kept, as the single-binary probe keeps the binary's.
- **Never elevated.** A set is not moved through `sudo -n mv`: a directory the
  user cannot write, or a FileSystem without the `Link` sibling, refuses it as
  `StagingFailed` before any rename. Rolling back several privileged moves is a
  second mechanism nobody asked for.
- **No companion installed, no change.** The single-binary flow — its OS-temp
  fallback and its elevation included — runs exactly as before.

### Keys rotate, a signature names its release, the product may consent

ADR 0150 adds three things a daemon that updates itself needs, none of which
changes the historical behaviour unless asked for: several vendor keys in
order, any of which verifies (the rotation ADR 0091 gave the entitlement
anchor); a signature DOMAIN, which binds each signature to this product's
releases and requires the manifest to name its tag and an expiry — closing the
older-release replay ADR 0077 §Deferred recorded —; and `Service.WithAutomaticConsent`
(the product's own consent, an explicit environment `0` still refusing) with
`Service.WithoutElevation` (never escalate, whatever the sudo opt-in says).

### Windows: a second name, then the rename (ADR 0288)

Windows neither removes the last name of a running image nor lets a rename
replace it: `MoveFileEx(MOVEFILE_REPLACE_EXISTING)` answers
`ERROR_ACCESS_DENIED`. It accepts both once the image has a SECOND name — asked
of Windows Server 2025 on NTFS by `TestWhatWindowsAllowsOnARunningProgram`,
which runs on the Windows lane and fails the day an answer changes. So
`replaceFile`, on a Service whose `goos` is `windows`:

1. renames, as everywhere: enough for a file that does not run, and for one a
   probe or a set already keeps as `<file>.prev`;
2. refused, links the previous file to `<file>.old-<random>` and renames again:
   the name is never absent (`watchName` looked for it throughout an upgrade);
3. on a volume without hard links, renames the previous file aside and the new
   one in. Between the two the name does not exist: nothing waits there, a
   refusal puts the previous file back at once, and one that cannot be put back
   is named by the error's `set_aside` field. `restore` then still has the
   set's `.prev` link to put it back from.

Every step is tried again while the answer is "access denied" or a sharing
violation (`whileHeld`, 1.3 s in all). With links at hand step 3 is the last
resort, tried once.

**What is left.** A running program keeps its file until it ends. The rename
leaves it as `<file>.old-<random>`; a `<file>.prev` that is a running program's
last name takes that form when `discard` needs the name. `sweepAside` runs at
the end of every replacement that reached the disk and removes what Windows
lets go. It never follows a link (`List` lists none, and removing a
name removes the name), matches the exact form for the file being replaced,
and removes nothing while that file is missing, since the file set aside is
then the only copy.

**Never elevated.** `sudo -n mv` does not exist there, so a directory that
refuses the staged file is `StagingFailed`, with no second try in the OS temp
directory, and `ExplainUpgradeFailure` names an administrator's terminal.

**Junctions.** Since Go 1.23 `filepath.EvalSymlinks` fails on a junction in the
middle of a path. `throughJunctions` then follows every link `os.Readlink` can
read, from the root down. All of them, not the final one alone: a relative
link starts from the directory that really holds it, and `installedCompanions`
compares paths, so two spellings of one file would be replaced twice.

It reads the Service's `goos`, not `runtime.GOOS`, so the order of the steps is
asserted on every host (`replace_internal_test.go`, over a real directory held
to Windows' rule), and `running_windows_internal_test.go` replaces programs
that really run.

### The suite builds every Service for one platform

`TestMain` pins `runtimeGOOS` to `fixtureGOOS` (`linux`) once, before any test
runs. The pipeline's fixtures are built for one platform — a tar.gz, a manifest
naming that platform's asset — and left to the host they changed meaning on
Windows (a zip expected, the tar.gz refused as `ARCHIVE_UNREADABLE`). One assignment before `m.Run` races
nothing; the warning on `Service` is about mutating it under `t.Parallel`. The
Windows shapes (zip, `.exe`, the steps of the replacement) are asserted by tests
that build a Service for Windows explicitly.

## Where ADR 0158 §2 is not followed, and why

Signatures go through `pkg/v1/crypto/sign` (`keys.go`), the archive digest through
`pkg/v1/crypto/hash` (`checksum.go`), the statement's expiry through an injected
`pkg/v1/clock` clock, which `replace.go` also waits on. HTTP is the
exception: `newReleaseHTTPClient` (`transport.go`) stays a `net/http` client over
a clone of `http.DefaultTransport` rather than `pkg/v1/net/client`, because the
guarded transport sets no `Proxy` and so ignores `HTTP(S)_PROXY` and `NO_PROXY` —
measured, it dialled the host directly where the default transport went through
the proxy — and an update that cannot leave a network through its proxy never
reaches a machine behind one. Adopting it waits for a proxy option in the net
domain's `ClientConfig`; the guarded policy would then also have to re-state
this client's https-only, bounded hops.

A clone, never the default itself (issue #304): the clone keeps the default's
settings, its proxy first, and owns its connection pool. The default's pool is
the process's, and anything may empty it — `httptest.Server.Close` does on every
close, `CloseIdleConnections` on any client with a nil `Transport` too. net/http
puts a connection back in the idle pool before it hands a body-less response to
the request waiting on it, so an outside close in that window broke the request
in flight with `HTTP/1.x transport connection broken: http: CloseIdleConnections
called`, and a downgrade the redirect policy would have refused surfaced as a
transport fault instead of `InsecureRedirect`.
`TestNewReleaseHTTPClient_ownsItsConnections` holds it: a structural row, and a
row racing the default pool's close against eight callers (failed 9 runs in 20
before the clone).
