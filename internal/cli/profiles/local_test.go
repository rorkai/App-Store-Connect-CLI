package profiles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"howett.net/plist"
)

func TestResolveProfilesInstallDirVersionBoundary(t *testing.T) {
	originalGOOS := profilesRuntimeGOOS
	originalHomeDir := profilesUserHomeDirFn
	originalActiveVersion := activeXcodeMajorVersionFn
	t.Cleanup(func() {
		profilesRuntimeGOOS = originalGOOS
		profilesUserHomeDirFn = originalHomeDir
		activeXcodeMajorVersionFn = originalActiveVersion
	})

	profilesRuntimeGOOS = "darwin"
	homeDir := t.TempDir()
	profilesUserHomeDirFn = func() (string, error) { return homeDir, nil }

	tests := []struct {
		major    int
		relative string
	}{
		{major: 15, relative: filepath.Join("Library", "MobileDevice", "Provisioning Profiles")},
		{major: 16, relative: filepath.Join("Library", "Developer", "Xcode", "UserData", "Provisioning Profiles")},
		{major: 27, relative: filepath.Join("Library", "Developer", "Xcode", "UserData", "Provisioning Profiles")},
	}

	for _, test := range tests {
		activeXcodeMajorVersionFn = func(context.Context) (int, error) { return test.major, nil }
		got, err := resolveProfilesInstallDir(context.Background(), os.Stderr, "")
		if err != nil {
			t.Fatalf("resolveProfilesInstallDir() for Xcode %d error = %v", test.major, err)
		}
		want := filepath.Join(homeDir, test.relative)
		if got != want {
			t.Fatalf("resolveProfilesInstallDir() for Xcode %d = %q, want %q", test.major, got, want)
		}
	}
}

func TestResolveProfilesInstallDirExplicitOverrideSkipsDiscovery(t *testing.T) {
	originalGOOS := profilesRuntimeGOOS
	originalHomeDir := profilesUserHomeDirFn
	originalActiveVersion := activeXcodeMajorVersionFn
	t.Cleanup(func() {
		profilesRuntimeGOOS = originalGOOS
		profilesUserHomeDirFn = originalHomeDir
		activeXcodeMajorVersionFn = originalActiveVersion
	})

	profilesRuntimeGOOS = "linux"
	profilesUserHomeDirFn = func() (string, error) { panic("home lookup must not run") }
	activeXcodeMajorVersionFn = func(context.Context) (int, error) { panic("Xcode discovery must not run") }

	input := filepath.Join(t.TempDir(), "nested", "..", "profiles")
	got, err := resolveProfilesInstallDir(context.Background(), os.Stderr, input)
	if err != nil {
		t.Fatalf("resolveProfilesInstallDir() error = %v", err)
	}
	if want := filepath.Clean(input); got != want {
		t.Fatalf("resolveProfilesInstallDir() = %q, want %q", got, want)
	}
}

func TestResolveProfilesInstallDirFallsBackToLegacyDirectory(t *testing.T) {
	tests := []struct {
		name  string
		major int
		err   error
	}{
		{name: "discovery failure", err: errors.New("xcodebuild -version failed: command line tools instance")},
		{name: "unusable major version", major: 0},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			originalGOOS := profilesRuntimeGOOS
			originalHomeDir := profilesUserHomeDirFn
			originalActiveVersion := activeXcodeMajorVersionFn
			t.Cleanup(func() {
				profilesRuntimeGOOS = originalGOOS
				profilesUserHomeDirFn = originalHomeDir
				activeXcodeMajorVersionFn = originalActiveVersion
			})

			profilesRuntimeGOOS = "darwin"
			homeDir := t.TempDir()
			profilesUserHomeDirFn = func() (string, error) { return homeDir, nil }
			activeXcodeMajorVersionFn = func(context.Context) (int, error) { return test.major, test.err }

			var got string
			var err error
			stderr := captureProfilesStderr(t, func() {
				got, err = resolveProfilesInstallDir(context.Background(), os.Stderr, "")
			})
			if err != nil {
				t.Fatalf("resolveProfilesInstallDir() error = %v, want the legacy default", err)
			}
			want := filepath.Join(homeDir, "Library", "MobileDevice", "Provisioning Profiles")
			if got != want {
				t.Fatalf("resolveProfilesInstallDir() = %q, want %q", got, want)
			}
			if lines := strings.Count(strings.TrimSpace(stderr), "\n") + 1; lines != 1 {
				t.Fatalf("expected a single stderr notice, got %q", stderr)
			}
			for _, wantText := range []string{"active Xcode", want, "--install-dir"} {
				if !strings.Contains(stderr, wantText) {
					t.Fatalf("stderr notice %q missing %q", stderr, wantText)
				}
			}
		})
	}
}

func captureProfilesStderr(t *testing.T, fn func()) string {
	t.Helper()

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stderr pipe: %v", err)
	}
	original := os.Stderr
	os.Stderr = writer
	cleanup := func() {
		os.Stderr = original
		_ = writer.Close()
	}
	defer cleanup()

	captured := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, reader)
		_ = reader.Close()
		captured <- buf.String()
	}()

	fn()

	cleanup()
	return <-captured
}

func TestCaptureProfilesStderrRestoresAfterGoexit(t *testing.T) {
	original := os.Stderr
	t.Cleanup(func() { os.Stderr = original })

	writerCh := make(chan *os.File, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		captureProfilesStderr(t, func() {
			writerCh <- os.Stderr
			// testing.T.Fatal and testing.T.FailNow both terminate their
			// goroutine with runtime.Goexit after running deferred cleanup.
			runtime.Goexit()
		})
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("captureProfilesStderr did not exit after runtime.Goexit")
	}
	if os.Stderr != original {
		t.Fatal("captureProfilesStderr did not restore os.Stderr after runtime.Goexit")
	}
	var writer *os.File
	select {
	case writer = <-writerCh:
	case <-time.After(time.Second):
		t.Fatal("captureProfilesStderr did not expose the redirected writer")
	}
	t.Cleanup(func() { _ = writer.Close() })
	if _, err := writer.Write([]byte("probe")); err == nil {
		t.Fatal("captureProfilesStderr did not close the pipe writer after runtime.Goexit")
	}
}

func TestResolveProfilesInstallDirPreservesCancellation(t *testing.T) {
	originalGOOS := profilesRuntimeGOOS
	originalActiveVersion := activeXcodeMajorVersionFn
	t.Cleanup(func() {
		profilesRuntimeGOOS = originalGOOS
		activeXcodeMajorVersionFn = originalActiveVersion
	})

	profilesRuntimeGOOS = "darwin"
	activeXcodeMajorVersionFn = func(ctx context.Context) (int, error) { return 0, ctx.Err() }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := resolveProfilesInstallDir(ctx, os.Stderr, "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("resolveProfilesInstallDir() error = %v, want context.Canceled", err)
	}
}

func TestResolveProfilesInstallDirHomeFailureIsRuntimeError(t *testing.T) {
	originalGOOS := profilesRuntimeGOOS
	originalHomeDir := profilesUserHomeDirFn
	originalActiveVersion := activeXcodeMajorVersionFn
	t.Cleanup(func() {
		profilesRuntimeGOOS = originalGOOS
		profilesUserHomeDirFn = originalHomeDir
		activeXcodeMajorVersionFn = originalActiveVersion
	})

	profilesRuntimeGOOS = "darwin"
	activeXcodeMajorVersionFn = func(context.Context) (int, error) { return 16, nil }
	homeErr := errors.New("home unavailable")
	profilesUserHomeDirFn = func() (string, error) { return "", homeErr }

	_, err := resolveProfilesInstallDirForCommand(context.Background(), newTestDeps(), "", "profiles local list")
	if !errors.Is(err, homeErr) {
		t.Fatalf("resolveProfilesInstallDirForCommand() error = %v, want home error", err)
	}
	if errors.Is(err, flag.ErrHelp) {
		t.Fatalf("home failure must be a runtime error, got %v", err)
	}
	if !strings.HasPrefix(err.Error(), "profiles local list: resolve install directory:") {
		t.Fatalf("unexpected command context: %v", err)
	}
}

func TestResolveProfilesInstallDirNonMacRequiresOverride(t *testing.T) {
	originalGOOS := profilesRuntimeGOOS
	t.Cleanup(func() { profilesRuntimeGOOS = originalGOOS })
	profilesRuntimeGOOS = "linux"

	_, err := resolveProfilesInstallDir(context.Background(), os.Stderr, "")
	if !errors.Is(err, errProfilesInstallDirRequired) {
		t.Fatalf("resolveProfilesInstallDir() error = %v, want --install-dir requirement", err)
	}
}

func TestIsExpired(t *testing.T) {
	t0 := time.Date(2026, 2, 16, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name      string
		expiresAt time.Time
		now       time.Time
		want      bool
	}{
		{name: "zero", expiresAt: time.Time{}, now: t0, want: false},
		{name: "before", expiresAt: t0.Add(1 * time.Second), now: t0, want: false},
		{name: "equal", expiresAt: t0, now: t0, want: true},
		{name: "after", expiresAt: t0.Add(-1 * time.Second), now: t0, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isExpired(tt.expiresAt, tt.now); got != tt.want {
				t.Fatalf("isExpired(expiresAt=%s, now=%s)=%t, want %t", tt.expiresAt.Format(time.RFC3339Nano), tt.now.Format(time.RFC3339Nano), got, tt.want)
			}
		})
	}
}

func TestProfilesLocalInstallUsesMacOSProvisioningProfileExtension(t *testing.T) {
	root := t.TempDir()
	sourcePath := filepath.Join(root, "downloaded-profile")
	installDir := filepath.Join(root, "installed")
	const uuid = "01234567-89ab-cdef-0123-456789abcdef"

	data, err := plist.Marshal(map[string]any{
		"UUID":                 uuid,
		"Name":                 "Mac App Store",
		"TeamIdentifier":       []string{"TEAM123"},
		"Platform":             []string{"OSX"},
		"ExpirationDate":       time.Now().Add(time.Hour),
		"Entitlements":         map[string]any{"application-identifier": "TEAM123.com.example.mac"},
		"CreationDate":         time.Now().Add(-time.Hour),
		"ProvisionsAllDevices": false,
	}, plist.XMLFormat)
	if err != nil {
		t.Fatalf("marshal profile fixture: %v", err)
	}
	if err := os.WriteFile(sourcePath, data, 0o600); err != nil {
		t.Fatalf("write profile fixture: %v", err)
	}

	cmd := newProfilesLocalInstallCommand(newTestDeps())
	if err := cmd.Parse([]string{"--path", sourcePath, "--install-dir", installDir, "--output", "json"}); err != nil {
		t.Fatalf("parse install flags: %v", err)
	}
	if err := cmd.Run(context.Background()); err != nil {
		t.Fatalf("install macOS profile: %v", err)
	}

	modernPath := filepath.Join(installDir, uuid+".provisionprofile")
	if _, err := os.Stat(modernPath); err != nil {
		t.Fatalf("macOS profile was not installed at %q: %v", modernPath, err)
	}
	legacyPath := filepath.Join(installDir, uuid+".mobileprovision")
	if _, err := os.Stat(legacyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("macOS profile unexpectedly used legacy path %q (err=%v)", legacyPath, err)
	}
}

func TestProfilesLocalInstallDetectsLegacyPathForMacOSProfile(t *testing.T) {
	root := t.TempDir()
	installDir := filepath.Join(root, "installed")
	const uuid = "01234567-89ab-cdef-0123-456789abcdef"
	legacyPath := filepath.Join(installDir, uuid+".mobileprovision")
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatalf("create install dir: %v", err)
	}
	if err := os.WriteFile(legacyPath, []byte("legacy"), 0o600); err != nil {
		t.Fatalf("write legacy profile: %v", err)
	}

	path, exists, err := resolveProfileInstallPath(installDir, uuid, ".provisionprofile")
	if err != nil {
		t.Fatalf("resolve install path: %v", err)
	}
	if !exists || path != legacyPath {
		t.Fatalf("resolve install path = (%q, %t), want (%q, true)", path, exists, legacyPath)
	}
}

func TestProfilesLocalInstallRejectsDuplicateExtensionsForSameUUID(t *testing.T) {
	installDir := t.TempDir()
	const uuid = "01234567-89ab-cdef-0123-456789abcdef"
	for _, extension := range []string{".mobileprovision", ".provisionprofile"} {
		if err := os.WriteFile(filepath.Join(installDir, uuid+extension), []byte("profile"), 0o600); err != nil {
			t.Fatalf("write %s profile: %v", extension, err)
		}
	}

	_, _, err := resolveProfileInstallPath(installDir, uuid, ".provisionprofile")
	if err == nil || !strings.Contains(err.Error(), "duplicate installed profiles") {
		t.Fatalf("resolve install path error = %v, want duplicate-path error", err)
	}
}

func TestProfilesLocalInstallForceReplacesLegacyPathWithoutDuplicate(t *testing.T) {
	root := t.TempDir()
	installDir := filepath.Join(root, "installed")
	sourcePath := filepath.Join(root, "mac.provisionprofile")
	const uuid = "01234567-89ab-cdef-0123-456789abcdef"
	data, err := plist.Marshal(map[string]any{
		"UUID":           uuid,
		"Name":           "Mac App Store",
		"TeamIdentifier": []string{"TEAM123"},
		"Platform":       []string{"OSX"},
		"ExpirationDate": time.Now().Add(time.Hour),
		"Entitlements":   map[string]any{"application-identifier": "TEAM123.com.example.mac"},
	}, plist.XMLFormat)
	if err != nil {
		t.Fatalf("marshal profile fixture: %v", err)
	}
	if err := os.WriteFile(sourcePath, data, 0o600); err != nil {
		t.Fatalf("write profile fixture: %v", err)
	}
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatalf("create install dir: %v", err)
	}
	legacyPath := filepath.Join(installDir, uuid+".mobileprovision")
	if err := os.WriteFile(legacyPath, []byte("old profile"), 0o600); err != nil {
		t.Fatalf("write legacy profile: %v", err)
	}

	cmd := newProfilesLocalInstallCommand(newTestDeps())
	if err := cmd.Parse([]string{"--path", sourcePath, "--install-dir", installDir, "--force", "--output", "json"}); err != nil {
		t.Fatalf("parse install flags: %v", err)
	}
	if err := cmd.Run(context.Background()); err != nil {
		t.Fatalf("force-install macOS profile over legacy path: %v", err)
	}
	got, err := os.ReadFile(legacyPath)
	if err != nil {
		t.Fatalf("read replaced legacy profile: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("legacy profile path was not replaced with the new profile")
	}
	if info, err := os.Stat(legacyPath); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("replaced profile = %v (%v), want mode 0600 kept", info, err)
	}
	modernPath := filepath.Join(installDir, uuid+".provisionprofile")
	if _, err := os.Stat(modernPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("force install created duplicate path %q (err=%v)", modernPath, err)
	}
}

func TestScanLocalProfilesIncludesBothProfileExtensions(t *testing.T) {
	installDir := t.TempDir()
	now := time.Now()
	fixtures := []struct {
		name     string
		platform string
		expires  time.Time
	}{
		{name: "mac.provisionprofile", platform: "OSX", expires: now.Add(time.Hour)},
		{name: "ios.mobileprovision", platform: "iOS", expires: now.Add(time.Hour)},
	}
	for index, fixture := range fixtures {
		data, err := plist.Marshal(map[string]any{
			"UUID":           fmt.Sprintf("01234567-89ab-cdef-0123-456789abcde%d", index),
			"Name":           fixture.name,
			"TeamIdentifier": []string{"TEAM123"},
			"Platform":       []string{fixture.platform},
			"ExpirationDate": fixture.expires,
			"Entitlements":   map[string]any{"application-identifier": fmt.Sprintf("TEAM123.com.example.%d", index)},
		}, plist.XMLFormat)
		if err != nil {
			t.Fatalf("marshal %s: %v", fixture.name, err)
		}
		if err := os.WriteFile(filepath.Join(installDir, fixture.name), data, 0o600); err != nil {
			t.Fatalf("write %s: %v", fixture.name, err)
		}
	}

	items, skipped, err := scanLocalProfiles(installDir, now)
	if err != nil {
		t.Fatalf("scan local profiles: %v", err)
	}
	if len(skipped) != 0 {
		t.Fatalf("scan skipped valid profiles: %#v", skipped)
	}
	if len(items) != len(fixtures) {
		t.Fatalf("scan returned %d profiles, want %d: %#v", len(items), len(fixtures), items)
	}
	paths := map[string]bool{}
	for _, item := range items {
		paths[filepath.Base(item.Path)] = true
	}
	for _, fixture := range fixtures {
		if !paths[fixture.name] {
			t.Fatalf("scan did not return %s: %#v", fixture.name, items)
		}
	}
}

func TestProfilesLocalCleanRemovesExpiredMacOSProfile(t *testing.T) {
	tests := []struct {
		name            string
		readOnlyDir     bool
		vanishFirst     bool
		renewFirst      bool
		wantErr         string
		wantProfileGone bool
	}{
		{name: "deletes expired profile", wantProfileGone: true},
		{name: "fails when the profile cannot be deleted", readOnlyDir: true, wantErr: "1 expired profile could not be deleted"},
		{name: "counts a profile removed after the scan as deleted", vanishFirst: true, wantProfileGone: true},
		{name: "keeps a profile renewed at the same path after the scan", renewFirst: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.readOnlyDir && (runtime.GOOS == "windows" || os.Geteuid() == 0) {
				t.Skip("directory permissions do not block deletion on Windows or as root")
			}
			root := t.TempDir()
			installDir := filepath.Join(root, "installed")
			const uuid = "01234567-89ab-cdef-0123-456789abcdef"
			data, err := plist.Marshal(map[string]any{
				"UUID":           uuid,
				"Name":           "Expired Mac App Store",
				"TeamIdentifier": []string{"TEAM123"},
				"Platform":       []string{"OSX"},
				"ExpirationDate": time.Now().Add(-time.Hour),
				"Entitlements":   map[string]any{"application-identifier": "TEAM123.com.example.mac"},
			}, plist.XMLFormat)
			if err != nil {
				t.Fatalf("marshal profile fixture: %v", err)
			}
			profilePath := filepath.Join(installDir, uuid+".provisionprofile")
			if err := os.MkdirAll(installDir, 0o755); err != nil {
				t.Fatalf("create install dir: %v", err)
			}
			if err := os.WriteFile(profilePath, data, 0o600); err != nil {
				t.Fatalf("write profile fixture: %v", err)
			}
			if tt.readOnlyDir {
				if err := os.Chmod(installDir, 0o555); err != nil {
					t.Fatalf("make install dir read-only: %v", err)
				}
				t.Cleanup(func() { _ = os.Chmod(installDir, 0o755) })
			}

			if tt.vanishFirst {
				original := deleteLocalProfileFile
				deleteLocalProfileFile = func(item localProfile) error {
					if err := os.Remove(item.Path); err != nil {
						t.Fatalf("remove profile before delete: %v", err)
					}
					return original(item)
				}
				t.Cleanup(func() { deleteLocalProfileFile = original })
			}

			if tt.renewFirst {
				original := deleteLocalProfileFile
				deleteLocalProfileFile = func(item localProfile) error {
					if err := os.WriteFile(item.Path, []byte("renewed profile"), 0o600); err != nil {
						t.Fatalf("renew profile before delete: %v", err)
					}
					return original(item)
				}
				t.Cleanup(func() { deleteLocalProfileFile = original })
			}

			deps := newTestDeps()
			cmd := newProfilesLocalCleanCommand(deps)
			if err := cmd.Parse([]string{"--install-dir", installDir, "--expired", "--confirm", "--output", "json"}); err != nil {
				t.Fatalf("parse clean flags: %v", err)
			}
			err = cmd.Run(context.Background())
			if tt.wantErr == "" && err != nil {
				t.Fatalf("clean expired macOS profile: %v", err)
			}
			if tt.wantErr == "" {
				var result localCleanResult
				if err := json.Unmarshal(deps.IO.Out.(*bytes.Buffer).Bytes(), &result); err != nil {
					t.Fatalf("decode clean output: %v", err)
				}
				wantDeleted, wantSkipped := 1, 0
				if tt.renewFirst {
					wantDeleted, wantSkipped = 0, 1
				}
				if result.Deleted != wantDeleted || result.Skipped != wantSkipped {
					t.Fatalf("deleted = %d, skipped = %d, want %d and %d", result.Deleted, result.Skipped, wantDeleted, wantSkipped)
				}
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("clean error = %v, want %q", err, tt.wantErr)
			}
			_, statErr := os.Stat(profilePath)
			if gone := errors.Is(statErr, os.ErrNotExist); gone != tt.wantProfileGone {
				t.Fatalf("profile removed = %t, want %t (stat err=%v)", gone, tt.wantProfileGone, statErr)
			}
		})
	}
}

func TestProfilesLocalCleanStopsWhenCanceled(t *testing.T) {
	installDir := t.TempDir()
	for _, uuid := range []string{"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"} {
		data, err := plist.Marshal(map[string]any{"UUID": uuid, "ExpirationDate": time.Now().Add(-time.Hour)}, plist.XMLFormat)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(installDir, uuid+".mobileprovision"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	original := deleteLocalProfileFile
	deleteLocalProfileFile = func(item localProfile) error {
		cancel()
		return original(item)
	}
	t.Cleanup(func() { deleteLocalProfileFile = original })

	deps := newTestDeps()
	cmd := newProfilesLocalCleanCommand(deps)
	if err := cmd.Parse([]string{"--install-dir", installDir, "--expired", "--confirm", "--output", "json"}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want the cancellation", err)
	}
	var result localCleanResult
	if err := json.Unmarshal(deps.IO.Out.(*bytes.Buffer).Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	left, err := os.ReadDir(installDir)
	if err != nil {
		t.Fatal(err)
	}
	if result.Planned != 2 || result.Deleted != 1 || result.Skipped != 1 || len(result.SkippedItems) != 1 || len(left) != 1 {
		t.Fatalf("result = %+v, left = %d, want 1 of 2 deleted, 1 skipped, and 1 left", result, len(left))
	}
}
