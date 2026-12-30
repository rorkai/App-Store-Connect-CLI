package signing

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	signingpkg "github.com/rudrankriyam/App-Store-Connect-CLI/internal/signing"
)

// seedExpiredSigningProfile stores a profile of com.example.expired that ends
// in an hour and one of com.example.valid that ends later, each with its own
// identity. With alone, the second profile also ends in an hour and has no
// identity. With undated, the first profile has no expiration date. It returns
// the identity paths.
func seedExpiredSigningProfile(t *testing.T, remoteURL string, alone, undated bool) (string, string) {
	t.Helper()
	store := &signingpkg.GitStore{RepoURL: remoteURL, LocalDir: filepath.Join(t.TempDir(), "seed"), Branch: "main"}
	t.Cleanup(func() { _ = store.Cleanup() })
	if err := store.Clone(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	seed := func(serial int64, bundleID, name string, expiration time.Time) string {
		key := mustECKey(t)
		certificate := mustSigningCertificate(t, key, serial)
		identity := &signingIdentity{PrivateKey: key, Certificate: certificate, CertificateSHA256: certificateSHA256(certificate)}
		artifacts, err := prepareSigningIdentityArtifacts(identity, "repository-password", bundleID, "IOS_APP_ADHOC")
		if err != nil {
			t.Fatal(err)
		}
		payload := bytes.Replace(mustProfilePlist(t, certificate, "TEAM123", "TEAM123."+bundleID, expiration), []byte("profile-1"), []byte("01234567-89ab-cdef-0123-456789abcdef"), 1)
		if undated && name == "expired" {
			payload = bytes.Replace(payload, []byte("<key>ExpirationDate</key>"), []byte("<key>Other</key>"), 1)
		}
		content := mustSignedCMS(t, payload, certificate, key)
		profilePath := filepath.Join("profiles", "adhoc", name+".mobileprovision")
		profile := &asc.ProfileResponse{Data: asc.Resource[asc.ProfileAttributes]{ID: name, Attributes: asc.ProfileAttributes{Name: name}}}
		if err := bindSigningIdentityProfile(artifacts, profile, profilePath, content); err != nil {
			t.Fatal(err)
		}
		if err := store.WriteEncryptedFile(filepath.Join("certs", "distribution", name+".cer"), certificate.Raw, "repository-password"); err != nil {
			t.Fatal(err)
		}
		if err := store.WriteEncryptedFile(profilePath, content, "repository-password"); err != nil {
			t.Fatal(err)
		}
		if err := writeOrReuseSigningIdentityArtifacts(store, artifacts, "repository-password"); err != nil {
			t.Fatal(err)
		}
		return filepath.ToSlash(artifacts.IdentityPath)
	}
	expired := seed(701, "com.example.expired", "expired", time.Now().Add(time.Hour))
	valid := ""
	if alone {
		key := mustECKey(t)
		certificate := mustSigningCertificate(t, key, 703)
		content := mustSignedProfile(t, certificate, key, "TEAM123", "TEAM123.com.example.other", time.Now().Add(time.Hour))
		if err := store.WriteEncryptedFile("profiles/adhoc/expired-without-identity.mobileprovision", content, "repository-password"); err != nil {
			t.Fatal(err)
		}
	} else {
		valid = seed(702, "com.example.valid", "valid", time.Now().Add(20*time.Hour))
	}
	if err := store.CommitAndPush(context.Background(), "seed signing assets"); err != nil {
		t.Fatal(err)
	}
	return expired, valid
}

func TestSigningSyncExpiredProfileAffectsOnlyItself(t *testing.T) {
	const expiredProfile = "profiles/adhoc/expired.mobileprovision"
	const reason = "the IOS_APP_ADHOC profile of com.example.expired expired at "
	currentPassword, nextPassword := filepath.Join(t.TempDir(), "current"), filepath.Join(t.TempDir(), "next")
	writePrivateTestFile(t, currentPassword, []byte("repository-password"))
	writePrivateTestFile(t, nextPassword, []byte("next-password"))
	selected := []string{"--profile-type", "IOS_APP_ADHOC", "--bundle-id"}

	for _, test := range []struct {
		name    string
		command func(*shared.Deps) *ffcli.Command
		args    []string
		alone   bool
		undated bool
		wantErr string
	}{
		{name: "pull", command: syncPullCommand},
		{name: "pull another bundle", command: syncPullCommand, args: append(slices.Clone(selected), "com.example.valid")},
		{name: "pull the expired bundle", command: syncPullCommand, args: append(slices.Clone(selected), "com.example.expired"), wantErr: "no active IOS_APP_ADHOC profile found"},
		{name: "pull with only expired profiles", command: syncPullCommand, alone: true, wantErr: "no usable profile or signing identity is left"},
		{
			name: "pull another bundle next to a profile without an expiration date", command: syncPullCommand, undated: true,
			args: append(slices.Clone(selected), "com.example.valid"), wantErr: "profiles/adhoc/expired.mobileprovision has no expiration date",
		},
		{name: "rotate-password", command: syncRotatePasswordCommand, args: []string{"--new-password-file", nextPassword, "--confirm"}},
		{name: "import", command: syncImportCommand, args: []string{"--source", newOpenSSLImportFixture(t, 1).dir, "--source-password", importSourcePassword, "--confirm"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			remoteURL, _ := newSigningSyncBareRemote(t)
			expiredIdentity, validIdentity := seedExpiredSigningProfile(t, remoteURL, test.alone, test.undated)
			d, stdout, stderr := newSigningTestDeps()
			d.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
			cmd := test.command(d)
			cmd.FlagSet.SetOutput(io.Discard)
			args := append([]string{"--repo", remoteURL, "--password-file", currentPassword, "--output", "json"}, test.args...)
			isPull := strings.HasPrefix(test.name, "pull")
			if isPull {
				args = append(args, "--output-dir", filepath.Join(t.TempDir(), "signing"))
			}
			if err := cmd.Parse(args); err != nil {
				t.Fatal(err)
			}
			err := cmd.Run(context.Background())
			if test.undated {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) || strings.Contains(stderr.String(), "skipping") {
					t.Fatalf("error = %v, want %q and nothing skipped", err, test.wantErr)
				}
				return
			}
			if !strings.Contains(stderr.String(), expiredProfile) || !strings.Contains(stderr.String(), reason) {
				t.Errorf("stderr = %q, want the expired profile named", stderr)
			}
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("error = %v, want %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !isPull {
				return
			}
			var result SyncResult
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Skipped) != 1 || result.Skipped[0].Path != expiredProfile {
				t.Errorf("skipped = %v, want the expired profile", result.Skipped)
			}
			if slices.Contains(result.Files, expiredProfile) || !slices.Equal(result.SensitiveFiles, []string{validIdentity}) {
				t.Errorf("files = %v, want the identity %s without %s", result.Files, validIdentity, expiredIdentity)
			}
		})
	}
}
