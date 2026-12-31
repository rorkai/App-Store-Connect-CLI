package signing

import (
	"context"
	"encoding/json"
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
		name, device, content, wantErr string
	}{
		{name: "unknown device", device: "TYPO", content: content, wantErr: "--device TYPO is not a registered device"},
		{name: "disabled device", device: "device-off", content: content, wantErr: "--device device-off is disabled"},
		{name: "device of another platform", device: "device-tv", content: content, wantErr: "--device device-tv (APPLE_TV) cannot be part of"},
		{name: "certificate without content", device: "device-1", wantErr: "certificate cert-1"},
	} {
		for _, mode := range []string{"--confirm", "--dry-run"} {
			t.Run(test.name+" "+mode, func(t *testing.T) {
				api := newLifecycleAPI(t)
				api.bundleProfiles = activeDevelopmentProfile
				api.devices = lifecycleDevicesJSON([4]string{"device-1", "UDID1", "IPHONE", "ENABLED"}, [4]string{"device-off", "UDID2", "IPHONE", "DISABLED"}, [4]string{"device-tv", "UDID3", "APPLE_TV", "ENABLED"})
				api.profileCerts = strings.Replace(api.profileCerts, `"attributes":{`, `"attributes":{`+test.content, 1)
				_, err := runSigningFetchForceDevices(t, api, mode, "--device", test.device)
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
	for _, mode := range []string{"--dry-run", "--confirm"} {
		t.Run(mode, func(t *testing.T) {
			api := newLifecycleAPI(t)
			api.bundleProfiles = activeDevelopmentProfile
			api.profileDevices["profile-old"] = lifecycleDevicesJSON([4]string{"device-1", "UDID1", "IPHONE", "ENABLED"})
			api.devices = lifecycleDevicesJSON([4]string{"device-2", "UDID2", "IPHONE", "ENABLED"})
			api.profileCerts = strings.Replace(api.profileCerts, `"attributes":{`, `"attributes":{"certificateContent":"Y2VydA==",`, 1)
			outDir := t.TempDir()
			existing := profileOutputPath(outDir, "Team Dev", "", "IOS_APP_DEVELOPMENT")
			if err := os.WriteFile(existing, []byte("earlier"), 0o600); err != nil {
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
			if mode == "--confirm" && err != nil {
				message = err.Error()
			}
			if (err == nil) != (mode == "--dry-run") || !strings.Contains(message, filepath.Base(existing)) || len(api.mutations()) != 0 {
				t.Fatalf("error = %v, stderr = %q, mutations = %v, want %s named and no change", err, stderr, api.mutations(), existing)
			}
		})
	}
}
