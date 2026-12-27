package entitlement

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// Test_GitLabHost pins which issuers identify an instance, and that two
// spellings of one host give one name.
func Test_GitLabHost(t *testing.T) {
	t.Parallel()

	tests := []struct {
		issuer string
		want   string
		reason string
	}{
		{issuer: "https://gitlab.com", want: "gitlab.com"},
		{issuer: "https://GitLab.Example.COM", want: "gitlab.example.com", reason: "DNS ignores case"},
		{issuer: "https://gitlab.example.com:443", want: "gitlab.example.com", reason: "443 is https's own port"},
		{issuer: "https://gitlab.example.com:8443", want: "gitlab.example.com:8443", reason: "another port is another instance"},
		{issuer: "", reason: "nothing named"},
		{issuer: "gitlab.com", reason: "no scheme"},
		{issuer: "http://gitlab.com", reason: "keys read in clear can be replaced on the way"},
		{issuer: "HTTPS://gitlab.com", reason: "not a spelling GitLab emits"},
		{issuer: "https://", reason: "no host"},
		{issuer: "https://gitlab.com/", reason: "a path"},
		{issuer: "https://example.com/gitlab", reason: "two instances could share the host"},
		{issuer: "https://gitlab.com?x=1", reason: "a query"},
		{issuer: "https://gitlab.com#x", reason: "a fragment"},
		{issuer: "https://gitlab.com@evil.test", reason: "userinfo"},
		{issuer: "https://gitlab.com%2eevil.test", reason: "an escape"},
		{issuer: "https://gitlab.com:", reason: "an empty port"},
		{issuer: "https://gitlab.com:0", reason: "not a port"},
		{issuer: "https://gitlab.com:08443", reason: "a second spelling of a port"},
		{issuer: "https://gitlab.com:65536", reason: "past the last port"},
		{issuer: "https://gitlab.com:8443:72", reason: "a colon would move the id"},
		{issuer: "https://[::1]", reason: "colons in the host"},
		{issuer: "https://.gitlab.com", reason: "an empty label"},
		{issuer: "https://gitlab.com.", reason: "a second spelling of a host"},
		{issuer: "https://gitlab..com", reason: "an empty label"},
		{issuer: "https://gitläb.com", reason: "not ASCII"},
	}

	for _, tt := range tests {
		t.Run(tt.issuer, func(t *testing.T) {
			t.Parallel()

			got, usable := GitLabHost(tt.issuer)
			if got != tt.want || usable != (tt.want != "") {
				t.Errorf("GitLabHost(%q) = %q, %v, want %q (%s)", tt.issuer, got, usable, tt.want, tt.reason)
			}
		})
	}
}

// Test_CIAccountValue_Key pins the spelling of a key, and that an account which
// cannot be spelled without ambiguity has none.
func Test_CIAccountValue_Key(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		account CIAccountValue
		want    string
	}{
		{name: "github", account: CIAccountValue{Provider: CIProviderGitHub, Host: "github.com", ID: "42"}, want: "github:42"},
		{name: "gitlab", account: CIAccountValue{Provider: CIProviderGitLab, Host: "gitlab.com", ID: "42"}, want: "gitlab:gitlab.com:42"},
		{name: "gitlab on a port", account: CIAccountValue{Provider: CIProviderGitLab, Host: "git.example.com:8443", ID: "42"}, want: "gitlab:git.example.com:8443:42"},
		{name: "gitlab host is folded", account: CIAccountValue{Provider: CIProviderGitLab, Host: "GitLab.com", ID: "42"}, want: "gitlab:gitlab.com:42"},
		{name: "the zero account", account: CIAccountValue{}},
		{name: "an unknown forge", account: CIAccountValue{Provider: "bitbucket", Host: "bitbucket.org", ID: "42"}},
		{name: "github with no id", account: CIAccountValue{Provider: CIProviderGitHub}},
		{name: "a github id that spells a gitlab key", account: CIAccountValue{Provider: CIProviderGitHub, ID: "gitlab:gitlab.com:42"}},
		{name: "gitlab with no host", account: CIAccountValue{Provider: CIProviderGitLab, ID: "42"}},
		{name: "gitlab with no id", account: CIAccountValue{Provider: CIProviderGitLab, Host: "gitlab.com"}},
		{name: "a gitlab path", account: CIAccountValue{Provider: CIProviderGitLab, Host: "gitlab.com", ID: "my-group"}},
		{name: "a gitlab id that carries a port", account: CIAccountValue{Provider: CIProviderGitLab, Host: "gitlab.com", ID: "8443:42"}},
		{name: "a second spelling of an id", account: CIAccountValue{Provider: CIProviderGitLab, Host: "gitlab.com", ID: "042"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.account.Key(); got != tt.want {
				t.Errorf("Key() = %q, want %q", got, tt.want)
			}
		})
	}
}

// Test_RosterValue_CIEntitlementFor_namesTheForge pins that one number under two
// forges is two accounts, and that a key with no prefix is GitHub's only.
func Test_RosterValue_CIEntitlementFor_namesTheForge(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	past, soon, late := now.Add(-time.Hour), now.Add(time.Hour), now.Add(48*time.Hour)

	tests := []struct {
		name     string
		accounts map[string]CIEntitlementValue
		account  string
		// wantTerm is the term a granted account must carry.
		wantTerm time.Time
		refused  bool
	}{
		{name: "github under its prefix", accounts: map[string]CIEntitlementValue{"github:42": {ExpiresAt: soon}}, account: "github:42", wantTerm: soon},
		{name: "a bare account finds the prefixed key", accounts: map[string]CIEntitlementValue{"github:42": {ExpiresAt: soon}}, account: "42", wantTerm: soon},
		{name: "a legacy key is github", accounts: map[string]CIEntitlementValue{"42": {ExpiresAt: soon}}, account: "github:42", wantTerm: soon},
		{name: "a legacy key is not gitlab", accounts: map[string]CIEntitlementValue{"42": {}}, account: "gitlab:gitlab.com:42", refused: true},
		{name: "a github key is not gitlab", accounts: map[string]CIEntitlementValue{"github:42": {}}, account: "gitlab:gitlab.com:42", refused: true},
		{name: "a gitlab key is not github", accounts: map[string]CIEntitlementValue{"gitlab:gitlab.com:42": {}}, account: "github:42", refused: true},
		{name: "a gitlab key is not a bare number", accounts: map[string]CIEntitlementValue{"gitlab:gitlab.com:42": {}}, account: "42", refused: true},
		{name: "gitlab on its host", accounts: map[string]CIEntitlementValue{"gitlab:gitlab.com:42": {ExpiresAt: late}}, account: "gitlab:gitlab.com:42", wantTerm: late},
		{name: "gitlab on another host", accounts: map[string]CIEntitlementValue{"gitlab:gitlab.com:42": {}}, account: "gitlab:git.example.com:42", refused: true},
		{name: "the two forges keep their own terms", accounts: map[string]CIEntitlementValue{"github:42": {ExpiresAt: soon}, "gitlab:gitlab.com:42": {ExpiresAt: late}}, account: "gitlab:gitlab.com:42", wantTerm: late},
		{name: "both spellings, the legacy one ends first", accounts: map[string]CIEntitlementValue{"42": {ExpiresAt: soon}, "github:42": {ExpiresAt: late}}, account: "github:42", wantTerm: soon},
		{name: "both spellings, the prefixed one ends first", accounts: map[string]CIEntitlementValue{"42": {ExpiresAt: late}, "github:42": {ExpiresAt: soon}}, account: "github:42", wantTerm: soon},
		{name: "both spellings, only the legacy one has a term", accounts: map[string]CIEntitlementValue{"42": {ExpiresAt: soon}, "github:42": {}}, account: "github:42", wantTerm: soon},
		{name: "both spellings, only the prefixed one has a term", accounts: map[string]CIEntitlementValue{"42": {}, "github:42": {ExpiresAt: soon}}, account: "github:42", wantTerm: soon},
		{name: "both spellings, one is over", accounts: map[string]CIEntitlementValue{"42": {ExpiresAt: late}, "github:42": {ExpiresAt: past}}, account: "github:42", refused: true},
		{name: "a github id that spells a gitlab key", accounts: map[string]CIEntitlementValue{"gitlab:gitlab.com:42": {}}, account: "github:gitlab:gitlab.com:42", refused: true},
		{name: "a prefix with no id", accounts: map[string]CIEntitlementValue{"": {}, "github:": {}}, account: "github:", refused: true},
		{name: "an unknown forge", accounts: map[string]CIEntitlementValue{"bitbucket:42": {}}, account: "bitbucket:42", refused: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			roster := &RosterValue{CIAccounts: tt.accounts}
			got, err := roster.CIEntitlementFor(tt.account, now)
			if tt.refused {
				if !errors.Is(err, ErrCINotEntitled) {
					t.Fatalf("CIEntitlementFor(%q) error = %v, want ErrCINotEntitled", tt.account, err)
				}

				return
			}
			if err != nil {
				t.Fatalf("CIEntitlementFor(%q) error = %v, want nil", tt.account, err)
			}
			if !got.ExpiresAt.Equal(tt.wantTerm) {
				t.Errorf("CIEntitlementFor(%q) term = %v, want %v", tt.account, got.ExpiresAt, tt.wantTerm)
			}
		})
	}
}

// rosterOfV06215 is RosterValue as v0.62.15 shipped it, copied and frozen: the
// shape of the decoder already installed on customers' machines.
type rosterOfV06215 struct {
	IssuedAt        time.Time                     `json:"iat"`
	ExpiresAt       time.Time                     `json:"exp"`
	Subjects        map[string]subjectOfV06215    `json:"subjects"`
	RequiredVersion string                        `json:"minv,omitempty"`
	CIAccounts      map[string]CIEntitlementValue `json:"ci,omitempty"`
	CIRelaxed       bool                          `json:"cilax,omitempty"`
}

// subjectOfV06215 is SubjectValue as the same release shipped it.
type subjectOfV06215 struct {
	Fingerprint string    `json:"fp"`
	ExpiresAt   time.Time `json:"exp"`
}

// Test_RosterValue_isReadByTheDecoderOfV06215 pins that the roster only gained a
// field: what is written today, the installed decoder reads unchanged.
func Test_RosterValue_isReadByTheDecoderOfV06215(t *testing.T) {
	t.Parallel()

	issued := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	written := RosterValue{
		IssuedAt:        issued,
		ExpiresAt:       issued.Add(RosterLifetime),
		Subjects:        map[string]SubjectValue{"subject": {Fingerprint: "SHA256:x", ExpiresAt: issued, GraceEndsAt: issued.Add(time.Hour)}},
		RequiredVersion: "v1.2.3",
		Floors:          []FloorValue{{Version: "v1.2.3", At: issued}},
		CIAccounts: map[string]CIEntitlementValue{
			"42":                   {ExpiresAt: issued},
			"github:42":            {ExpiresAt: issued},
			"gitlab:gitlab.com:42": {ExpiresAt: issued},
		},
		CIRelaxed:     true,
		GitLabIssuers: []string{"https://gitlab.com"},
	}
	raw, marshalErr := json.Marshal(written)
	if marshalErr != nil {
		t.Fatalf("Marshal() error = %v", marshalErr)
	}

	var read rosterOfV06215
	if err := json.Unmarshal(raw, &read); err != nil {
		t.Fatalf("the v0.62.15 shape refused the roster: %v", err)
	}
	if !read.IssuedAt.Equal(written.IssuedAt) || !read.ExpiresAt.Equal(written.ExpiresAt) ||
		read.RequiredVersion != written.RequiredVersion || !read.CIRelaxed ||
		read.Subjects["subject"] != (subjectOfV06215{Fingerprint: "SHA256:x", ExpiresAt: issued}) {
		t.Errorf("the v0.62.15 shape read %+v, want the fields of %+v", read, written)
	}
	//: That binary looks the bare number up, so the legacy entry is the one it
	//: needs while it is in service.
	if _, listed := read.CIAccounts["42"]; !listed {
		t.Error("the v0.62.15 shape lost the legacy CI account")
	}
}
