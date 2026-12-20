package builds

import (
	"context"
	"errors"
	"flag"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

func TestDsymsRequiresBuildOrApp(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	d, _ := newBuildsTestDeps(nil)
	cmd := newBuildsDsymsCommand(d)
	err := cmd.Exec(t.Context(), nil)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp usage error, got %v", err)
	}
}

func TestFilterBundlesWithDSYM(t *testing.T) {
	s := func(v string) *string { return &v }

	tests := []struct {
		name     string
		bundles  []dsymBundleInfo
		wantURLs int
	}{
		{
			name:     "no bundles",
			bundles:  nil,
			wantURLs: 0,
		},
		{
			name: "bundle with dsym url",
			bundles: []dsymBundleInfo{
				{BundleID: "com.example.app", DSYMURL: s("https://example.com/dsym.zip")},
			},
			wantURLs: 1,
		},
		{
			name: "bundle without dsym url",
			bundles: []dsymBundleInfo{
				{BundleID: "com.example.app", DSYMURL: nil},
			},
			wantURLs: 0,
		},
		{
			name: "mixed bundles",
			bundles: []dsymBundleInfo{
				{BundleID: "com.example.app", DSYMURL: s("https://example.com/app.zip")},
				{BundleID: "com.example.clip", DSYMURL: nil},
				{BundleID: "com.example.ext", DSYMURL: s("https://example.com/ext.zip")},
			},
			wantURLs: 2,
		},
		{
			name: "empty dsym url string",
			bundles: []dsymBundleInfo{
				{BundleID: "com.example.app", DSYMURL: s("")},
			},
			wantURLs: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := filterBundlesWithDSYM(tt.bundles)
			if len(got) != tt.wantURLs {
				t.Errorf("got %d bundles with dsym URLs, want %d", len(got), tt.wantURLs)
			}
		})
	}
}

func TestDsymFileName(t *testing.T) {
	tests := []struct {
		name         string
		bundleID     string
		appVersion   string
		buildVersion string
		buildID      string
		index        int
		want         string
	}{
		{
			name:         "full info",
			bundleID:     "com.example.app",
			appVersion:   "1.2.3",
			buildVersion: "42",
			buildID:      "build-1",
			want:         "com.example.app-1.2.3-42.dSYM.zip",
		},
		{
			name:         "bundle id with build version",
			bundleID:     "com.example.app",
			buildVersion: "42",
			buildID:      "build-1",
			want:         "com.example.app-42.dSYM.zip",
		},
		{
			name:     "bundle id only fallback to build id",
			bundleID: "com.example.app",
			buildID:  "build-1",
			want:     "com.example.app-build-1.dSYM.zip",
		},
		{
			name:    "fallback to build id",
			buildID: "build-1",
			index:   0,
			want:    "build-1_0.dSYM.zip",
		},
		{
			name:    "fallback with index",
			buildID: "build-1",
			index:   2,
			want:    "build-1_2.dSYM.zip",
		},
		{
			name:         "sanitizes traversal in bundle and version",
			bundleID:     "../evil/bundle",
			appVersion:   "1..0",
			buildVersion: "../../42",
			buildID:      "build/1",
			want:         "_evil_bundle-1_0-___42.dSYM.zip",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := dsymFileName(tt.bundleID, tt.appVersion, tt.buildVersion, tt.buildID, tt.index)
			if got != tt.want {
				t.Errorf("dsymFileName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestResolveBuildOptions_RequiresInput(t *testing.T) {
	d, _ := newBuildsTestDeps(nil)
	_, err := ResolveBuild(t.Context(), d, nil, ResolveBuildOptions{})
	if err == nil {
		t.Fatal("expected error for empty options")
	}
}

func TestResolveBuildOptions_RejectsConflictingSelectors(t *testing.T) {
	t.Run("latest + build-number", func(t *testing.T) {
		d, _ := newBuildsTestDeps(nil)
		_, err := ResolveBuild(t.Context(), d, nil, ResolveBuildOptions{
			AppID:       "app-1",
			Latest:      true,
			BuildNumber: "42",
		})
		if !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("expected flag.ErrHelp (usage error), got: %v", err)
		}
	})

	t.Run("build + app selectors", func(t *testing.T) {
		d, _ := newBuildsTestDeps(nil)
		_, err := ResolveBuild(t.Context(), d, nil, ResolveBuildOptions{
			BuildID: "build-1",
			AppID:   "app-1",
			Latest:  true,
		})
		if !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("expected flag.ErrHelp (usage error), got: %v", err)
		}
	})
}

func TestValidateResolveBuildOptions_BuildIgnoresDefaultAppID(t *testing.T) {
	t.Setenv("ASC_APP_ID", "default-app")

	d, _ := newBuildsTestDeps(nil)
	err := validateResolveBuildOptions(d, ResolveBuildOptions{
		BuildID: "build-1",
	})
	if err != nil {
		t.Fatalf("expected direct --build-id selection to ignore ASC_APP_ID fallback, got %v", err)
	}
}

func TestDSYMDownloadStatusErrorClassificationAndHint(t *testing.T) {
	tests := []struct {
		status      int
		wantRefused bool
	}{
		{status: http.StatusUnauthorized, wantRefused: true},
		{status: http.StatusForbidden, wantRefused: true},
		{status: http.StatusNotFound, wantRefused: true},
		{status: http.StatusGone, wantRefused: true},
		{status: http.StatusInternalServerError, wantRefused: false},
	}

	for _, tc := range tests {
		transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: tc.status,
				Body:       io.NopCloser(strings.NewReader("err")),
			}, nil
		})
		d := dsymDownloadTestDeps(transport)
		root, err := rootfs.New(t.TempDir())
		if err != nil {
			t.Fatalf("rootfs.New: %v", err)
		}
		t.Cleanup(func() { _ = root.Close() })

		_, _, dlErr := downloadDSYMInRoot(context.Background(), d, "https://cdn.example.com/app.dSYM.zip", root, "app.dSYM.zip")
		_, _, hashErr := hashRemoteDSYM(context.Background(), transport, "https://cdn.example.com/app.dSYM.zip")

		for _, err := range []error{dlErr, hashErr} {
			if err == nil {
				t.Fatalf("status %d: expected error, got nil", tc.status)
			}
			var statusErr interface{ HTTPStatusCode() int }
			if !errors.As(err, &statusErr) || statusErr.HTTPStatusCode() != tc.status {
				t.Fatalf("status %d: HTTPStatusCode() = %v, want %d", tc.status, statusErr, tc.status)
			}
			var refusedErr interface{ SignedLinkRefused() bool }
			gotRefused := errors.As(err, &refusedErr) && refusedErr.SignedLinkRefused()
			if gotRefused != tc.wantRefused {
				t.Fatalf("status %d: SignedLinkRefused() = %v, want %v", tc.status, gotRefused, tc.wantRefused)
			}
			var hinted *shared.HintedError
			hasHint := errors.As(err, &hinted) && strings.Contains(hinted.Hint, "expired")
			if hasHint != tc.wantRefused {
				t.Fatalf("status %d: expiry hint present = %v, want %v (err=%v)", tc.status, hasHint, tc.wantRefused, err)
			}
		}
	}
}
