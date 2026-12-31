package signing

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"howett.net/plist"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	signingpkg "github.com/rudrankriyam/App-Store-Connect-CLI/internal/signing"
)

func runLifecyclePush(t *testing.T, client *asc.Client, remoteURL, profileType string, args ...string) error {
	t.Helper()
	d, _, _ := newSigningTestDeps()
	d.Client = func() (*asc.Client, error) { return client, nil }
	cmd := syncPushCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse(append([]string{"--bundle-id", "com.example.app", "--profile-type", profileType, "--repo", remoteURL, "--output", "json"}, args...)); err != nil {
		t.Fatalf("parse: %v", err)
	}
	return cmd.Run(context.Background())
}

func TestSigningSyncPushChecksPasswordBeforeReplacingProfile(t *testing.T) {
	remoteURL, _ := newSigningSyncBareRemote(t)
	state := &lifecycleProfileState{id: "profile-old", name: "Ad Hoc", profile: "IOS_APP_ADHOC", expiration: "2100-01-01T00:00:00Z", devices: []string{"device-1"}}
	var events []string
	client := lifecycleStateAPI(t, state, []string{"device-1", "device-2"}, &events)
	t.Setenv(signingSyncPasswordEnvVar, "repository-password")
	if err := runLifecyclePush(t, client, remoteURL, "IOS_APP_ADHOC"); err != nil {
		t.Fatalf("seed push: %v", err)
	}

	t.Setenv(signingSyncPasswordEnvVar, "another-password")
	err := runLifecyclePush(t, client, remoteURL, "IOS_APP_ADHOC", "--force-for-new-devices")
	if err == nil || !strings.Contains(err.Error(), "the sync password does not open") {
		t.Fatalf("error = %v, want the password refused", err)
	}
	if got := mutationEvents(events); len(got) != 0 {
		t.Fatalf("mutations = %v, want none with a wrong password", got)
	}
}

// developmentTeamState is a development profile two developers share.
func developmentTeamState(t *testing.T, alice, bob *x509.Certificate) *lifecycleProfileState {
	t.Helper()
	items := make([]string, 0, 2)
	for id, certificate := range map[string]*x509.Certificate{"cert-alice": alice, "cert-bob": bob} {
		items = append(items, fmt.Sprintf(`{"type":"certificates","id":%q,"attributes":{"serialNumber":%q,"certificateType":"IOS_DEVELOPMENT","activated":true,"expirationDate":%q,"certificateContent":%q}}`,
			id, id, certificate.NotAfter.Format(time.RFC3339), base64.StdEncoding.EncodeToString(certificate.Raw)))
	}
	return &lifecycleProfileState{
		id: "profile-old", name: "Dev", profile: "IOS_APP_DEVELOPMENT", expiration: "2100-01-01T00:00:00Z", devices: []string{"device-1"},
		certificates: strings.Join(items, ","),
		content: func(profileID string) []byte {
			uuid := "01234567-89ab-cdef-0123-456789abcdef"
			if profileID == "profile-new" {
				uuid = "fedcba98-7654-3210-fedc-ba9876543210"
			}
			content, err := plist.Marshal(map[string]any{
				"UUID": uuid, "TeamIdentifier": []string{"TEAM123"}, "ApplicationIdentifierPrefix": []string{"TEAM123"},
				"Platform": []string{"iOS"}, "ExpirationDate": time.Now().Add(time.Hour), "ProvisionedDevices": []string{"DEVICE1"},
				"DeveloperCertificates": [][]byte{alice.Raw, bob.Raw},
				"Entitlements":          map[string]any{"application-identifier": "TEAM123.com.example.app", "get-task-allow": true},
			}, plist.XMLFormat)
			if err != nil {
				t.Fatal(err)
			}
			return mustSignedCMS(t, content, alice, testSigningRSAKey(t, 1))
		},
	}
}

func TestSigningSyncDeviceRefreshKeepsTeamCertificatesAndStoredIdentity(t *testing.T) {
	alice := mustSigningCertificate(t, testSigningRSAKey(t, 1), 1)
	bob := mustSigningCertificate(t, testSigningRSAKey(t, 2), 2)
	p12, err := normalizeSigningIdentity(&signingIdentity{PrivateKey: testSigningRSAKey(t, 1), Certificate: alice}, "identity-password")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	identityPath, identityPasswordPath := filepath.Join(dir, "alice.p12"), filepath.Join(dir, "password")
	writePrivateTestFile(t, identityPath, p12)
	writePrivateTestFile(t, identityPasswordPath, []byte("identity-password"))
	identityArgs := []string{"--identity", identityPath, "--identity-password-file", identityPasswordPath}
	t.Setenv(signingSyncPasswordEnvVar, "repository-password")

	for _, test := range []struct {
		name    string
		expired bool
		refresh func(client *asc.Client, remoteURL string) error
	}{
		{name: "without an identity", refresh: func(client *asc.Client, remoteURL string) error {
			return runLifecyclePush(t, client, remoteURL, "IOS_APP_DEVELOPMENT", "--force-for-new-devices")
		}},
		{name: "with one developer's identity", refresh: func(client *asc.Client, remoteURL string) error {
			return runLifecyclePush(t, client, remoteURL, "IOS_APP_DEVELOPMENT", append([]string{"--force-for-new-devices"}, identityArgs...)...)
		}},
		{name: "renewal with one developer's identity", expired: true, refresh: func(client *asc.Client, remoteURL string) error {
			_, stderr, err := pushSigningIdentity(t, context.Background(), client, append([]string{"--bundle-id", "com.example.app", "--repo", remoteURL, "--profile-type", "IOS_APP_DEVELOPMENT", "--create-missing=false", "--renew-expired"}, identityArgs...)...)
			if !strings.Contains(stderr, "leaving certificate cert-unknown (Carol) out") || strings.Contains(stderr, "leaving certificate cert-bob") {
				t.Errorf("stderr = %q, want only the certificate without an expiry named", stderr)
			}
			return err
		}},
		{name: "targets file without an identity", refresh: func(client *asc.Client, remoteURL string) error {
			_, err := runSigningSyncBatch(context.Background(), testSigningDeps(), client, signingSyncBatchOptions{
				RepoURL: remoteURL, Password: "repository-password", ProfileType: "IOS_APP_DEVELOPMENT", BundleIDs: []string{"com.example.app"}, ForceForNewDevices: true,
			})
			return err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			remoteURL, remotePath := newSigningSyncBareRemote(t)
			state := developmentTeamState(t, alice, bob)
			var events []string
			client := lifecycleStateAPI(t, state, []string{"device-1", "device-2"}, &events)
			if err := runLifecyclePush(t, client, remoteURL, "IOS_APP_DEVELOPMENT", identityArgs...); err != nil {
				t.Fatalf("seed push: %v", err)
			}
			if test.expired {
				state.expiration = "2000-01-01T00:00:00Z"
				state.certificates += `,{"type":"certificates","id":"cert-unknown","attributes":{"name":"Carol","certificateType":"IOS_DEVELOPMENT"}}`
			}

			if err := test.refresh(client, remoteURL); err != nil {
				t.Fatalf("refresh: %v", err)
			}
			created := uniqueSortedSigningSyncStrings(state.createdCertificates)
			if want := []string{"cert-alice", "cert-bob"}; !reflect.DeepEqual(created, want) {
				t.Fatalf("new profile certificates = %v, want %v", created, want)
			}
			checkout := filepath.Join(t.TempDir(), "checkout")
			runGitCommand(t, filepath.Dir(checkout), "clone", remotePath, checkout)
			store := &signingpkg.GitStore{LocalDir: checkout}
			files, err := store.ListEncryptedFiles()
			if err != nil {
				t.Fatal(err)
			}
			pulled, err := decryptAndValidateSigningFiles(testSigningDeps(), store, files, "repository-password")
			if err != nil {
				t.Fatalf("pull rejects the refreshed repository: %v", err)
			}
			bound := false
			for _, file := range pulled {
				bound = bound || file.Metadata.Kind == "identity-context" && file.Metadata.ProfileResourceID == "profile-new" &&
					file.Metadata.CertificateSHA256 == signingCertificateSHA256(alice)
			}
			if !bound {
				t.Fatal("the stored identity is not bound to the new profile")
			}
		})
	}
}

// A replacement can stop after the old profile is gone. The next run has to
// leave App Store Connect and the repository as an uninterrupted one would.
func TestSigningSyncPushFinishesAnInterruptedReplacement(t *testing.T) {
	alice := mustSigningCertificate(t, testSigningRSAKey(t, 1), 1)
	bob := mustSigningCertificate(t, testSigningRSAKey(t, 2), 2)
	p12, err := normalizeSigningIdentity(&signingIdentity{PrivateKey: testSigningRSAKey(t, 1), Certificate: alice}, "identity-password")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	identityPath, identityPasswordPath := filepath.Join(dir, "alice.p12"), filepath.Join(dir, "password")
	writePrivateTestFile(t, identityPath, p12)
	writePrivateTestFile(t, identityPasswordPath, []byte("identity-password"))
	t.Setenv(signingSyncPasswordEnvVar, "repository-password")

	batch := func(client *asc.Client, remoteURL string, force bool) error {
		_, err := runSigningSyncBatch(context.Background(), testSigningDeps(), client, signingSyncBatchOptions{
			RepoURL: remoteURL, Password: "repository-password", ProfileType: "IOS_APP_DEVELOPMENT", BundleIDs: []string{"com.example.app"}, ForceForNewDevices: force,
		})
		return err
	}
	single := func(client *asc.Client, remoteURL string, force bool) error {
		if force {
			return runLifecyclePush(t, client, remoteURL, "IOS_APP_DEVELOPMENT", "--force-for-new-devices")
		}
		return runLifecyclePush(t, client, remoteURL, "IOS_APP_DEVELOPMENT", "--identity", identityPath, "--identity-password-file", identityPasswordPath)
	}
	for _, test := range []struct {
		name       string
		push       func(client *asc.Client, remoteURL string, force bool) error
		loseAnswer bool
		failDelete bool
		wantBound  bool
	}{
		{name: "deletion failed, old profile still there", push: single, failDelete: true, wantBound: true},
		{name: "create failed", push: single, wantBound: true},
		{name: "create answer lost", push: single, loseAnswer: true, wantBound: true},
		{name: "targets file, create failed", push: batch},
		{name: "targets file, create answer lost", push: batch, loseAnswer: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			remoteURL, remotePath := newSigningSyncBareRemote(t)
			state := developmentTeamState(t, alice, bob)
			state.id = "PROFILEOLD"
			var events []string
			client := lifecycleStateAPI(t, state, []string{"device-1", "device-2"}, &events)
			if err := test.push(client, remoteURL, false); err != nil {
				t.Fatalf("seed push: %v", err)
			}
			state.failCreate, state.loseAnswer, state.failDelete = !test.failDelete, test.loseAnswer, test.failDelete
			if err := test.push(client, remoteURL, true); err == nil || !strings.Contains(err.Error(), "temporary profile profile-copy") {
				t.Fatalf("interrupted push error = %v, want the copy named", err)
			}
			if err := test.push(client, remoteURL, true); err != nil {
				t.Fatalf("second push: %v", err)
			}
			if state.id != "profile-new" || state.name != "Dev" || state.standbyName != "" {
				t.Fatalf("App Store Connect has %q named %q and copy %q, want only profile-new named Dev", state.id, state.name, state.standbyName)
			}
			checkout := filepath.Join(t.TempDir(), "checkout")
			runGitCommand(t, filepath.Dir(checkout), "clone", remotePath, checkout)
			store := &signingpkg.GitStore{LocalDir: checkout}
			files, err := store.ListEncryptedFiles()
			if err != nil {
				t.Fatal(err)
			}
			pulled, err := decryptAndValidateSigningFiles(testSigningDeps(), store, files, "repository-password")
			if err != nil {
				t.Fatalf("pull rejects the repository: %v", err)
			}
			var profiles []string
			bound := false
			for _, file := range pulled {
				if file.Metadata.Kind == signingProfileArtifactKind {
					profiles = append(profiles, file.Metadata.ProfileResourceID)
				}
				bound = bound || file.Metadata.Kind == "identity-context" && file.Metadata.ProfileResourceID == "profile-new"
			}
			if !reflect.DeepEqual(profiles, []string{"profile-new"}) || bound != test.wantBound {
				t.Fatalf("stored profiles = %v, identity bound = %t, want only profile-new and %t", profiles, bound, test.wantBound)
			}
		})
	}
}

func TestFetchSigningPushRepositoryMatchesImportedProfilesExactly(t *testing.T) {
	mac := map[string]map[string]any{"uuid-1": {
		"Platform": []string{"OSX"}, "Entitlements": map[string]any{"com.apple.application-identifier": "TEAM123.com.example.app", "get-task-allow": true},
	}}
	for _, test := range []struct {
		name        string
		imported    map[string]map[string]any // changed content by UUID
		contextType string
		want        string
	}{
		{name: "mac profile with an identity context", imported: mac, contextType: "MAC_APP_DEVELOPMENT", want: "uuid-1"},
		{name: "mac profile with an identity context of another type", imported: mac, contextType: "MAC_CATALYST_APP_DEVELOPMENT"},
		{name: "mac profile of an unknown type", imported: mac},
		{name: "same profile", imported: map[string]map[string]any{"uuid-1": {}}, want: "uuid-1"},
		{name: "another type", imported: map[string]map[string]any{"uuid-1": {"Entitlements": map[string]any{"application-identifier": "TEAM123.com.example.app"}}}},
		{name: "another team", imported: map[string]map[string]any{"uuid-1": {"TeamIdentifier": []string{"OTHER"}}}},
		{name: "longer bundle ID", imported: map[string]map[string]any{"uuid-1": {"Entitlements": map[string]any{"application-identifier": "TEAM123.other.com.example.app", "get-task-allow": true}}}},
		{name: "two profiles", imported: map[string]map[string]any{"uuid-1": {}, "uuid-2": {}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			remoteURL, _ := newSigningSyncBareRemote(t)
			seed := &signingpkg.GitStore{RepoURL: remoteURL, LocalDir: filepath.Join(t.TempDir(), "seed"), Branch: "main"}
			if err := seed.Clone(context.Background(), true); err != nil {
				t.Fatal(err)
			}
			certificate := mustSigningCertificate(t, testSigningRSAKey(t, 1), 1)
			for uuid, changed := range test.imported {
				imported := map[string]any{
					"UUID": uuid, "Name": "Dev", "ApplicationIdentifierPrefix": []string{"TEAM123"}, "TeamIdentifier": []string{"TEAM123"},
					"Platform": []string{"iOS"}, "ProvisionedDevices": []string{"DEVICE1"},
					"Entitlements": map[string]any{"application-identifier": "TEAM123.com.example.app", "get-task-allow": true},
				}
				maps.Copy(imported, changed)
				content, err := plist.Marshal(imported, plist.XMLFormat)
				if err != nil {
					t.Fatal(err)
				}
				path, signed := "profiles/development/"+uuid+".mobileprovision", mustSignedCMS(t, content, certificate, testSigningRSAKey(t, 1))
				if err := seed.WriteEncryptedFile(path, signed, "password"); err != nil {
					t.Fatal(err)
				}
				if test.contextType != "" {
					digest := sha256.Sum256(signed)
					if err := seed.WriteEncryptedFileWithMetadata("identity-contexts/"+uuid+".json", []byte("{}"), "password", signingpkg.EncryptedFileMetadata{
						Kind: "identity-context", ProfileType: test.contextType, ProfileUUID: uuid, ProfilePath: path, ProfileSHA256: strings.ToUpper(hex.EncodeToString(digest[:])),
					}); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := seed.CommitAndPush(context.Background(), "imported profiles"); err != nil {
				t.Fatal(err)
			}
			store := &signingpkg.GitStore{RepoURL: remoteURL, LocalDir: filepath.Join(t.TempDir(), "push"), Branch: "main"}
			stored, err := fetchSigningPushRepository(context.Background(), signingSyncGitTransport{repoURL: remoteURL, branch: "main", stderr: io.Discard}, store, "password")
			if err != nil {
				t.Fatal(err)
			}
			profileType := "IOS_APP_DEVELOPMENT"
			if test.contextType != "" {
				profileType = "MAC_APP_DEVELOPMENT"
			}
			replaced := stored.withImportedUUIDs(profileCreatePlan{
				Replaced:            []asc.Resource[asc.ProfileAttributes]{{ID: "OLD1", Attributes: asc.ProfileAttributes{Name: "Dev"}}},
				ProfileCertificates: []asc.Resource[asc.CertificateAttributes]{{Attributes: asc.CertificateAttributes{CertificateContent: base64.StdEncoding.EncodeToString(certificate.Raw)}}},
			}, "com.example.app", profileType)
			if got := replaced[0].Attributes.UUID; got != test.want {
				t.Fatalf("UUID = %q, want %q", got, test.want)
			}
		})
	}
}

func TestSigningSyncPushKeepsAnImportedProfileWithTheSameName(t *testing.T) {
	t.Setenv(signingSyncPasswordEnvVar, "repository-password")
	alice := mustSigningCertificate(t, testSigningRSAKey(t, 1), 1)
	for _, test := range []struct {
		name, bundleID string
		platform       string
		args           []string
		want           string
	}{
		{name: "another bundle ID", bundleID: "com.example.old", platform: "iOS", want: "stores a profile of com.example.old"},
		{name: "another bundle ID and a new profile", bundleID: "com.example.old", platform: "iOS", args: []string{"--force-for-new-devices"}, want: "stores a profile of com.example.old"},
		{name: "another type", bundleID: "com.example.app", platform: "tvOS", want: "stores a TVOS_APP_DEVELOPMENT profile"},
		{name: "another platform of an unknown type", bundleID: "com.example.app", platform: "OSX", want: "stores a Mac profile"},
		{name: "bundle ID in another case", bundleID: "com.example.App", platform: "iOS", want: "stores a profile of com.example.App"},
		{name: "same scope", bundleID: "com.example.app", platform: "iOS"},
		{name: "same bundle ID on several platforms", bundleID: "com.example.app", platform: "iOS OSX"},
	} {
		t.Run(test.name, func(t *testing.T) {
			content, err := plist.Marshal(map[string]any{
				"UUID": "11111111-1111-4111-8111-111111111111", "Name": "Dev", "ApplicationIdentifierPrefix": []string{"TEAM123"}, "TeamIdentifier": []string{"TEAM123"},
				"Platform": strings.Fields(test.platform), "ProvisionedDevices": []string{"DEVICE1"},
				"Entitlements": map[string]any{"application-identifier": "TEAM123." + test.bundleID, "get-task-allow": true},
			}, plist.XMLFormat)
			if err != nil {
				t.Fatal(err)
			}
			remoteURL, remotePath := newSigningSyncBareRemote(t)
			seed := &signingpkg.GitStore{RepoURL: remoteURL, LocalDir: filepath.Join(t.TempDir(), "seed"), Branch: "main"}
			if err := seed.Clone(context.Background(), true); err != nil {
				t.Fatal(err)
			}
			if err := seed.WriteEncryptedFile("profiles/development/Dev.mobileprovision", mustSignedCMS(t, content, alice, testSigningRSAKey(t, 1)), "repository-password"); err != nil {
				t.Fatal(err)
			}
			if err := seed.CommitAndPush(context.Background(), "imported profile"); err != nil {
				t.Fatal(err)
			}
			head := gitOutput(t, remotePath, "rev-parse", "main")
			state := developmentTeamState(t, alice, alice)
			var events []string
			err = runLifecyclePush(t, lifecycleStateAPI(t, state, []string{"device-1", "device-2"}, &events), remoteURL, "IOS_APP_DEVELOPMENT", test.args...)
			if test.want == "" {
				if err != nil {
					t.Fatalf("push of the same profile: %v", err)
				}
				if after := gitOutput(t, remotePath, "rev-parse", "main"); after == head {
					t.Fatal("the push of the same profile published nothing")
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
			if after := gitOutput(t, remotePath, "rev-parse", "main"); after != head || state.id != "profile-old" {
				t.Fatalf("remote head = %s and profile = %s, want both unchanged", after, state.id)
			}
		})
	}
}

func TestSigningSyncPushChecksTheLegacyMacPathBeforeCreatingACertificate(t *testing.T) {
	t.Setenv(signingSyncPasswordEnvVar, "repository-password")
	key := testSigningRSAKey(t, 1)
	content, err := plist.Marshal(map[string]any{
		"UUID": "11111111-1111-4111-8111-111111111111", "Name": "Store", "ApplicationIdentifierPrefix": []string{"TEAM123"}, "TeamIdentifier": []string{"TEAM123"},
		"Platform": []string{"OSX"}, "Entitlements": map[string]any{"com.apple.application-identifier": "TEAM123.com.example.old"},
	}, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	remoteURL, _ := newSigningSyncBareRemote(t)
	seed := &signingpkg.GitStore{RepoURL: remoteURL, LocalDir: filepath.Join(t.TempDir(), "seed"), Branch: "main"}
	if err := seed.Clone(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("profiles", profileDirectoryName("MAC_APP_STORE"), "Store.mobileprovision")
	if err := seed.WriteEncryptedFile(path, mustSignedCMS(t, content, mustSigningCertificate(t, key, 1), key), "repository-password"); err != nil {
		t.Fatal(err)
	}
	if err := seed.CommitAndPush(context.Background(), "imported profile"); err != nil {
		t.Fatal(err)
	}
	identityPassword := filepath.Join(t.TempDir(), "password")
	writePrivateTestFile(t, identityPassword, []byte("identity-password"))

	var events []string
	state := &lifecycleProfileState{id: "profile-old", name: "Store", profile: "MAC_APP_STORE", expiration: "2000-01-01T00:00:00Z", noCertificates: true}
	err = runLifecyclePush(t, lifecycleStateAPI(t, state, nil, &events), remoteURL, "MAC_APP_STORE",
		"--renew-expired", "--create-missing", "--create-missing-certificate", "--identity-password-file", identityPassword)
	if got := mutationEvents(events); err == nil || !strings.Contains(err.Error(), "stores a profile of com.example.old") || len(got) != 0 {
		t.Fatalf("mutations = %v, error = %v, want a refusal before any", got, err)
	}
}

func TestSigningSyncDeviceRefreshRefusesToOrphanStoredIdentity(t *testing.T) {
	alice := mustSigningCertificate(t, testSigningRSAKey(t, 1), 1)
	bob := mustSigningCertificate(t, testSigningRSAKey(t, 2), 2)
	p12, err := normalizeSigningIdentity(&signingIdentity{PrivateKey: testSigningRSAKey(t, 1), Certificate: alice}, "identity-password")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	identityPath, identityPasswordPath := filepath.Join(dir, "alice.p12"), filepath.Join(dir, "password")
	writePrivateTestFile(t, identityPath, p12)
	writePrivateTestFile(t, identityPasswordPath, []byte("identity-password"))
	t.Setenv(signingSyncPasswordEnvVar, "repository-password")
	remoteURL, _ := newSigningSyncBareRemote(t)
	state := developmentTeamState(t, alice, bob)
	var events []string
	client := lifecycleStateAPI(t, state, []string{"device-1", "device-2"}, &events)
	if err := runLifecyclePush(t, client, remoteURL, "IOS_APP_DEVELOPMENT", "--identity", identityPath, "--identity-password-file", identityPasswordPath); err != nil {
		t.Fatalf("seed push: %v", err)
	}

	state.certificates = developmentTeamState(t, bob, bob).certificates
	err = runLifecyclePush(t, client, remoteURL, "IOS_APP_DEVELOPMENT", "--force-for-new-devices")
	if err == nil || !strings.Contains(err.Error(), "does not contain its certificate") {
		t.Fatalf("error = %v, want the stored identity protected", err)
	}
	if got := mutationEvents(events); len(got) != 0 {
		t.Fatalf("mutations = %v, want none", got)
	}
}

// fillSigningRepository stores count certificates and the given further files.
func fillSigningRepository(t *testing.T, remoteURL string, count int, further ...string) {
	t.Helper()
	t.Setenv(signingSyncPasswordEnvVar, "repository-password")
	seed := &signingpkg.GitStore{RepoURL: remoteURL, LocalDir: filepath.Join(t.TempDir(), "seed"), Branch: "main"}
	t.Cleanup(func() { _ = seed.Cleanup() })
	if err := seed.Clone(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err := seed.WriteEncryptedFile("certs/distribution/0.cer", []byte("certificate"), "repository-password"); err != nil {
		t.Fatal(err)
	}
	ciphertext, err := seed.ReadEncryptedArtifact("certs/distribution/0.cer")
	if err != nil {
		t.Fatal(err)
	}
	for index := 1; index < count; index++ {
		further = append(further, fmt.Sprintf("certs/distribution/%d.cer", index))
	}
	for _, path := range further {
		if err := seed.WriteEncryptedArtifact(path, ciphertext); err != nil {
			t.Fatal(err)
		}
	}
	if err := seed.CommitAndPush(context.Background(), "fill the repository"); err != nil {
		t.Fatal(err)
	}
}

func TestSigningSyncPushDeductsTheReplacedProfileBeforeCreatingACertificate(t *testing.T) {
	remoteURL, _ := newSigningSyncBareRemote(t)
	// The push removes the old profile and adds four files.
	fillSigningRepository(t, remoteURL, maxEncryptedSigningFiles-4, signingSyncBatchProfilePath("com.example.app", "IOS_APP_STORE", "profile-old"))
	identityPassword := filepath.Join(t.TempDir(), "password")
	writePrivateTestFile(t, identityPassword, []byte("identity-password"))

	var events []string
	state := &lifecycleProfileState{id: "profile-old", name: "Store", profile: "IOS_APP_STORE", expiration: "2000-01-01T00:00:00Z", noCertificates: true}
	err := runLifecyclePush(t, lifecycleStateAPI(t, state, nil, &events), remoteURL, "IOS_APP_STORE",
		"--renew-expired", "--create-missing", "--create-missing-certificate", "--identity-password-file", identityPassword)
	if got := mutationEvents(events); len(got) == 0 || got[0] != "POST /v1/certificates" {
		t.Fatalf("mutations = %v, error = %v, want the certificate requested", got, err)
	}
}

func TestSigningSyncPushRefusesMoreFilesThanPullAccepts(t *testing.T) {
	remoteURL, _ := newSigningSyncBareRemote(t)
	fillSigningRepository(t, remoteURL, maxEncryptedSigningFiles)

	for _, test := range []struct {
		name  string
		state *lifecycleProfileState
		args  []string
	}{
		{name: "existing profile", state: &lifecycleProfileState{id: "profile-old", name: "Store", profile: "IOS_APP_STORE", expiration: "2100-01-01T00:00:00Z"}},
		{name: "new profile", state: &lifecycleProfileState{profile: "IOS_APP_STORE"}, args: []string{"--create-missing"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var events []string
			err := runLifecyclePush(t, lifecycleStateAPI(t, test.state, nil, &events), remoteURL, "IOS_APP_STORE", test.args...)
			if err == nil || !strings.Contains(err.Error(), "258 files") {
				t.Fatalf("error = %v, want the file limit", err)
			}
			if got := mutationEvents(events); len(got) != 0 {
				t.Fatalf("mutations = %v, want none", got)
			}
		})
	}
}
