package signing

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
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
		refresh func(client *asc.Client, remoteURL string) error
	}{
		{name: "without an identity", refresh: func(client *asc.Client, remoteURL string) error {
			return runLifecyclePush(t, client, remoteURL, "IOS_APP_DEVELOPMENT", "--force-for-new-devices")
		}},
		{name: "with one developer's identity", refresh: func(client *asc.Client, remoteURL string) error {
			return runLifecyclePush(t, client, remoteURL, "IOS_APP_DEVELOPMENT", append([]string{"--force-for-new-devices"}, identityArgs...)...)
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

func TestRunSigningSyncBatchCountsEveryTargetBeforeCreating(t *testing.T) {
	for _, test := range []struct {
		name              string
		stored            int
		further           []string
		createCertificate bool
		otherCertificates string
	}{
		// One certificate and two profiles.
		{name: "existing certificate", stored: maxEncryptedSigningFiles - 2},
		// Certificate, private key, two profiles, and two identity contexts.
		{name: "new certificate", stored: maxEncryptedSigningFiles - 5, createCertificate: true},
		// The stored profile has the earlier certificate, so it is not reused.
		{
			name: "new certificate and a stored profile", stored: maxEncryptedSigningFiles - 6, createCertificate: true,
			further: []string{signingSyncBatchProfilePath("com.example.other", "IOS_APP_STORE", "profile-earlier")},
		},
		// Two profiles that use one certificate each.
		{
			name: "existing profile with another certificate", stored: maxEncryptedSigningFiles - 3,
			otherCertificates: fmt.Sprintf(`{"type":"certificates","id":"cert-2","attributes":{"serialNumber":"serial-2","certificateType":"IOS_DISTRIBUTION","expirationDate":"2100-01-01T00:00:00Z","certificateContent":%q}}`, base64.StdEncoding.EncodeToString([]byte("another-certificate"))),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			remoteURL, _ := newSigningSyncBareRemote(t)
			fillSigningRepository(t, remoteURL, test.stored, test.further...)
			options := signingSyncBatchOptions{
				RepoURL: remoteURL, Password: "repository-password", ProfileType: "IOS_APP_STORE", CreateMissing: true,
				BundleIDs: []string{"com.example.app", "com.example.other"}, CreateMissingCertificate: test.createCertificate,
			}
			if test.createCertificate {
				options.IdentityPassword = []byte("identity-password")
			}
			var events []string
			state := &lifecycleProfileState{profile: "IOS_APP_STORE", otherBundle: "com.example.other", noCertificates: test.createCertificate, otherProfileCurrent: test.otherCertificates != "", otherCertificates: test.otherCertificates}
			_, err := runSigningSyncBatch(context.Background(), testSigningDeps(), lifecycleStateAPI(t, state, nil, &events), options)
			if err == nil || !strings.Contains(err.Error(), "257 files") {
				t.Errorf("error = %v, want the file limit for both targets", err)
			}
			if got := mutationEvents(events); len(got) != 0 {
				t.Errorf("mutations = %v, want none", got)
			}
		})
	}
}
