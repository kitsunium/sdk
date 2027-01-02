// Package selfupdate — the platform every Service in this suite is built for.
package selfupdate

import (
	"errors"
	"net/http"
	"os"
	"slices"
	"sync"
	"testing"

	coreupd "github.com/kitsunium/sdk/framework/internal/core/selfupdate"
	"github.com/kitsunium/sdk/pkg/v1/errs"
)

// fixtureGOOS is the platform every Service this suite constructs is built
// for; see TestMain.
const fixtureGOOS string = "linux"

// TestMain pins the platform every Service in this suite is built for.
//
// The update pipeline is platform-independent code steered by two platform
// facts — the archive format and the asset name — and its fixtures are built
// for ONE platform: a tar.gz, and a manifest naming that platform's asset. Left
// to runtime.GOOS they changed meaning with the host: on Windows every Service
// expected a zip, met the tar.gz and reported ARCHIVE_UNREADABLE. Pinning runtimeGOOS ONCE,
// before any test runs, gives every host the same verdict and races nothing —
// the Service comment's warning is about mutating it under t.Parallel.
//
// Nothing about Windows goes untested for it: the Windows steps are asserted
// on Services built for Windows explicitly, on every host, in
// replace_internal_test.go — and the zip and .exe shapes by the tables that already build a Service per platform.
func TestMain(m *testing.M) {
	runtimeGOOS = func() string { return fixtureGOOS }
	os.Exit(m.Run())
}

// recordingGetter answers every URL with an error or a canned body, and keeps
// the URLs it was asked for so a test can prove what was — and was not —
// fetched.
type recordingGetter struct {
	mu     sync.Mutex
	asked  []string
	answer func(url string) (*http.Response, error)
}

// Get implements Getter, recording the URL first.
func (r *recordingGetter) Get(url string) (*http.Response, error) {
	r.record(url)
	//: a getter with no answer is offline.
	if r.answer == nil {
		return nil, errors.New("recordingGetter: offline")
	}
	return r.answer(url)
}

// record keeps one URL the getter was asked for.
func (r *recordingGetter) record(url string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, url)
}

// urls returns the URLs asked for so far.
func (r *recordingGetter) urls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.asked)
}

// untouchedFS is a FileSystem that fails the test the moment anything tries
// to stage, chmod, rename or remove: a refused replacement must write nothing.
func untouchedFS(t *testing.T) *mockFileSystem {
	t.Helper()
	return &mockFileSystem{
		createTempFunc: func(dir, _ string) (*os.File, error) {
			t.Errorf("CreateTemp(%q) was called — a refused replacement staged a file", dir)
			return nil, errors.New("refused")
		},
		chmodFunc: func(name string, _ os.FileMode) error {
			t.Errorf("Chmod(%q) was called — a refused replacement touched the disk", name)
			return nil
		},
		renameFunc: func(oldpath, newpath string) error {
			t.Errorf("Rename(%q, %q) was called — a refused replacement replaced something", oldpath, newpath)
			return nil
		},
		removeFunc: func(name string) error {
			t.Errorf("Remove(%q) was called — a refused replacement touched the disk", name)
			return nil
		},
	}
}

// TestNoPlatformIsRefusedBeforeTheDownload pins that a Service built for
// Windows goes on to the download like any other, and that a build with no
// vendor key is refused first on every platform.
//
// Windows used to be refused here: its running executable cannot simply be
// renamed over. replace.go goes round that.
func TestNoPlatformIsRefusedBeforeTheDownload(t *testing.T) {
	t.Parallel()
	pub, _ := vendorKeypair(t)
	type tc struct {
		name string
		// goos is the platform the Service is built for.
		goos string
		// keyed gives the Service a vendor key.
		keyed bool
		// want is the refusal expected, and whether any URL may be fetched.
		want        errs.Code
		wantFetches bool
	}
	tests := []tc{
		{name: "a windows target goes on to the download", goos: "windows", keyed: true, want: coreupd.CodeDownloadFailed, wantFetches: true},
		{name: "a windows target with no vendor key", goos: "windows", want: coreupd.CodeNoVendorKey},
		{name: "a linux target goes on to the download", goos: "linux", keyed: true, want: coreupd.CodeDownloadFailed, wantFetches: true},
	}
	runCase := func(t *testing.T, c tc) {
		t.Helper()
		getter := &recordingGetter{}
		svc := NewUpdaterWithDeps("v1.0.0", testSource, getter, untouchedFS(t), &mockCopier{})
		svc.goos = c.goos
		//: a vendor key when the row has one; without it, the key is refused first.
		if c.keyed {
			svc = svc.WithVendorKey(pub)
		}

		err := svc.downloadAndReplace("v2.0.0", nil)

		//: the row's refusal, by its code.
		if !errs.HasCode(err, c.want) {
			t.Fatalf("downloadAndReplace on a %s target = %v, want code %v", c.goos, err, c.want)
		}
		//: fetched as soon as the key allows it.
		if fetched := getter.urls(); (len(fetched) > 0) != c.wantFetches {
			t.Fatalf("fetched %v, want fetches=%v", fetched, c.wantFetches)
		}
	}
	//: one subtest per target.
	for _, c := range tests {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runCase(t, c)
		})
	}
}
