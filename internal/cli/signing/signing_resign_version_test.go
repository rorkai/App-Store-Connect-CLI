package signing

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"go.mozilla.org/pkcs7"
	"howett.net/plist"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// TestSigningResignCommandVersionNumbers runs the whole command with real ad-hoc
// codesign. Only the keychain, Apple's trust anchor, and the signer
// certificate check are replaced.
func TestSigningResignCommandVersionNumbers(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("signing resign is macOS-only")
	}
	const (
		mainPath     = "Payload/App.app"
		extension    = mainPath + "/PlugIns/Widget.appex"
		watchApp     = mainPath + "/Watch/Watch.app"
		watchPlugIn  = watchApp + "/PlugIns/WatchExtension.appex"
		clip         = mainPath + "/AppClips/Clip.app"
		framework    = mainPath + "/Frameworks/Kit.framework"
		shortVersion = "CFBundleShortVersionString"
		buildKey     = "CFBundleVersion"
	)
	fixture := newSigningRunFixture(t, signingRunFixtureOptions{codeSigningLeaf: true})
	executable := mustReadFile(t, "/usr/bin/true")
	bundle := func(bundleID, platform string, extra map[string]any) map[string]any {
		info := map[string]any{
			"CFBundleIdentifier": bundleID, "CFBundleExecutable": "Code", "CFBundleSupportedPlatforms": []any{platform},
			shortVersion: "2.0", buildKey: "42", "Untouched": map[string]any{"count": uint64(3), "data": []byte{1, 2}, "ratio": 0.5, "version": "2.0"},
		}
		maps.Copy(info, extra)
		return info
	}
	withoutBuildNumber := bundle("com.example.app.widget", "iPhoneOS", nil)
	delete(withoutBuildNumber, buildKey)
	infos := map[string]map[string]any{
		mainPath:    bundle("com.example.app", "iPhoneOS", nil),
		extension:   withoutBuildNumber,
		watchApp:    bundle("com.example.app.watch", "WatchOS", map[string]any{signingResignWatchCompanionKey: "com.example.app"}),
		watchPlugIn: bundle("com.example.app.watch.extension", "WatchOS", nil),
		clip:        bundle("com.example.app.Clip", "iPhoneOS", map[string]any{buildKey: uint64(41)}),
		framework:   bundle("com.example.kit", "iPhoneOS", nil),
	}

	for _, test := range []struct {
		name        string
		format      int
		args        []string
		version     string
		buildNumber string
		newBundleID string
		table       bool
	}{
		{name: "version alone in XML", format: plist.XMLFormat, args: []string{"--version", "2.1"}, version: "2.1"},
		{name: "build number alone in binary", format: plist.BinaryFormat, args: []string{"--build-number", "43"}, buildNumber: "43"},
		{name: "both with a new bundle identifier", format: plist.BinaryFormat, args: []string{"--version", "2.1", "--build-number", "43", "--bundle-id", "com.example.white"}, version: "2.1", buildNumber: "43", newBundleID: "com.example.white"},
		{name: "table receipt", format: plist.XMLFormat, args: []string{"--version", "2.1", "--build-number", "43"}, version: "2.1", buildNumber: "43", table: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			targets := maps.Clone(infos)
			if test.newBundleID != "" {
				delete(targets, clip)
			}
			if test.format == plist.BinaryFormat {
				targets[watchPlugIn] = maps.Clone(targets[watchPlugIn])
				targets[watchPlugIn][buildKey] = float32(4.5)
			}
			directory := t.TempDir()
			var entries []signingResignZipEntry
			var manifest signingResignManifest
			manifest.SchemaVersion = 1
			for index, relativePath := range slices.Sorted(maps.Keys(targets)) {
				data, err := plist.Marshal(targets[relativePath], test.format)
				if err != nil {
					t.Fatal(err)
				}
				entries = append(
					entries,
					signingResignZipEntry{name: relativePath + "/Info.plist", data: data, mode: 0o644},
					signingResignZipEntry{name: relativePath + "/Code", data: executable, mode: 0o755},
				)
				if relativePath == framework {
					continue
				}
				bundleID := targets[relativePath]["CFBundleIdentifier"].(string)
				if test.newBundleID != "" {
					bundleID = test.newBundleID + strings.TrimPrefix(bundleID, "com.example.app")
				}
				name := string(rune('a'+index)) + ".mobileprovision"
				if err := os.WriteFile(filepath.Join(directory, name), signingResignVersionProfile(t, fixture, bundleID), 0o600); err != nil {
					t.Fatal(err)
				}
				manifest.Profiles = append(manifest.Profiles, signingResignManifestEntry{BundleID: bundleID, ProfilePath: name})
			}
			input := buildSigningResignZip(t, entries)
			manifestData, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			for name, data := range map[string][]byte{
				"input.ipa": input, "profiles.json": manifestData, "identity.p12": fixture.identity, "password": []byte(fixture.password),
			} {
				if err := os.WriteFile(filepath.Join(directory, name), data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			useSigningResignAdHocTools(t, directory)

			d, stdout, _ := newSigningTestDeps()
			d.Now = func() time.Time { return fixture.now }
			command := newSigningResignCommand(d)
			outputPath := filepath.Join(directory, "output.ipa")
			format := "json"
			if test.table {
				format = "table"
			}
			if err := command.FlagSet.Parse(append([]string{
				"--ipa", filepath.Join(directory, "input.ipa"),
				"--output", outputPath,
				"--identity", filepath.Join(directory, "identity.p12"),
				"--identity-password-file", filepath.Join(directory, "password"),
				"--profiles-manifest", filepath.Join(directory, "profiles.json"),
				"--format", format,
			}, test.args...)); err != nil {
				t.Fatal(err)
			}
			if err := command.Exec(context.Background(), nil); err != nil {
				t.Fatalf("signing resign error = %v", err)
			}

			if !bytes.Equal(mustReadFile(t, filepath.Join(directory, "input.ipa")), input) {
				t.Fatal("the input IPA changed")
			}
			for relativePath, source := range targets {
				want := maps.Clone(source)
				if relativePath != framework {
					if test.version != "" {
						want[shortVersion] = test.version
					}
					if test.buildNumber != "" {
						want[buildKey] = test.buildNumber
					}
					if test.newBundleID != "" {
						want["CFBundleIdentifier"] = test.newBundleID + strings.TrimPrefix(want["CFBundleIdentifier"].(string), "com.example.app")
						if relativePath == watchApp {
							want[signingResignWatchCompanionKey] = test.newBundleID
						}
					}
				}
				var got map[string]any
				gotFormat, err := plist.Unmarshal(readSigningResignVersionMember(t, outputPath, relativePath+"/Info.plist"), &got)
				if err != nil {
					t.Fatal(err)
				}
				if gotFormat != test.format || !reflect.DeepEqual(got, want) {
					t.Fatalf("%s Info.plist = format %d %#v, want format %d %#v", relativePath, gotFormat, got, test.format, want)
				}
			}

			if test.table {
				for _, want := range [][]string{
					{"target." + mainPath + ".version", "2.1"},
					{"target." + mainPath + ".sourceVersion", "2.0"},
					{"target." + clip + ".buildNumber", "43"},
					{"target." + clip + ".sourceBuildNumber", "41"},
				} {
					if !slices.ContainsFunc(strings.Split(stdout.String(), "\n"), func(line string) bool {
						return slices.Equal(strings.Fields(strings.ReplaceAll(line, "│", " ")), want)
					}) {
						t.Fatalf("table has no row %v:\n%s", want, stdout)
					}
				}
				return
			}
			var receipt struct{ Targets []map[string]any }
			if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil {
				t.Fatal(err)
			}
			if len(receipt.Targets) != len(targets)-1 {
				t.Fatalf("receipt has %d targets, want %d", len(receipt.Targets), len(targets)-1)
			}
			for _, target := range receipt.Targets {
				want := map[string]any{}
				source := targets[target["relativePath"].(string)]
				if test.version != "" {
					want["version"], want["sourceVersion"] = test.version, "2.0"
				}
				if test.buildNumber != "" {
					want["buildNumber"] = test.buildNumber
					if value, ok := source[buildKey]; ok {
						want["sourceBuildNumber"] = fmt.Sprint(value)
					}
				}
				got := map[string]any{}
				for _, key := range []string{"version", "sourceVersion", "buildNumber", "sourceBuildNumber"} {
					if value, ok := target[key]; ok {
						got[key] = value
					}
				}
				if !maps.Equal(got, want) {
					t.Fatalf("receipt for %s = %v, want %v", target["relativePath"], got, want)
				}
			}
		})
	}
}

// signingResignVersionProfile returns the fixture's profile for bundleID.
func signingResignVersionProfile(t *testing.T, fixture *signingRunFixture, bundleID string) []byte {
	t.Helper()
	original, err := pkcs7.Parse(fixture.profile)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := pkcs7.NewSignedData(bytes.ReplaceAll(original.Content, []byte("."+fixture.bundleID+"<"), []byte("."+bundleID+"<")))
	if err != nil {
		t.Fatal(err)
	}
	mapped := *fixture
	if mapped.profile, err = signed.Finish(); err != nil {
		t.Fatal(err)
	}
	return appleShapedIOSPackageProfile(t, &mapped)
}

// useSigningResignAdHocTools keeps codesign real but signs ad hoc, so no
// keychain is read or written.
func useSigningResignAdHocTools(t *testing.T, directory string) {
	t.Helper()
	originalDeps, originalTool, originalExtract := signingResignPlatformDepsFn, runSigningResignToolFn, extractSigningResignCertificateFn
	t.Cleanup(func() {
		signingResignPlatformDepsFn, runSigningResignToolFn, extractSigningResignCertificateFn = originalDeps, originalTool, originalExtract
	})
	signingResignPlatformDepsFn = func(*shared.Deps) signingRunDeps {
		return minimalSigningResignDeps(directory, func(context.Context) ([]string, error) { return nil, nil }, os.RemoveAll)
	}
	extractSigningResignCertificateFn = func(context.Context, string, string) error { return nil }
	runSigningResignToolFn = func(ctx context.Context, executable string, args ...string) (signingResignToolOutput, error) {
		if index := slices.Index(args, "--sign"); index >= 0 {
			args[index+1] = "-"
		}
		if index := slices.Index(args, "--keychain"); index >= 0 {
			args = slices.Delete(args, index, index+2)
		}
		args = slices.DeleteFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "-R=") })
		return originalTool(ctx, executable, args...)
	}
}

// writeSigningResignIPAWithDistantFuture stores Foundation's Date.distantFuture
// (year 4001) in a binary Info.plist. The plist library reads that date but
// cannot write it, so its bytes replace those of a writable one.
func writeSigningResignIPAWithDistantFuture(t *testing.T, pathValue string) {
	t.Helper()
	reference := time.Date(2001, time.January, 1, 0, 0, 0, 0, time.UTC)
	info, err := plist.Marshal(map[string]any{
		"CFBundleIdentifier": "com.example.app", "CFBundleExecutable": "App", "CFBundleSupportedPlatforms": []string{"iPhoneOS"},
		"Expires": reference.Add(time.Second),
	}, plist.BinaryFormat)
	if err != nil {
		t.Fatal(err)
	}
	date := func(seconds float64) []byte {
		return binary.BigEndian.AppendUint64([]byte{0x33}, math.Float64bits(seconds))
	}
	if !bytes.Contains(info, date(1)) {
		t.Fatal("fixture has no date to replace")
	}
	data := buildSigningResignZip(t, []signingResignZipEntry{
		{name: "Payload/App.app/Info.plist", data: bytes.Replace(info, date(1), date(63113904000), 1)},
		{name: "Payload/App.app/App", data: mustReadFile(t, "/usr/bin/true"), mode: 0o755},
	})
	if err := os.WriteFile(pathValue, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readSigningResignVersionMember(t *testing.T, archivePath, name string) []byte {
	t.Helper()
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	file, err := reader.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
