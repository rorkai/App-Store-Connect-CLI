package signing

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"
	"go.mozilla.org/pkcs7"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	signingpkg "github.com/rudrankriyam/App-Store-Connect-CLI/internal/signing"
)

// signingCheckProfile returns an ad hoc profile that ends in 20 hours.
func signingCheckProfile(t *testing.T, certificate *x509.Certificate, key any, bundleID, uuid string, managed bool) []byte {
	t.Helper()
	payload := bytes.Replace(mustProfilePlist(t, certificate, "TEAM123", "TEAM123."+bundleID, time.Now().Add(20*time.Hour)), []byte("profile-1"), []byte(uuid), 1)
	if managed {
		payload = bytes.Replace(payload, []byte("<key>UUID</key>"), []byte("<key>IsXcodeManaged</key><true/><key>UUID</key>"), 1)
	}
	return mustSignedCMS(t, payload, certificate, key)
}

// trustSigningCheckProfiles accepts the self-signed profiles of a test.
func trustSigningCheckProfiles(t *testing.T) {
	t.Helper()
	previous := signingRunProfileTrustFn
	signingRunProfileTrustFn = func(*pkcs7.PKCS7, *x509.CertPool, time.Time) error { return nil }
	t.Cleanup(func() { signingRunProfileTrustFn = previous })
}

func signingCheckProfileJSON(id, uuid, state string) string {
	return fmt.Sprintf(`{"type":"profiles","id":%q,"attributes":{"name":%q,"uuid":%q,"profileType":"IOS_APP_ADHOC","profileState":%q}}`, id, id, uuid, state)
}

func signingCheckCertificateJSON(id string, certificate *x509.Certificate) string {
	return fmt.Sprintf(`{"type":"certificates","id":%q,"attributes":{"certificateType":"DISTRIBUTION","certificateContent":%q}}`, id, base64.StdEncoding.EncodeToString(certificate.Raw))
}

// runSigningCheck runs command against lists of profiles and certificates. A
// request other than reading one of them fails the test.
func runSigningCheck(t *testing.T, command func(*shared.Deps) *ffcli.Command, profiles, certificates string, args ...string) (asc.SigningCheckResult, []string, error) {
	t.Helper()
	d, stdout, _ := newSigningTestDeps()
	var requests []string
	d.Client = func() (*asc.Client, error) {
		return newSigningFetchTestClient(t, func(req *http.Request) *http.Response {
			requests = append(requests, req.Method+" "+req.URL.Path)
			switch req.Method + " " + req.URL.Path {
			case "GET /v1/profiles":
				return signingFetchJSONResponse(http.StatusOK, `{"data":[`+profiles+`]}`)
			case "GET /v1/certificates":
				return signingFetchJSONResponse(http.StatusOK, `{"data":[`+certificates+`]}`)
			}
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return signingFetchJSONResponse(http.StatusNotFound, `{"errors":[]}`)
		}), nil
	}
	cmd := command(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse(append(args, "--output", "json")); err != nil {
		t.Fatal(err)
	}
	err := cmd.Run(context.Background())
	var result asc.SigningCheckResult
	if stdout.Len() > 0 {
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("decode %s: %v", stdout, err)
		}
	}
	return result, requests, err
}

func TestSigningCheckFiles(t *testing.T) {
	trustSigningCheckProfiles(t)
	key, otherKey := mustECKey(t), mustECKey(t)
	certificate, other := mustSigningCertificate(t, key, 801), mustSigningCertificate(t, otherKey, 802)
	dir := t.TempDir()
	password, identity := filepath.Join(dir, "password"), filepath.Join(dir, "App.p12")
	writePrivateTestFile(t, password, []byte("p12-secret\n"))
	encoded, err := shared.EncodePKCS12Identity(shared.PKCS12EncodingModern, key, certificate, "p12-secret")
	if err != nil {
		t.Fatal(err)
	}
	writePrivateTestFile(t, identity, encoded)
	profile, mismatch, managed := filepath.Join(dir, "App.mobileprovision"), filepath.Join(dir, "Other.mobileprovision"), filepath.Join(dir, "Managed.mobileprovision")
	writePrivateTestFile(t, profile, signingCheckProfile(t, certificate, key, "com.example.app", "uuid-1", false))
	writePrivateTestFile(t, mismatch, signingCheckProfile(t, other, otherKey, "com.example.app", "uuid-1", false))
	writePrivateTestFile(t, managed, signingCheckProfile(t, certificate, key, "com.example.app", "uuid-1", true))

	expired := filepath.Join(dir, "Expired.mobileprovision")
	writePrivateTestFile(t, expired, mustSignedProfile(t, certificate, key, "TEAM123", "TEAM123.com.example.app", time.Now().Add(-time.Hour)))

	foreign := signingCheckCertificateJSON("cert-foreign", signingCheckCertificateOfTeam(t, otherKey, "OTHER"))
	active, listed := signingCheckProfileJSON("profile-1", "UUID-1", "ACTIVE"), signingCheckCertificateJSON("cert-1", certificate)
	otherListed := signingCheckCertificateJSON("cert-2", other)
	fetch := "asc signing fetch --bundle-id com.example.app --profile-type IOS_APP_ADHOC --create-missing --all-devices --output ./signing-new"
	download := "asc profiles download --id PROFILE_ID --output ./signing-new.mobileprovision"
	both := []string{"GET /v1/profiles", "GET /v1/certificates"}

	for _, test := range []struct {
		name                   string
		profiles, certificates string
		args                   []string
		want                   []string // kind, state, appleState
		requests               []string
		fix                    string
		wantErr                string
	}{
		{name: "working files", profiles: active, certificates: listed, want: []string{"identity ok active", "profile ok active"}, requests: both},
		{
			name: "deactivated certificate still signs", profiles: active, certificates: strings.Replace(listed, `"attributes":{`, `"attributes":{"activated":false,`, 1),
			want: []string{"identity ok inactive", "profile ok active"}, requests: both,
		},
		{name: "a found profile alone needs one request", profiles: active, args: []string{"--provisioning-profile", profile}, want: []string{"profile ok active"}, requests: both[:1]},
		{
			name: "invalid profile", profiles: signingCheckProfileJSON("profile-1", "uuid-1", "INVALID"), certificates: listed,
			want: []string{"identity ok active", "profile invalid invalid"}, requests: both, fix: download, wantErr: "1 of 2 signing file(s) need attention",
		},
		{
			name: "revoked certificate and deleted profile", profiles: signingCheckProfileJSON("App", "uuid-2", "ACTIVE"), certificates: otherListed,
			want: []string{"identity not-found not-found", "profile not-found not-found"}, requests: both, wantErr: "2 of 2 signing file(s) need attention",
		},
		{
			name: "certificate not in the profile", profiles: active, certificates: listed + "," + otherListed,
			args: []string{"--identity", identity, "--identity-password-file", password, "--provisioning-profile", mismatch},
			want: []string{"identity ok active", "profile certificate-mismatch active"}, requests: both,
			fix: download, wantErr: "1 of 2",
		},
		{
			name: "expired and another bundle ID", args: []string{"--provisioning-profile", expired, "--bundle-id", "com.example.widget", "--offline"},
			want: []string{"profile expired not-checked"}, fix: strings.Replace(fetch, "com.example.app", "com.example.widget", 1), wantErr: "1 of 1",
		},
		{
			name: "certificate listed without its content", profiles: active, certificates: `{"type":"certificates","id":"cert-1","attributes":{"certificateType":"DISTRIBUTION"}}`,
			want: []string{"identity ok not-checked", "profile ok active"}, requests: both,
		},
		{
			name: "another bundle ID", profiles: active, args: []string{"--provisioning-profile", profile, "--bundle-id", "com.example.widget"},
			want: []string{"profile bundle-id-mismatch active"}, requests: both[:1], fix: strings.Replace(fetch, "com.example.app", "com.example.widget", 1), wantErr: "1 of 1",
		},
		{
			name: "too little time left", profiles: active, args: []string{"--provisioning-profile", profile, "--minimum-validity-days", "30"},
			want: []string{"profile expiring active"}, requests: both[:1], fix: "asc certificates list --paginate", wantErr: "1 of 1",
		},
		{name: "offline", args: []string{"--provisioning-profile", profile, "--offline"}, want: []string{"profile ok not-checked"}},
		{name: "profile managed by Xcode", certificates: listed, args: []string{"--provisioning-profile", managed}, want: []string{"profile ok not-checked"}, requests: both},
		{name: "key of another team", certificates: foreign, requests: both, wantErr: "the signing files belong to team TEAM123, but the API key belongs to team OTHER"},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := test.args
			if args == nil {
				args = []string{"--identity", identity, "--identity-password-file", password, "--provisioning-profile", profile}
			}
			result, requests, err := runSigningCheck(t, newSigningCheckCommand, test.profiles, test.certificates, args...)
			if test.wantErr == "" && err != nil || test.wantErr != "" && (err == nil || !strings.Contains(err.Error(), test.wantErr)) {
				t.Fatalf("error = %v, want %q", err, test.wantErr)
			}
			var got []string
			fix := ""
			for _, target := range result.Targets {
				got = append(got, target.Kind+" "+target.State+" "+target.AppleState)
				if commands := strings.Join(target.FixCommands, "\n"); strings.Contains(commands, "profiles create") && !strings.Contains(commands, "--certificate cert-1") {
					t.Fatalf("fix commands = %q, want the certificate of --identity", commands)
				}
				if target.Kind == "profile" && len(target.FixCommands) > 0 {
					fix = target.FixCommands[len(target.FixCommands)-1]
				}
			}
			if !reflect.DeepEqual(got, test.want) || !reflect.DeepEqual(requests, test.requests) || fix != test.fix {
				t.Fatalf("targets = %v, requests = %v, fix = %q, want %v, %v, %q", got, requests, fix, test.want, test.requests, test.fix)
			}
			if result.OK != (err == nil) {
				t.Fatalf("ok = %t, error = %v", result.OK, err)
			}
		})
	}
}

func TestSigningCheckReportsProfileNotSignedByApple(t *testing.T) {
	key := mustECKey(t)
	profile := filepath.Join(t.TempDir(), "App.mobileprovision")
	writePrivateTestFile(t, profile, signingCheckProfile(t, mustSigningCertificate(t, key, 805), key, "com.example.app", "uuid-1", false))
	result, _, err := runSigningCheck(t, newSigningCheckCommand, signingCheckProfileJSON("profile-1", "uuid-1", "ACTIVE"), "", "--provisioning-profile", profile)
	if err == nil || len(result.Targets) != 1 || result.Targets[0].State != asc.SigningCheckUntrusted {
		t.Fatalf("result = %+v, error = %v, want an untrusted profile", result, err)
	}
}

func TestSigningCheckRejectsEmptyFingerprint(t *testing.T) {
	_, requests, err := runSigningCheck(t, newSigningCheckCommand, "", "", "--identity", "missing.p12", "--identity-sha256", ":")
	if !errors.Is(err, flag.ErrHelp) || len(requests) != 0 {
		t.Fatalf("error = %v, requests = %v, want a usage error", err, requests)
	}
}

func TestSigningCheckProfileCertificateValidity(t *testing.T) {
	key, now := mustECKey(t), time.Now()
	for _, test := range []struct {
		name                string
		notBefore, notAfter time.Time
		want                string
	}{
		{name: "long enough", notBefore: now.Add(-time.Hour), notAfter: now.AddDate(0, 0, 90), want: asc.SigningCheckOK},
		{name: "too short", notBefore: now.Add(-time.Hour), notAfter: now.AddDate(0, 0, 5), want: asc.SigningCheckExpiring},
		{name: "not valid yet", notBefore: now.Add(time.Hour), notAfter: now.AddDate(0, 0, 90), want: asc.SigningCheckExpired},
	} {
		t.Run(test.name, func(t *testing.T) {
			certificate := mustSigningCertificateWithValidity(t, key, 806, test.notBefore, test.notAfter)
			profile := &signingCheckTarget{profile: &identityMobileProvision{ExpirationDate: now.AddDate(0, 0, 90), DeveloperCertificates: [][]byte{certificate.Raw}}}
			profile.State = asc.SigningCheckOK
			check := signingCheck{now: now, store: true, minimumValidityDays: 30, certificates: []*x509.Certificate{certificate}, targets: []*signingCheckTarget{profile}}
			check.judgeFiles()
			check.judgeExpiring()
			if profile.State != test.want {
				t.Fatalf("state = %s (%v), want %s", profile.State, profile.problems, test.want)
			}
			// The same profile alone, without a store.
			profile.State, profile.problems = asc.SigningCheckOK, nil
			alone := signingCheck{now: now, minimumValidityDays: 30, targets: []*signingCheckTarget{profile}}
			alone.judgeFiles()
			alone.judgeExpiring()
			if profile.State != test.want {
				t.Fatalf("state without a store = %s (%v), want %s", profile.State, profile.problems, test.want)
			}
		})
	}
}

func TestSigningCheckMarkUnused(t *testing.T) {
	certificate := mustSigningCertificate(t, mustECKey(t), 807)
	profile := func(path, profileType, state string) *signingCheckTarget {
		embedded := [][]byte{certificate.Raw}
		if path == "new" {
			embedded = nil
		}
		return &signingCheckTarget{profile: &identityMobileProvision{DeveloperCertificates: embedded}, SigningCheckTarget: asc.SigningCheckTarget{Path: path, BundleID: "com.example.app", ProfileType: profileType, State: state}}
	}
	for _, test := range []struct {
		name, profileType string
		links             map[string]string
		wantUnused        bool
	}{
		{name: "same type", profileType: "IOS_APP_ADHOC", wantUnused: true},
		{name: "unknown Mac types", profileType: ""},
		{name: "only the old profile restores the identity", profileType: "IOS_APP_ADHOC", links: map[string]string{"old": certificateSHA256(certificate)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			old := profile("old", test.profileType, asc.SigningCheckInvalid)
			identity := &signingCheckTarget{certificate: certificate, SigningCheckTarget: asc.SigningCheckTarget{CertificateSHA256: certificateSHA256(certificate), State: asc.SigningCheckNotFound}}
			links := test.links
			if links == nil {
				links = map[string]string{}
			}
			check := signingCheck{store: true, links: links, targets: []*signingCheckTarget{old, profile("new", test.profileType, asc.SigningCheckOK), identity}}
			check.markUnused()
			if old.Unused != test.wantUnused || identity.Unused != test.wantUnused {
				t.Fatalf("old profile unused = %t, identity unused = %t, want %t", old.Unused, identity.Unused, test.wantUnused)
			}
			alone := signingCheck{store: true, links: links, targets: []*signingCheckTarget{identity}}
			if alone.markUnused(); identity.Unused {
				t.Fatal("an identity that no stored profile embeds must count")
			}
		})
	}
}

// signingCheckCertificateOfTeam issues a certificate for another team than the
// shared fixtures.
func signingCheckCertificateOfTeam(t *testing.T, key *ecdsa.PrivateKey, team string) *x509.Certificate {
	t.Helper()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(804),
		Subject:      pkix.Name{CommonName: "Apple Distribution: Other", OrganizationalUnit: []string{team}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return certificate
}

func TestSigningSyncCheckReportsStoredFilesInUse(t *testing.T) {
	trustSigningCheckProfiles(t)
	remoteURL, remotePath := newSigningSyncBareRemote(t)
	store := &signingpkg.GitStore{RepoURL: remoteURL, LocalDir: filepath.Join(t.TempDir(), "seed"), Branch: "main"}
	t.Cleanup(func() { _ = store.Cleanup() })
	if err := store.Clone(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	write := func(path string, content []byte) {
		t.Helper()
		if err := store.WriteEncryptedFile(path, content, "repository-password"); err != nil {
			t.Fatal(err)
		}
	}
	const currentUUID, previousUUID, widgetUUID = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	// link stores the binding that makes a pull restore an identity.
	link := func(certificate *x509.Certificate, key any, bundleID, path string, content []byte) {
		t.Helper()
		artifacts, err := prepareSigningIdentityArtifacts(&signingIdentity{PrivateKey: key, Certificate: certificate, CertificateSHA256: certificateSHA256(certificate)}, "repository-password", bundleID, "IOS_APP_ADHOC")
		if err != nil {
			t.Fatal(err)
		}
		if err := bindSigningIdentityProfile(artifacts, &asc.ProfileResponse{Data: asc.Resource[asc.ProfileAttributes]{ID: "profile"}}, path, content); err != nil {
			t.Fatal(err)
		}
		if err := store.WriteEncryptedFileWithMetadata(artifacts.BindingPath, artifacts.BindingData, "repository-password", artifacts.BindingMetadata); err != nil {
			t.Fatal(err)
		}
	}
	addIdentity := func(serial int64) (*x509.Certificate, any) {
		key := mustECKey(t)
		certificate := mustSigningCertificate(t, key, serial)
		artifacts, err := prepareSigningIdentityArtifacts(&signingIdentity{PrivateKey: key, Certificate: certificate, CertificateSHA256: certificateSHA256(certificate)}, "repository-password", "com.example.app", "IOS_APP_ADHOC")
		if err != nil {
			t.Fatal(err)
		}
		if err := writeOrReuseSigningIdentity(store, artifacts.IdentityPath, artifacts.IdentityData, "repository-password", artifacts.IdentityMetadata); err != nil {
			t.Fatal(err)
		}
		return certificate, key
	}
	current, currentKey := addIdentity(811)
	previous, previousKey := addIdentity(812)
	currentProfile := signingCheckProfile(t, current, currentKey, "com.example.app", currentUUID, false)
	widgetProfile := signingCheckProfile(t, current, currentKey, "com.example.widget", widgetUUID, false)
	write("profiles/adhoc/current.mobileprovision", currentProfile)
	write("profiles/adhoc/previous.mobileprovision", signingCheckProfile(t, previous, previousKey, "com.example.app", previousUUID, false))
	write("profiles/adhoc/widget.mobileprovision", widgetProfile)
	link(current, currentKey, "com.example.app", "profiles/adhoc/current.mobileprovision", currentProfile)
	link(current, currentKey, "com.example.widget", "profiles/adhoc/widget.mobileprovision", widgetProfile)
	commit := func() {
		t.Helper()
		if err := store.CommitAndPush(context.Background(), "seed signing assets"); err != nil {
			t.Fatal(err)
		}
	}
	commit()
	password := filepath.Join(t.TempDir(), "password")
	writePrivateTestFile(t, password, []byte("repository-password"))

	check := func(widgetState string) (map[string]asc.SigningCheckTarget, error) {
		profiles := strings.Join([]string{
			signingCheckProfileJSON("profile-current", currentUUID, "ACTIVE"),
			signingCheckProfileJSON("profile-previous", previousUUID, "INVALID"),
			signingCheckProfileJSON("profile-widget", widgetUUID, widgetState),
		}, ",")
		result, _, err := runSigningCheck(t, syncCheckCommand, profiles, signingCheckCertificateJSON("cert-1", current), "--repo", remoteURL, "--password-file", password)
		targets := make(map[string]asc.SigningCheckTarget)
		for _, target := range result.Targets {
			targets[target.Path] = target
		}
		return targets, err
	}

	// Pull refuses to select a profile without a public certificate file.
	targets, err := check("ACTIVE")
	if got := targets["profiles/adhoc/current.mobileprovision"].State; err == nil || got != asc.SigningCheckCertificateMissing {
		t.Fatalf("state = %q, error = %v, want %s", got, err, asc.SigningCheckCertificateMissing)
	}
	write("certs/distribution/current.cer", current.Raw)
	commit()
	targets, err = check("ACTIVE")
	if old := targets["profiles/adhoc/previous.mobileprovision"]; err == nil || old.Unused || len(old.FixCommands) != 0 {
		t.Fatalf("replaced profile without a certificate file = %+v, error = %v, want it counted because pull still reads it", old, err)
	}
	if old := targets["identities/distribution/"+certificateSHA256(previous)+".p12"]; old.State != asc.SigningCheckNotFound || len(old.FixCommands) != 0 {
		t.Fatalf("identity of the replaced profile = %+v, want no command, because a new certificate does not repair the pull", old)
	}
	write("certs/distribution/previous.cer", previous.Raw)
	commit()
	head := gitOutput(t, remotePath, "rev-parse", "main")

	targets, err = check("ACTIVE")
	if err != nil {
		t.Fatalf("a replaced profile and its revoked identity failed the check: %v", err)
	}
	if old := targets["profiles/adhoc/previous.mobileprovision"]; old.State != asc.SigningCheckInvalid || !old.Unused {
		t.Errorf("previous profile = %+v, want invalid and unused", old)
	}
	if old := targets["identities/distribution/"+certificateSHA256(previous)+".p12"]; old.State != asc.SigningCheckNotFound || !old.Unused {
		t.Errorf("previous identity = %+v, want not-found and unused", old)
	}

	targets, err = check("INVALID")
	if err == nil || !strings.Contains(err.Error(), "1 of 5 signing file(s) need attention") {
		t.Fatalf("error = %v, want the invalid widget profile counted", err)
	}
	want := []string{"asc signing sync push --bundle-id com.example.widget --profile-type IOS_APP_ADHOC --create-missing --device DEVICE_ID --identity IDENTITY_P12 --identity-password-file PASSWORD_FILE" +
		" --password-file " + shared.ShellQuotePathOr(password, "PASSWORD_FILE", runtime.GOOS) + " --repo " + shared.ShellQuoteFlagValueOr(remoteURL, "REPO")}
	if got := targets["profiles/adhoc/widget.mobileprovision"].FixCommands; !reflect.DeepEqual(got, want) {
		t.Errorf("fix = %q, want %q", got, want)
	}
	if after := gitOutput(t, remotePath, "rev-parse", "main"); after != head {
		t.Errorf("remote head = %s, want it unchanged at %s", after, head)
	}

	otherKey := mustECKey(t)
	other := signingCheckCertificateOfTeam(t, otherKey, "OTHER")
	write("certs/distribution/other.cer", other.Raw)
	write("profiles/adhoc/other.mobileprovision", mustSignedProfile(t, other, otherKey, "OTHER", "OTHER.com.example.other", time.Now().Add(20*time.Hour)))
	commit()
	targets, err = check("ACTIVE")
	if got := targets["profiles/adhoc/other.mobileprovision"]; err == nil || !strings.Contains(err.Error(), "1 of 6 ") || got.State != asc.SigningCheckOtherTeam || len(got.FixCommands) != 0 {
		t.Errorf("profile of another team = %+v, error = %v, want %s and no fix command", got, err, asc.SigningCheckOtherTeam)
	}

	strayKey := mustECKey(t)
	write("profiles/adhoc/stray.mobileprovision", signingCheckProfile(t, mustSigningCertificate(t, strayKey, 813), strayKey, "com.example.app", "44444444-4444-4444-8444-444444444444", false))
	commit()
	targets, err = check("ACTIVE")
	if got := targets["profiles/adhoc/stray.mobileprovision"]; err == nil || !strings.Contains(err.Error(), "2 of 7 ") || got.State != asc.SigningCheckCertificateMismatch || got.Unused {
		t.Errorf("replaced profile that embeds no stored certificate = %+v, error = %v, want it counted because pull still reads it", got, err)
	}
}
