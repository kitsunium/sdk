package selfupdate

import (
	coreupd "github.com/kitsunium/sdk/framework/internal/core/selfupdate"
	"github.com/kitsunium/sdk/internal/kernel/errs"
	"github.com/kitsunium/sdk/pkg/v1/data/semver"
)

// UpgradeTo installs the stable release tag names, even when it is older
// than the running version.
//
// It is the one way to an older stable release, and it is never taken by default:
// the caller names the version, and Upgrade still installs nothing that is not
// newer. Naming a version relaxes no check. The vendor key, the signature over
// the manifest, the archive's SHA-256, the companions and the probe are those
// of Upgrade, and a manifest that expired under WithSignatureDomain is refused
// here too.
//
// ready, when not nil, is what the caller has to do before its files change:
// it is called once, after the archive was authenticated and every new file
// staged, and before the first rename, <binary>.prev included. Its error stops
// the replacement, removes the staged files and is returned as it is. It is not
// called when there is nothing to install, nor when a check refuses the
// release. The SDK does not undo what ready did: when the replacement fails
// afterwards (a refused rename, a failed probe), the caller learns it from the
// error and puts its own files back.
//
// Once the named version is installed, Available is true and LatestVersion is
// tag, even when tag is older: it does not say that a newer release exists.
//
// The version already running is a success with Available false, and nothing
// is fetched. Otherwise the release is read from Source.StableRepo. An empty
// tag is ReleaseTagRequired, a malformed one InvalidTag, a prerelease
// NotStable, an absent release ReleaseNotFound and a draft DraftRelease; each
// is refused before anything is downloaded.
func (u *Service) UpgradeTo(tag string, ready func() error) (info UpdateValue, installErr error) {
	info = UpdateValue{CurrentVersion: u.version}
	//: What the tag says alone is judged before the host is asked anything.
	if err := checkStableTag(tag); err != nil {
		//: Bare bubble — checkStableTag names the reason.
		return info, err
	}
	//: Already running it: nothing to fetch and nothing to replace.
	if normalizeVersion(u.version) == tag {
		info.LatestVersion = tag
		//: A success that changed nothing, as Upgrade reports an up-to-date binary.
		return info, nil
	}
	//: The host must hold it as a published stable release.
	if err := u.checkStableRelease(tag); err != nil {
		//: Bare bubble — checkStableRelease classified it.
		return info, err
	}
	//: No isNewer here: the caller named this version. Every other check is
	//: the one Upgrade runs.
	if err := u.downloadAndReplace(tag, ready); err != nil {
		//: Bare bubble — each step classified its own failure.
		return info, err
	}
	info.Available, info.LatestVersion = true, tag
	//: The named version is in place.
	return info, nil
}

// runReady calls the caller's last step, when it gave one. Its error is
// neither wrapped nor classified: the caller matches its own value.
func runReady(ready func() error) error {
	//: Nothing to do before the replacement.
	if ready == nil {
		//: No step.
		return nil
	}
	//: The caller's answer, as it is.
	return ready()
}

// checkStableTag refuses a tag that cannot name a stable release, from its
// form alone.
func checkStableTag(tag string) error {
	//: No version named, and none is chosen for the caller.
	if tag == "" {
		//: Refused before any request.
		return refuse(ReleaseTagRequired)
	}
	//: The tag becomes part of a URL: only the expected form goes further. The
	//: pattern admits "-01", which is no version and would read as stable.
	if !tagPattern.MatchString(tag) || !semver.IsValid(tag) {
		//: Refused before any request.
		return refuse(coreupd.InvalidTag, errs.String("tag", tag))
	}
	//: A prerelease tag is served by the candidates' repository (repoForTag),
	//: so it must not reach the download from here, whatever the host says.
	if semver.Prerelease(tag) != "" {
		//: DownloadCandidate is the way to it.
		return refuse(coreupd.NotStable, errs.String("tag", tag))
	}
	//: The form is a stable version's.
	return nil
}

// checkStableRelease refuses a tag the stable repository does not hold as a
// published stable release.
func (u *Service) checkStableRelease(tag string) error {
	release, err := u.fetchReleaseByTag(u.src.StableRepo, tag, coreupd.ReleaseNotFound)
	//: Absent, unreachable or unreadable.
	if err != nil {
		//: Bare bubble — fetchReleaseByTag classified it.
		return err
	}
	//: A draft is not published.
	if release.Draft {
		//: Refused before any download.
		return refuse(coreupd.DraftRelease, errs.String("tag", tag))
	}
	//: A stable-looking tag the vendor marked as a prerelease is one.
	if release.Prerelease {
		//: Refused before any download.
		return refuse(coreupd.NotStable, errs.String("tag", tag))
	}
	//: Published and stable.
	return nil
}
