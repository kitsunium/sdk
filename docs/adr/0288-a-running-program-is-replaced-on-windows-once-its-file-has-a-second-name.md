# ADR 0288 — a running program is replaced on Windows once its file has a second name

- **Status**: Proposed on 2027-01-02 — implemented in the same change (`framework/internal/service/selfupdate`), for the owner to accept or refuse before it is published; revisable while v0 ([ADR 0040](0040-changing-a-published-shape-while-v0.md))
- **Date**: 2027-01-02
- **Deciders**: kitsunium maintainers
- **Amends**: [ADR 0077](0077-a-self-update-is-an-order-of-operations-and-a-product-name-is-not-part-of-it.md) — §Deferred "Windows cannot complete the replacement" is closed; [ADR 0095](0095-windows-runs-every-test-and-gates.md) — Decision 2's `selfupdate` refusal is withdrawn
- **Related**: [ADR 0150](0150-a-release-names-its-tag-keys-rotate-and-a-replacement-answers-before-it-stands.md) (the kept binary and the probe), [ADR 0286](0286-a-binary-may-go-back-to-a-version-its-caller-names.md) (the caller's step before the first change)
- **Area**: framework
- **Need**: decision

## Context

`Upgrade` on a Windows build refused with `UNSUPPORTED_PLATFORM` before it downloaded
anything: Windows does not let a running executable be renamed over. ADR 0077 named the
known shape, renaming the old file aside and then writing the new one, and left it
unwritten. That shape has a moment when the program's name does not exist.

Windows was asked first (Windows Server 2025, NTFS, a program running from the file):

| On the file of a running program | Answer |
|---|---|
| rename over it, one name | access denied |
| remove it, one name | access denied |
| hard-link it | accepted |
| rename over it, or remove it, when it has a second name | accepted |
| rename it, aside or over a file that does not run | accepted |

What Windows protects is the image's last name, not each of its names.

## Decision

1. **The previous file is hard-linked aside, then the new one is renamed over it.** The
   program's name is never absent. The plain rename is tried first: it is enough for a file
   that does not run, and for one `WithProbe` or `WithCompanions` already keeps as
   `<file>.prev`.

2. **A volume without hard links renames aside, then in.** Between the two steps the name
   does not exist, and nothing else is done there. A refused second step puts the previous
   file back at once; when that is refused as well, the error's `set_aside` field names the
   file that holds the program, and `ExplainUpgradeFailure` says to rename it back. The same
   way is taken, once, when Windows still refuses a linked file after every attempt of §4.

3. **What still runs is left, and swept by the next replacement.** It is named
   `<file>.old-<random>`. The sweep removes regular files of exactly that form for the file
   being replaced, in its own directory, follows no link, and removes nothing while the
   file itself is missing. A `<file>.prev` whose program still runs takes such a name when
   its own is needed again.

4. **Access denied and a sharing violation are tried again, for 1.3 s in all.** A scanner
   holds a file it has just seen. The pauses are spent with the program's name in place, except
   those before the previous file of §2 is put back.

5. **Nothing is elevated on Windows.** There is no `sudo`: a directory that refuses the
   staged file is `STAGING_FAILED`, nothing is staged elsewhere, and the advice is an
   administrator's terminal or a directory of the user's own.

6. **The running program is found through a junction.** `filepath.EvalSymlinks` stops at one
   since Go 1.23. When it fails, every link and junction of the path is followed, so a
   relative link starts from the directory that really holds it, and two paths to one file
   compare equal. `GODEBUG=winsymlink` is not touched.

7. **Every other platform keeps its one rename.** The order of the checks is the same
   everywhere: the signature, then the digest, then the disk.

## Consequences / Semantics

- A machine that stops between the two steps of §2 leaves the program under its
  `.old-` name, to be renamed back by hand. Only a volume without hard links is exposed.
- One file stays beside the program until the upgrade that follows its end.
- A companion needs hard links, on Windows as elsewhere: a volume without them refuses the
  set as `STAGING_FAILED`.
- The suite replaces programs that really run, on the Windows lane of `e2e-cross.yml`, and
  asks Windows each row of the table above.

## Breaking changes

None to a published shape. On Windows, `Upgrade`, `UpgradeTo` and `DownloadCandidate` install
where they returned `UNSUPPORTED_PLATFORM`. A product that hid its `upgrade` command behind
that error can show it.

## Alternatives considered

- **Rename aside on every volume.** The shape ADR 0077 named. It opens a moment without the
  program on every upgrade, where a link avoids it.
- **An installer that runs after the program ends.** A second program to ship, and an
  upgrade whose outcome nobody is there to read.
- **Ask Windows to remove the left file at the next start** (`MOVEFILE_DELAY_UNTIL_REBOOT`).
  It needs an administrator and waits for a restart the next upgrade does not need.

## Deferred

- **A staged file a scanner still holds when the upgrade gives up** stays as
  `<product>-update-*`, as a failed removal leaves it on every platform.

## References

- [`MoveFileEx`](https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-movefileexw)
- [`CreateHardLink`](https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-createhardlinkw)
- [Go 1.23 release notes, `winsymlink`](https://go.dev/doc/go1.23)
