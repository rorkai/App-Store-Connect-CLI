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

	foreign := signingCheckCertificateJSON("cert-foreign", signingCheckCertificateOfTeam(t, otherKey, "OTHER"))
	active, listed := signingCheckProfileJSON("profile-1", "UUID-1", "ACTIVE"), signingCheckCertificateJSON("cert-1", certificate)
	otherListed := signingCheckCertificateJSON("cert-2", other)
	fetch := "asc signing fetch --bundle-id com.example.app --profile-type IOS_APP_ADHOC --create-missing --all-devices --output ./signing-new"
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
			want: []string{"identity ok active", "profile invalid invalid"}, requests: both, fix: fetch, wantErr: "1 of 2 signing file(s) need attention",
		},
		{
			name: "revoked certificate and deleted profile", profiles: signingCheckProfileJSON("App", "uuid-2", "ACTIVE"), certificates: otherListed,
			want: []string{"identity not-found not-found", "profile not-found not-found"}, requests: both, fix: fetch, wantErr: "2 of 2 signing file(s) need attention",
		},
		{
			name: "certificate not in the profile", profiles: active, certificates: listed + "," + otherListed,
			args: []string{"--identity", identity, "--identity-password-file", password, "--provisioning-profile", mismatch},
			want: []string{"identity ok active", "profile certificate-mismatch active"}, requests: both,
			fix: "asc profiles download --id PROFILE_ID --output ./signing-new.mobileprovision", wantErr: "1 of 2",
		},
		{
			name: "another bundle ID", profiles: active, args: []string{"--provisioning-profile", profile, "--bundle-id", "com.example.widget"},
			want: []string{"profile bundle-id-mismatch active"}, requests: both[:1], fix: strings.Replace(fetch, "com.example.app", "com.example.widget", 1), wantErr: "1 of 1",
		},
		{
			name: "too little time left", profiles: active, args: []string{"--provisioning-profile", profile, "--minimum-validity-days", "30"},
			want: []string{"profile expiring active"}, requests: both[:1], fix: "asc profiles download --id PROFILE_ID --output ./signing-new.mobileprovision", wantErr: "1 of 1",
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
	write("profiles/adhoc/current.mobileprovision", signingCheckProfile(t, current, currentKey, "com.example.app", "uuid-current", false))
	write("profiles/adhoc/previous.mobileprovision", signingCheckProfile(t, previous, previousKey, "com.example.app", "uuid-previous", false))
	write("profiles/adhoc/widget.mobileprovision", signingCheckProfile(t, current, currentKey, "com.example.widget", "uuid-widget", false))
	if err := store.CommitAndPush(context.Background(), "seed signing assets"); err != nil {
		t.Fatal(err)
	}
	head := gitOutput(t, remotePath, "rev-parse", "main")
	password := filepath.Join(t.TempDir(), "password")
	writePrivateTestFile(t, password, []byte("repository-password"))

	check := func(widgetState string) (map[string]asc.SigningCheckTarget, error) {
		profiles := strings.Join([]string{
			signingCheckProfileJSON("profile-current", "uuid-current", "ACTIVE"),
			signingCheckProfileJSON("profile-previous", "uuid-previous", "INVALID"),
			signingCheckProfileJSON("profile-widget", "uuid-widget", widgetState),
		}, ",")
		result, _, err := runSigningCheck(t, syncCheckCommand, profiles, signingCheckCertificateJSON("cert-1", current), "--repo", remoteURL, "--password-file", password)
		targets := make(map[string]asc.SigningCheckTarget)
		for _, target := range result.Targets {
			targets[target.Path] = target
		}
		return targets, err
	}

	targets, err := check("ACTIVE")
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
}
