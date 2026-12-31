package signing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestSigningFetchForceForNewDevices(t *testing.T) {
	for _, test := range []struct {
		name         string
		flag         string
		deleteStatus int
		wantErr      string
	}{
		{name: "dry run", flag: "--dry-run"},
		{name: "confirmed", flag: "--confirm"},
		{name: "failed deletion", flag: "--confirm", deleteStatus: http.StatusInternalServerError, wantErr: "delete replaced profile profile-old"},
	} {
		t.Run(test.name, func(t *testing.T) {
			api := newLifecycleAPI(t)
			api.bundleProfiles = activeDevelopmentProfile
			api.profileDevices["profile-old"] = lifecycleDevicesJSON([4]string{"device-1", "UDID1", "IPHONE", "ENABLED"}, [4]string{"device-2", "UDID2", "IPHONE", "DISABLED"})
			api.devices = lifecycleDevicesJSON([4]string{"device-1", "UDID1", "IPHONE", "ENABLED"}, [4]string{"device-3", "UDID3", "IPHONE", "ENABLED"})
			api.profileCerts = strings.Replace(api.profileCerts, `"attributes":{`, `"attributes":{"certificateContent":"Y2VydA==",`, 1)
			api.profileCerts = strings.TrimSuffix(api.profileCerts, "]}") + `,{"type":"certificates","id":"cert-other","attributes":{"certificateType":"DEVELOPMENT","expirationDate":"2100-01-01T00:00:00Z"}}` +
				`,{"type":"certificates","id":"cert-expired","attributes":{"certificateType":"DEVELOPMENT","expirationDate":"2000-01-01T00:00:00Z"}}]}`
			api.createdProfile = strings.Replace(api.createdProfile, `"attributes":{`, `"attributes":{"profileContent":"cHJvZmlsZQ==",`, 1)
			if test.deleteStatus != 0 {
				api.deleteStatus = test.deleteStatus
			}
			d, stdout, _ := newSigningTestDeps()
			d.Client = func() (*asc.Client, error) { return api.client(), nil }
			outDir := filepath.Join(t.TempDir(), "signing")
			args := []string{"--bundle-id", "com.example.app", "--profile-type", "IOS_APP_DEVELOPMENT", "--certificate-type", "IOS_DEVELOPMENT", "--force-for-new-devices", test.flag, "--output", outDir, "--format", "json"}
			cmd := newSigningFetchCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse(args); err != nil {
				t.Fatal(err)
			}
			err := cmd.Run(context.Background())
			if test.wantErr == "" && err != nil || test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("error = %v, want %q", err, test.wantErr)
			}
			var result asc.SigningFetchResult
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatalf("decode %s: %v", stdout, err)
			}
			lifecycle := result.ProfileLifecycle
			if lifecycle == nil || lifecycle.ReplacedProfileID != "profile-old" ||
				!reflect.DeepEqual(lifecycle.DevicesAdded, []string{"device-3"}) || !reflect.DeepEqual(lifecycle.DevicesRemoved, []string{"device-2"}) {
				t.Fatalf("lifecycle = %+v, want device-3 added and device-2 removed", lifecycle)
			}
			if test.flag == "--dry-run" {
				if _, err := os.Stat(outDir); !result.DryRun || len(api.mutations()) != 0 || !os.IsNotExist(err) {
					t.Fatalf("dry run = %t, mutations = %v, output = %v, want no change", result.DryRun, api.mutations(), err)
				}
				return
			}
			if test.wantErr != "" {
				if !result.Partial || lifecycle.ReplacedProfileState != asc.SigningSyncReplacedProfileUnknown {
					t.Fatalf("result = %+v, lifecycle = %+v, want a partial receipt with an unknown state", result, lifecycle)
				}
				return
			}
			if len(api.createBodies) != 1 || api.createBodies[0].Data.Attributes.Name != "Team Dev" ||
				!reflect.DeepEqual(createDeviceIDs(t, api.createBodies[0]), []string{"device-1", "device-3"}) || !slices.Contains(api.mutations(), "DELETE /v1/profiles/profile-old") {
				t.Fatalf("created = %+v, mutations = %v", api.createBodies, api.mutations())
			}
			// The other developer's certificate has a type fetch does not download.
			if got := createCertificateIDs(api.createBodies[0]); !slices.Equal(got, []string{"cert-1", "cert-other"}) {
				t.Fatalf("certificates = %v, want every valid certificate of the old profile and not the expired one", got)
			}
			if content, err := os.ReadFile(result.ProfileFile); result.ProfileID != "profile-new" || err != nil || string(content) != "profile" {
				t.Fatalf("profile %s = %q, %v, want the new profile written", result.ProfileID, content, err)
			}
		})
	}
}

func createCertificateIDs(payload asc.ProfileCreateRequest) []string {
	ids := []string{}
	for _, certificate := range payload.Data.Relationships.Certificates.Data {
		ids = append(ids, certificate.ID)
	}
	slices.Sort(ids)
	return ids
}

func runSigningFetchForceDevices(t *testing.T, api *lifecycleAPI, extra ...string) (string, error) {
	t.Helper()
	d, stdout, _ := newSigningTestDeps()
	d.Client = func() (*asc.Client, error) { return api.client(), nil }
	cmd := newSigningFetchCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	args := append([]string{"--bundle-id", "com.example.app", "--profile-type", "IOS_APP_DEVELOPMENT", "--force-for-new-devices", "--output", filepath.Join(t.TempDir(), "signing"), "--format", "json"}, extra...)
	if err := cmd.Parse(args); err != nil {
		t.Fatal(err)
	}
	err := cmd.Run(context.Background())
	return stdout.String(), err
}

func TestSigningFetchForceForNewDevicesKeepsProfileWhenInputIsBad(t *testing.T) {
	const content = `"certificateContent":"Y2VydA==",`
	for _, test := range []struct {
		name, profileType, device, content, wantErr string
	}{
		{name: "unknown device", device: "TYPO", content: content, wantErr: "--device TYPO is not a registered device"},
		{name: "disabled device", device: "device-off", content: content, wantErr: "--device device-off is disabled"},
		{name: "device of another platform", device: "device-tv", content: content, wantErr: "--device device-tv (APPLE_TV) cannot be part of"},
		{name: "Vision Pro in a tvOS profile", profileType: "TVOS_APP_DEVELOPMENT", device: "device-vision", content: content, wantErr: "--device device-vision (APPLE_VISION_PRO) cannot be part of"},
		{name: "certificate without content", device: "device-1", wantErr: "certificate cert-1"},
	} {
		for _, mode := range []string{"--confirm", "--dry-run"} {
			t.Run(test.name+" "+mode, func(t *testing.T) {
				api := newLifecycleAPI(t)
				api.bundleProfiles = activeDevelopmentProfile
				api.devices = lifecycleDevicesJSON([4]string{"device-1", "UDID1", "IPHONE", "ENABLED"}, [4]string{"device-off", "UDID2", "IPHONE", "DISABLED"}, [4]string{"device-tv", "UDID3", "APPLE_TV", "ENABLED"}, [4]string{"device-vision", "UDID4", "APPLE_VISION_PRO", "ENABLED"})
				api.profileCerts = strings.Replace(api.profileCerts, `"attributes":{`, `"attributes":{`+test.content, 1)
				args := []string{mode, "--device", test.device}
				if test.profileType != "" {
					api.bundleProfiles = strings.Replace(api.bundleProfiles, "IOS_APP_DEVELOPMENT", test.profileType, 1)
					args = append(args, "--profile-type", test.profileType)
				}
				_, err := runSigningFetchForceDevices(t, api, args...)
				if err == nil || !strings.Contains(err.Error(), test.wantErr) || len(api.mutations()) != 0 {
					t.Fatalf("error = %v, mutations = %v, want %q and no change", err, api.mutations(), test.wantErr)
				}
			})
		}
	}
}

func TestSigningFetchForceForNewDevicesDryRunListsDevicesOfMissingProfile(t *testing.T) {
	api := newLifecycleAPI(t)
	api.bundleProfiles = `{"data":[]}`
	api.devices = lifecycleDevicesJSON([4]string{"device-1", "UDID1", "IPHONE", "ENABLED"})
	api.certificates = strings.Replace(api.certificates, `"attributes":{`, `"attributes":{"certificateContent":"Y2VydA==",`, 1)
	stdout, err := runSigningFetchForceDevices(t, api, "--create-missing", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	var result asc.SigningFetchResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	want := &asc.SigningSyncProfileLifecycle{Action: asc.SigningFetchLifecycleCreated, DevicesAdded: []string{"device-1"}}
	if !result.DryRun || !reflect.DeepEqual(result.ProfileLifecycle, want) || len(api.mutations()) != 0 {
		t.Fatalf("result = %+v, lifecycle = %+v, mutations = %v", result, result.ProfileLifecycle, api.mutations())
	}
}

func TestSigningFetchForceForNewDevicesReportsExistingFile(t *testing.T) {
	for _, test := range []struct {
		name, mode    string
		missingFolder bool
		current       bool
	}{
		{name: "dry run", mode: "--dry-run"},
		{name: "confirmed", mode: "--confirm"},
		{name: "dry run without the folder", mode: "--dry-run", missingFolder: true},
		{name: "dry run of a current profile", mode: "--dry-run", current: true},
		{name: "confirmed with a current profile", mode: "--confirm", current: true},
	} {
		mode := test.mode
		t.Run(test.name, func(t *testing.T) {
			api := newLifecycleAPI(t)
			api.bundleProfiles = activeDevelopmentProfile
			api.profileDevices["profile-old"] = lifecycleDevicesJSON([4]string{"device-1", "UDID1", "IPHONE", "ENABLED"})
			api.devices = lifecycleDevicesJSON([4]string{"device-2", "UDID2", "IPHONE", "ENABLED"})
			api.profileCerts = strings.Replace(api.profileCerts, `"attributes":{`, `"attributes":{"certificateContent":"Y2VydA==",`, 1)
			if test.current {
				api.devices = api.profileDevices["profile-old"]
			}
			outDir := t.TempDir()
			existing := profileOutputPath(outDir, "Team Dev", "", "IOS_APP_DEVELOPMENT")
			if test.missingFolder {
				outDir = filepath.Join(outDir, "missing")
			} else if err := os.WriteFile(existing, []byte("earlier"), 0o600); err != nil {
				t.Fatal(err)
			}
			d, _, stderr := newSigningTestDeps()
			d.Client = func() (*asc.Client, error) { return api.client(), nil }
			cmd := newSigningFetchCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse([]string{"--bundle-id", "com.example.app", "--profile-type", "IOS_APP_DEVELOPMENT", "--force-for-new-devices", "--output", outDir, "--format", "json", mode}); err != nil {
				t.Fatal(err)
			}
			err := cmd.Run(context.Background())
			message := stderr.String()
			if test.missingFolder {
				if err != nil || strings.Contains(message, "Warning") {
					t.Fatalf("error = %v, stderr = %q, want no warning about a folder that --confirm creates", err, message)
				}
				return
			}
			if mode == "--confirm" && err != nil {
				message = err.Error()
			}
			if (err == nil) != (mode == "--dry-run") || !strings.Contains(message, filepath.Base(existing)) || len(api.mutations()) != 0 {
				t.Fatalf("error = %v, stderr = %q, mutations = %v, want %s named and no change", err, stderr, api.mutations(), existing)
			}
		})
	}
}

func TestSigningFetchForceForNewDevicesFinishesInterruptedReplacement(t *testing.T) {
	const profile = `{"type":"profiles","id":%q,"attributes":{"name":%q,"profileType":"IOS_APP_DEVELOPMENT","profileState":"ACTIVE","expirationDate":"2100-01-01T00:00:00Z","profileContent":"cHJvZmlsZQ=="}}`
	old, copied := fmt.Sprintf(profile, "OLD1", "Team Dev"), fmt.Sprintf(profile, "profile-standby", "asc-standby-OLD1.n.Team Dev")
	both := []string{"cert-1", "cert-other"}
	api := newLifecycleAPI(t)
	api.answers = map[string]string{}
	api.bundleProfiles = `{"data":[` + old + `]}`
	api.createdProfile = `{"data":` + fmt.Sprintf(profile, "profile-new", "Team Dev") + `}`
	api.profileDevices["OLD1"] = lifecycleDevicesJSON([4]string{"device-1", "UDID1", "IPHONE", "ENABLED"})
	api.devices = lifecycleDevicesJSON([4]string{"device-2", "UDID2", "IPHONE", "ENABLED"})
	api.profileDevices["profile-standby"] = api.devices
	api.profileCerts = `{"data":[{"type":"certificates","id":"cert-1","attributes":{"certificateType":"IOS_DEVELOPMENT","certificateContent":"Y2VydA==","expirationDate":"2100-01-01T00:00:00Z"}},` +
		`{"type":"certificates","id":"cert-other","attributes":{"certificateType":"DEVELOPMENT","expirationDate":"2100-01-01T00:00:00Z"}}]}`
	run := func(mode string) (asc.SigningFetchResult, string, error) {
		t.Helper()
		api.events, api.createBodies = nil, nil
		d, stdout, stderr := newSigningTestDeps()
		d.Client = func() (*asc.Client, error) { return api.client(), nil }
		cmd := newSigningFetchCommand(d)
		cmd.FlagSet.SetOutput(io.Discard)
		if err := cmd.Parse([]string{"--bundle-id", "com.example.app", "--profile-type", "IOS_APP_DEVELOPMENT", "--certificate-type", "IOS_DEVELOPMENT", "--force-for-new-devices", mode, "--output", filepath.Join(t.TempDir(), "signing"), "--format", "json"}); err != nil {
			t.Fatal(err)
		}
		err := cmd.Run(context.Background())
		var result asc.SigningFetchResult
		if decodeErr := json.Unmarshal(stdout.Bytes(), &result); decodeErr != nil || result.ProfileLifecycle == nil {
			t.Fatalf("receipt = %s, %v (error %v)", stdout, decodeErr, err)
		}
		return result, stderr.String(), err
	}

	api.createStatus = http.StatusConflict
	result, _, err := run("--confirm")
	if err == nil || !result.Partial || result.ProfileLifecycle.TemporaryProfileID != "profile-standby" || !slices.Equal(createCertificateIDs(api.standbyBodies[0]), both) {
		t.Fatalf("result = %+v, lifecycle = %+v, error = %v, want a partial receipt with a copy that has both certificates", result, result.ProfileLifecycle, err)
	}
	api.createStatus = http.StatusCreated

	// The copy is all that is left, or an interrupted cleanup left it next to
	// the current profile.
	api.answers["/v1/profiles/OLD1"] = `{"data":` + old + `}`
	api.answers["/v1/profiles/OLD1/bundleId"] = `{"data":{"type":"bundleIds","id":"bundle-1"}}`
	api.profileDevices["CURRENT1"] = api.devices
	for _, profiles := range []string{copied, fmt.Sprintf(profile, "CURRENT1", "Team Dev") + "," + copied} {
		api.bundleProfiles = `{"data":[` + profiles + `]}`
		result, stderr, err := run("--dry-run")
		if err != nil || len(api.mutations()) != 0 || result.ProfileLifecycle.TemporaryProfileID != "profile-standby" || !slices.Equal(result.CertificateIDs, []string{"cert-1"}) ||
			strings.Contains(stderr, "nothing would change") || !strings.Contains(stderr, "delete temporary profile profile-standby") {
			t.Fatalf("result = %+v, stderr = %q, error = %v, mutations = %v, want the copy reported", result, stderr, err, api.mutations())
		}
	}

	api.bundleProfiles = `{"data":[` + copied + `]}`
	if _, _, err := run("--confirm"); err != nil || len(api.createBodies) != 1 || !slices.Equal(createCertificateIDs(api.createBodies[0]), both) {
		t.Fatalf("created = %+v, error = %v, want the rerun to keep both certificates", api.createBodies, err)
	}
}
