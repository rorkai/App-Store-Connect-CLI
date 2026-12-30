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
		{name: "without confirmation", wantErr: "--confirm"},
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
			api.createdProfile = strings.Replace(api.createdProfile, `"attributes":{`, `"attributes":{"profileContent":"cHJvZmlsZQ==",`, 1)
			if test.deleteStatus != 0 {
				api.deleteStatus = test.deleteStatus
			}
			d, stdout, _ := newSigningTestDeps()
			d.Client = func() (*asc.Client, error) { return api.client(), nil }
			outDir := filepath.Join(t.TempDir(), "signing")
			args := []string{"--bundle-id", "com.example.app", "--profile-type", "IOS_APP_DEVELOPMENT", "--force-for-new-devices", "--output", outDir, "--format", "json"}
			if test.flag != "" {
				args = append(args, test.flag)
			}
			cmd := newSigningFetchCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse(args); err != nil {
				t.Fatal(err)
			}
			err := cmd.Run(context.Background())
			if test.wantErr == "" && err != nil || test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("error = %v, want %q", err, test.wantErr)
			}
			if test.flag == "" {
				if len(api.events) != 0 {
					t.Fatalf("requests = %v, want none without confirmation", api.events)
				}
				return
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
			if content, err := os.ReadFile(result.ProfileFile); result.ProfileID != "profile-new" || err != nil || string(content) != "profile" {
				t.Fatalf("profile %s = %q, %v, want the new profile written", result.ProfileID, content, err)
			}
		})
	}
}
