package signing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// certificateListJSON takes id, type and expiration date of each certificate.
func certificateListJSON(certificates ...[3]string) string {
	items := make([]string, 0, len(certificates))
	for _, certificate := range certificates {
		items = append(items, fmt.Sprintf(`{"type":"certificates","id":%q,"attributes":{"certificateContent":"Y2VydA==","serialNumber":%q,"certificateType":%q,"activated":true,"expirationDate":%q}}`,
			certificate[0], certificate[0], certificate[1], certificate[2]))
	}
	return `{"data":[` + strings.Join(items, ",") + `]}`
}

// TestSigningFetchForceForNewCertificate moves an active profile to a new
// certificate. The profile must keep its name and devices, a profile with one
// certificate must lose the old one, and a development profile must keep the
// other developers' valid certificates.
func TestSigningFetchForceForNewCertificate(t *testing.T) {
	const later, sooner, past = "2100-01-01T00:00:00Z", "2099-01-01T00:00:00Z", "2000-01-01T00:00:00Z"
	oldCertificate, newCertificate := [3]string{"cert-old", "DISTRIBUTION", sooner}, [3]string{"cert-new", "DISTRIBUTION", later}
	oldDevelopment, newDevelopment := [3]string{"cert-old", "DEVELOPMENT", sooner}, [3]string{"cert-new", "DEVELOPMENT", later}
	for _, test := range []struct {
		name, profileType  string
		flag               string
		inProfile, onTeam  string
		wantCertificates   []string
		wantDevices        []string
		wantAction, stderr string
	}{
		{
			name: "single-certificate profile", profileType: "IOS_APP_ADHOC", flag: "--confirm",
			inProfile: certificateListJSON(oldCertificate), onTeam: certificateListJSON(oldCertificate, newCertificate),
			wantCertificates: []string{"cert-new"}, wantDevices: []string{"device-1"}, wantAction: asc.SigningSyncLifecycleCertificateReplaced,
		},
		{
			name: "profile whose certificate expired", profileType: "IOS_APP_STORE", flag: "--confirm",
			inProfile: certificateListJSON([3]string{"cert-old", "DISTRIBUTION", past}), onTeam: certificateListJSON(newCertificate),
			wantCertificates: []string{"cert-new"}, wantDevices: []string{}, wantAction: asc.SigningSyncLifecycleCertificateReplaced,
		},
		{
			name: "development profile keeps the other valid certificates", profileType: "IOS_APP_DEVELOPMENT", flag: "--confirm",
			inProfile:        certificateListJSON(oldDevelopment, [3]string{"cert-other", "IOS_DEVELOPMENT", sooner}, [3]string{"cert-expired", "DEVELOPMENT", past}),
			onTeam:           certificateListJSON(oldDevelopment, newDevelopment, [3]string{"cert-not-in-profile", "DEVELOPMENT", sooner}),
			wantCertificates: []string{"cert-new", "cert-old", "cert-other"}, wantDevices: []string{"device-1"}, wantAction: asc.SigningSyncLifecycleCertificateReplaced,
		},
		{
			name: "dry run", profileType: "IOS_APP_STORE", flag: "--dry-run",
			inProfile: certificateListJSON(oldCertificate), onTeam: certificateListJSON(oldCertificate, newCertificate),
			wantAction: asc.SigningSyncLifecycleCertificateReplaced, stderr: `would replace profile profile-old ("Team Dev") for com.example.app with a same-name profile that has certificate cert-new`,
		},
		{
			name: "profile that has the newest certificate", profileType: "IOS_APP_STORE", flag: "--confirm",
			inProfile: certificateListJSON(newCertificate), onTeam: certificateListJSON(oldCertificate, newCertificate),
			wantAction: asc.SigningSyncLifecycleUnchanged,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			api := newLifecycleAPI(t)
			api.bundleProfiles = strings.Replace(activeDevelopmentProfile, "IOS_APP_DEVELOPMENT", test.profileType, 1)
			api.bundleProfiles = strings.Replace(api.bundleProfiles, `"attributes":{`, `"attributes":{"profileContent":"cHJvZmlsZQ==",`, 1)
			api.createdProfile = strings.Replace(api.createdProfile, `"attributes":{`, `"attributes":{"profileContent":"cHJvZmlsZQ==",`, 1)
			api.profileCerts, api.certificates = test.inProfile, test.onTeam
			api.profileDevices["profile-old"] = lifecycleDevicesJSON([4]string{"device-1", "UDID1", "IPHONE", "ENABLED"})
			d, stdout, stderr := newSigningTestDeps()
			d.Client = func() (*asc.Client, error) { return api.client(), nil }
			cmd := newSigningFetchCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse([]string{"--bundle-id", "com.example.app", "--profile-type", test.profileType, "--force-for-new-certificate", test.flag, "--output", filepath.Join(t.TempDir(), "signing"), "--format", "json"}); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Run(context.Background()); err != nil {
				t.Fatalf("signing fetch error: %v", err)
			}
			var result asc.SigningFetchResult
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatalf("decode %s: %v", stdout, err)
			}
			if result.ProfileLifecycle == nil || result.ProfileLifecycle.Action != test.wantAction || !strings.Contains(stderr.String(), test.stderr) {
				t.Fatalf("lifecycle = %+v, stderr = %q, want action %s", result.ProfileLifecycle, stderr, test.wantAction)
			}
			if test.wantCertificates == nil {
				if len(api.mutations()) != 0 {
					t.Fatalf("mutations = %v, want none", api.mutations())
				}
				return
			}
			if len(api.createBodies) != 1 || !slices.Contains(api.mutations(), "DELETE /v1/profiles/profile-old") {
				t.Fatalf("created = %+v, mutations = %v", api.createBodies, api.mutations())
			}
			body := api.createBodies[0]
			if body.Data.Attributes.Name != "Team Dev" || !slices.Equal(createCertificateIDs(body), test.wantCertificates) || !slices.Equal(createDeviceIDs(t, body), test.wantDevices) {
				t.Fatalf("new profile %q has certificates %v and devices %v, want %v and %v", body.Data.Attributes.Name, createCertificateIDs(body), createDeviceIDs(t, body), test.wantCertificates, test.wantDevices)
			}
		})
	}
}

// TestResolveSigningAssetsNewCertificateFollowsTheIdentity covers signing sync
// push: the profile has a newer certificate, but not the one of the identity
// that push publishes.
func TestResolveSigningAssetsNewCertificateFollowsTheIdentity(t *testing.T) {
	api := newLifecycleAPI(t)
	api.bundleProfiles = strings.Replace(activeDevelopmentProfile, "IOS_APP_DEVELOPMENT", "IOS_APP_STORE", 1)
	other, own := [3]string{"cert-other", "DISTRIBUTION", "2100-01-01T00:00:00Z"}, [3]string{"cert-own", "DISTRIBUTION", "2099-01-01T00:00:00Z"}
	api.profileCerts, api.certificates = certificateListJSON(other), certificateListJSON(other, own)
	_, certificates, created, err := resolveSigningAssets(context.Background(), api.client(), signingAssetsOptions{
		Now: time.Now, BundleIDResourceID: "bundle-1", BundleIdentifier: "com.example.app", ProfileType: "IOS_APP_STORE",
		ForceForNewCertificate: true,
		CertificateFilter:      func(certificate asc.Resource[asc.CertificateAttributes]) bool { return certificate.ID == "cert-own" },
	})
	if err != nil || !created || len(api.createBodies) != 1 || !slices.Equal(createCertificateIDs(api.createBodies[0]), []string{"cert-own"}) || !slices.Equal(extractIDs(certificates.Data), []string{"cert-own"}) {
		t.Fatalf("error = %v, created = %t %+v, want the certificate of the identity", err, created, api.createBodies)
	}
}

// TestSigningFetchNewCertificateFinishesInterruptedReplacement runs the command
// again when only the temporary copy is left. The copy has an older certificate
// than the team has now, or an expired one, and --device names another device.
func TestSigningFetchNewCertificateFinishesInterruptedReplacement(t *testing.T) {
	for name, expires := range map[string]string{"valid": "2099-01-01T00:00:00Z", "expired": "2000-01-01T00:00:00Z"} {
		t.Run(name, func(t *testing.T) {
			api := newLifecycleAPI(t)
			const profile = `{"type":"profiles","id":%q,"attributes":{"name":%q,"profileType":"IOS_APP_ADHOC","profileState":"ACTIVE","expirationDate":"2100-01-01T00:00:00Z","profileContent":"cHJvZmlsZQ=="}}`
			api.bundleProfiles = `{"data":[` + fmt.Sprintf(profile, "profile-standby", "asc-standby-OLD1.n.Team Dev") + `]}`
			api.createdProfile = `{"data":` + fmt.Sprintf(profile, "profile-new", "Team Dev") + `}`
			api.answers = map[string]string{
				"/v1/profiles/OLD1":          `{"data":` + fmt.Sprintf(profile, "OLD1", "Team Dev") + `}`,
				"/v1/profiles/OLD1/bundleId": `{"data":{"type":"bundleIds","id":"bundle-1"}}`,
			}
			older, newest := [3]string{"cert-old", "DISTRIBUTION", expires}, [3]string{"cert-new", "DISTRIBUTION", "2100-01-01T00:00:00Z"}
			api.profileCerts, api.certificates = certificateListJSON(older), certificateListJSON(older, newest)
			api.profileDevices["profile-standby"] = lifecycleDevicesJSON([4]string{"device-1", "UDID1", "IPHONE", "ENABLED"})
			d, _, _ := newSigningTestDeps()
			d.Client = func() (*asc.Client, error) { return api.client(), nil }
			cmd := newSigningFetchCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse([]string{"--bundle-id", "com.example.app", "--profile-type", "IOS_APP_ADHOC", "--force-for-new-certificate", "--confirm", "--create-missing", "--device", "device-2", "--output", filepath.Join(t.TempDir(), "signing"), "--format", "json"}); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Run(context.Background()); err != nil {
				t.Fatalf("signing fetch error: %v", err)
			}
			if len(api.createBodies) != 1 || !slices.Equal(createCertificateIDs(api.createBodies[0]), []string{"cert-new"}) || !slices.Equal(createDeviceIDs(t, api.createBodies[0]), []string{"device-1"}) {
				t.Fatalf("created = %+v, want the newest certificate and the devices of the copy", api.createBodies)
			}
		})
	}
}

// TestResolveSigningAssetsKeepsAProfileListedWithoutCertificateContent has a
// profile with the certificate of the identity, but App Store Connect lists that
// certificate without its content, so it cannot be compared with the identity.
func TestResolveSigningAssetsKeepsAProfileListedWithoutCertificateContent(t *testing.T) {
	api := newLifecycleAPI(t)
	api.bundleProfiles = strings.Replace(activeDevelopmentProfile, "IOS_APP_DEVELOPMENT", "IOS_APP_STORE", 1)
	api.certificates = certificateListJSON([3]string{"cert-own", "DISTRIBUTION", "2100-01-01T00:00:00Z"})
	api.profileCerts = strings.Replace(api.certificates, `"certificateContent":"Y2VydA==",`, "", 1)
	profile, _, created, err := resolveSigningAssets(context.Background(), api.client(), signingAssetsOptions{
		Now: time.Now, BundleIDResourceID: "bundle-1", BundleIdentifier: "com.example.app", ProfileType: "IOS_APP_STORE",
		ForceForNewCertificate: true,
		CertificateFilter: func(certificate asc.Resource[asc.CertificateAttributes]) bool {
			return certificate.Attributes.CertificateContent != ""
		},
	})
	if err != nil || created || profile.Data.ID != "profile-old" || len(api.mutations()) != 0 {
		t.Fatalf("error = %v, created = %t, mutations = %v, want the profile left alone", err, created, api.mutations())
	}
}
