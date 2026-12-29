package selfupdate

// UpdateValue is the outcome of a version check or an install: the two versions
// concerned, and Available, which says after a check that a newer release exists
// and after a named installation that the named version was installed.
//
// Available is reported separately from a version comparison the caller could
// redo, because the comparison is semver-aware and a string compare of the two
// fields would disagree with it on a prerelease.
type UpdateValue struct {
	// CurrentVersion is the version of the running binary.
	CurrentVersion string
	// LatestVersion is the version that was found, or the empty string when
	// none was.
	LatestVersion string
	// Available reports, for CheckForUpdate and Upgrade, that LatestVersion is
	// newer than CurrentVersion. After UpgradeTo or DownloadCandidate it is true
	// once the named version was installed, even an older one, and UpgradeTo
	// leaves it false when that version was already running.
	Available bool
}

// CandidateValue is one release candidate: a developer channel entry that is
// never what a stable check returns.
//
// All three fields are carried VERBATIM as the release host reported them. They
// are displayed to an operator choosing a candidate, never parsed and never
// compared — the ordering decision is made on Tag by semver, elsewhere.
type CandidateValue struct {
	// Tag is the release tag, e.g. "v1.9.0-rc.3".
	Tag string
	// Name is the release's human title, which a host may leave empty.
	Name string
	// CreatedAt is the RFC 3339 publication timestamp, as text.
	CreatedAt string
}
