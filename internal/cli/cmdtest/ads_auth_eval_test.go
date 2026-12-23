package cmdtest

import (
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdsAuthNetworkValidationUsesPlatformV1(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	keyPath := filepath.Join(t.TempDir(), "apple-ads-private-key.pem")
	writeECDSAPEM(t, keyPath)
	isolateAdsGuideEnv(t)
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")

	seenMe := 0
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/auth/oauth2/token":
			return adsJSONResponse(`{"access_token":"ACCESS","token_type":"Bearer","expires_in":3600}`), nil
		case "/v1/me":
			seenMe++
			if req.Header.Get("X-AP-Context") != "" {
				t.Fatalf("v1 me context = %q, want empty", req.Header.Get("X-AP-Context"))
			}
			return adsJSONResponse(`{"result":{"userId":1001,"orgId":987654}}`), nil
		default:
			t.Fatalf("unexpected auth validation request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	_, stderr, err := runRootWithHTTPTransport(
		t,
		nil,
		transport,
		"ads", "auth", "login",
		"--bypass-keychain",
		"--name", "Marketing",
		"--client-id", "SEARCHADS.CLIENT",
		"--team-id", "SEARCHADS.TEAM",
		"--key-id", "KEY_ID",
		"--private-key", keyPath,
		"--network",
	)
	if err != nil || stderr != "" {
		t.Fatalf("network login stderr=%q error=%v", stderr, err)
	}
	stdout, stderr, err := runRootWithHTTPTransport(t, nil, transport, "ads", "auth", "status", "--validate", "--output", "json")
	if err != nil || stderr != "" {
		t.Fatalf("validated status stderr=%q error=%v", stderr, err)
	}
	if seenMe != 2 {
		t.Fatalf("v1 me requests = %d, want login and status validation", seenMe)
	}
	var status struct {
		Credentials []struct{ Validated bool }
	}
	if err := json.Unmarshal([]byte(stdout), &status); err != nil || len(status.Credentials) != 1 || !status.Credentials[0].Validated {
		t.Fatalf("expected successful validation in %s", stdout)
	}
}

func TestAdsAuthEvalWorkflow(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	keyPath := filepath.Join(t.TempDir(), "apple-ads-private-key.pem")
	writeECDSAPEM(t, keyPath)

	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")

	stdout, stderr, err := runRootWithDeps(
		t,
		nil,
		"ads", "auth", "login",
		"--bypass-keychain",
		"--name", "Marketing",
		"--client-id", "SEARCHADS.CLIENT",
		"--team-id", "SEARCHADS.TEAM",
		"--key-id", "KEY_ID",
		"--private-key", keyPath,
		"--org", "987654",
		"--ad-account", "876543",
	)
	if err != nil {
		t.Fatalf("login error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("login stderr = %q, want empty", stderr)
	}
	if !strings.Contains(stdout, "Successfully registered Apple Ads API key 'Marketing'") {
		t.Fatalf("login stdout = %q", stdout)
	}

	stdout, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "status", "--output", "json")
	if err != nil {
		t.Fatalf("status error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("status stderr = %q, want empty", stderr)
	}
	var status struct {
		Storage     string `json:"storage"`
		Credentials []struct {
			Name        string `json:"name"`
			ClientID    string `json:"client_id"`
			OrgID       string `json:"org_id"`
			AdAccountID string `json:"ad_account_id"`
			Validated   bool   `json:"validated"`
			Default     bool   `json:"default"`
			Source      string `json:"source"`
		} `json:"credentials"`
	}
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("status stdout is not JSON: %v\n%s", err, stdout)
	}
	if status.Storage != "Config File" || len(status.Credentials) != 1 {
		t.Fatalf("status = %+v, want one config credential", status)
	}
	got := status.Credentials[0]
	if got.Validated {
		t.Fatal("status reported a successful validation without --validate")
	}
	if got.Name != "Marketing" || got.ClientID != "SEARCHADS.CLIENT" || got.OrgID != "987654" || got.AdAccountID != "876543" || !got.Default || got.Source != "config" {
		t.Fatalf("credential = %+v, want stored Marketing profile", got)
	}

	stdout, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "switch", "--name", "Marketing")
	if err != nil {
		t.Fatalf("switch error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" || !strings.Contains(stdout, "Default Apple Ads profile set to 'Marketing'") {
		t.Fatalf("switch stdout = %q stderr = %q", stdout, stderr)
	}

	stdout, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "logout", "--name", "Marketing")
	if err != nil {
		t.Fatalf("logout error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" || !strings.Contains(stdout, "Successfully removed Apple Ads credential 'Marketing'") {
		t.Fatalf("logout stdout = %q stderr = %q", stdout, stderr)
	}
}

func TestAdsAuthStatusReportsConfigStorageForConfigCredentials(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	keyPath := filepath.Join(t.TempDir(), "apple-ads-private-key.pem")
	writeECDSAPEM(t, keyPath)

	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")

	_, stderr, err := runRootWithDeps(
		t,
		nil,
		"ads", "auth", "login",
		"--bypass-keychain",
		"--name", "Marketing",
		"--client-id", "SEARCHADS.CLIENT",
		"--team-id", "SEARCHADS.TEAM",
		"--key-id", "KEY_ID",
		"--private-key", keyPath,
		"--org", "987654",
	)
	if err != nil {
		t.Fatalf("login error: %v\nstderr: %s", err, stderr)
	}

	stdout, stderr, err := runRootWithDeps(t, nil, "ads", "auth", "status", "--output", "json")
	if err != nil {
		t.Fatalf("status error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("status stderr = %q, want empty", stderr)
	}
	var status struct {
		Storage     string `json:"storage"`
		Credentials []struct {
			Source string `json:"source"`
		} `json:"credentials"`
	}
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("status stdout is not JSON: %v\n%s", err, stdout)
	}
	if status.Storage != "Config File" {
		t.Fatalf("storage = %q, want Config File for config credentials", status.Storage)
	}
	if len(status.Credentials) != 1 || status.Credentials[0].Source != "config" {
		t.Fatalf("credentials = %+v, want config credential", status.Credentials)
	}
}

func TestAdsAuthStatusShowsActiveEnvironmentContext(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_ADS_ACCESS_TOKEN", "ACCESS")
	t.Setenv("ASC_ADS_ORG_ID", "987654")
	t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "876543")

	stdout, stderr, err := runRootWithDeps(t, nil, "ads", "auth", "status", "--output", "json")
	if err != nil {
		t.Fatalf("status error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("status stderr = %q, want empty", stderr)
	}
	if strings.Contains(stdout, `"ACCESS"`) {
		t.Fatalf("status leaked access token: %s", stdout)
	}
	var status struct {
		Active struct {
			Source            string `json:"source"`
			OrgID             string `json:"org_id"`
			OrgIDSource       string `json:"org_id_source"`
			AdAccountID       string `json:"ad_account_id"`
			AdAccountIDSource string `json:"ad_account_id_source"`
		} `json:"active"`
		Credentials []struct {
			Name string `json:"name"`
		} `json:"credentials"`
	}
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("status stdout is not JSON: %v\n%s", err, stdout)
	}
	if status.Active.Source != "ASC_ADS_ACCESS_TOKEN" || status.Active.OrgID != "987654" || status.Active.OrgIDSource != "ASC_ADS_ORG_ID" || status.Active.AdAccountID != "876543" || status.Active.AdAccountIDSource != "ASC_ADS_AD_ACCOUNT_ID" {
		t.Fatalf("active = %+v, want env access token and org source", status.Active)
	}
	if len(status.Credentials) != 0 {
		t.Fatalf("credentials = %+v, want no stored credentials", status.Credentials)
	}

	stdout, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "status", "--output", "table")
	if err != nil {
		t.Fatalf("table status error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("table status stderr = %q, want empty", stderr)
	}
	for _, want := range []string{
		"Active auth: ASC_ADS_ACCESS_TOKEN",
		"Org ID: 987654 (ASC_ADS_ORG_ID)",
		"Ad account ID: 876543 (ASC_ADS_AD_ACCOUNT_ID)",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("table status = %q, missing %q", stdout, want)
		}
	}
}

func TestAdsAuthStatusSurfacesMissingNamedProfile(t *testing.T) {
	configPath := writeAdsEvalPayload(t, "config.json", `{"ads":{"keys":[]}}`)
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_ADS_PROFILE", "Missing")

	stdout, stderr, err := runRootWithDeps(t, nil, "ads", "auth", "status", "--output", "json")
	if err != nil {
		t.Fatalf("status error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("status stderr = %q, want empty", stderr)
	}
	var status struct {
		Active struct {
			Error string `json:"error"`
		} `json:"active"`
	}
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("status stdout is not JSON: %v\n%s", err, stdout)
	}
	if !strings.Contains(status.Active.Error, `credentials not found for profile "Missing"`) {
		t.Fatalf("active.error = %q, want missing named profile", status.Active.Error)
	}

	stdout, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "status", "--output", "table")
	if err != nil {
		t.Fatalf("table status error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("table status stderr = %q, want empty", stderr)
	}
	if !strings.Contains(stdout, `Active auth: unavailable (credentials not found for profile "Missing")`) {
		t.Fatalf("table status = %q, want missing named profile surfaced", stdout)
	}
}

func TestAdsAuthStatusOmitsBlankConfigOrgSource(t *testing.T) {
	configPath := writeAdsEvalPayload(t, "config.json", `{"ads":{"org_id":"   "}}`)
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_ADS_ACCESS_TOKEN", "ACCESS")

	stdout, stderr, err := runRootWithDeps(t, nil, "ads", "auth", "status", "--output", "json")
	if err != nil {
		t.Fatalf("status error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("status stderr = %q, want empty", stderr)
	}
	var status struct {
		Active struct {
			Source      string `json:"source"`
			OrgID       string `json:"org_id"`
			OrgIDSource string `json:"org_id_source"`
		} `json:"active"`
	}
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("status stdout is not JSON: %v\n%s", err, stdout)
	}
	if status.Active.Source != "ASC_ADS_ACCESS_TOKEN" {
		t.Fatalf("active.source = %q, want ASC_ADS_ACCESS_TOKEN", status.Active.Source)
	}
	if status.Active.OrgID != "" || status.Active.OrgIDSource != "" {
		t.Fatalf("active org = %+v, want no org ID or source", status.Active)
	}
}

func TestAdsAuthStatusKeepsAuthSourceWhenOptionalOrgConfigIsInvalid(t *testing.T) {
	configPath := writeAdsEvalPayload(t, "config.json", `{"ads":`)
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_ADS_ACCESS_TOKEN", "ACCESS")

	stdout, stderr, err := runRootWithDeps(t, nil, "ads", "auth", "status", "--output", "json")
	if err != nil {
		t.Fatalf("status error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("status stderr = %q, want empty", stderr)
	}
	var status struct {
		Active struct {
			Source         string `json:"source"`
			Error          string `json:"error"`
			OrgError       string `json:"org_error"`
			AdAccountError string `json:"ad_account_error"`
		} `json:"active"`
		CredentialsError string `json:"credentials_error"`
	}
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("status stdout is not JSON: %v\n%s", err, stdout)
	}
	if status.Active.Source != "ASC_ADS_ACCESS_TOKEN" {
		t.Fatalf("active.source = %q, want ASC_ADS_ACCESS_TOKEN", status.Active.Source)
	}
	if status.Active.Error == "" || !strings.Contains(status.Active.Error, "failed to parse config") {
		t.Fatalf("active.error = %q, want legacy org resolution error", status.Active.Error)
	}
	if status.Active.OrgError == "" || !strings.Contains(status.Active.OrgError, "failed to parse config") {
		t.Fatalf("active.org_error = %q, want org config parse error", status.Active.OrgError)
	}
	if status.Active.AdAccountError == "" || !strings.Contains(status.Active.AdAccountError, "failed to parse config") {
		t.Fatalf("active.ad_account_error = %q, want ad-account config parse error", status.Active.AdAccountError)
	}
	if status.CredentialsError == "" || !strings.Contains(status.CredentialsError, "failed to parse config") {
		t.Fatalf("credentials_error = %q, want config parse error", status.CredentialsError)
	}

	stdout, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "status", "--output", "table")
	if err != nil {
		t.Fatalf("table status error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("table status stderr = %q, want empty", stderr)
	}
	for _, want := range []string{
		"Active auth: ASC_ADS_ACCESS_TOKEN",
		"Org ID: unavailable (",
		"Ad account ID: unavailable (",
		"Stored credentials: unavailable (",
		"failed to parse config",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("table status = %q, missing %q", stdout, want)
		}
	}

	stdout, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "status", "--validate", "--output", "json")
	if _, ok := errors.AsType[ReportedError](err); !ok {
		t.Fatalf("validate status error = %T %v, want ReportedError", err, err)
	}
	if !strings.Contains(err.Error(), "validation skipped because credentials could not be listed") {
		t.Fatalf("validate status error = %v, want validation skipped error", err)
	}
	if stderr != "" {
		t.Fatalf("validate status stderr = %q, want empty", stderr)
	}
	if !strings.Contains(stdout, `"source":"ASC_ADS_ACCESS_TOKEN"`) || !strings.Contains(stdout, `"credentials_error"`) {
		t.Fatalf("validate status stdout = %q, want active source and credentials_error", stdout)
	}
}

func TestAdsAuthStatusKeepsResolvedOrgWhenAdAccountConfigIsInvalid(t *testing.T) {
	configPath := writeAdsEvalPayload(t, "config.json", `{"ads":`)
	isolateAdsGuideEnv(t)
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_ADS_ACCESS_TOKEN", "ACCESS")
	t.Setenv("ASC_ADS_ORG_ID", "ORG_FROM_ENV")
	t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "")

	stdout, stderr, err := runRootWithDeps(t, nil, "ads", "auth", "status", "--output", "json")
	if err != nil {
		t.Fatalf("status error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("status stderr = %q, want empty", stderr)
	}
	var status struct {
		Active struct {
			Source         string `json:"source"`
			OrgID          string `json:"org_id"`
			OrgIDSource    string `json:"org_id_source"`
			OrgError       string `json:"org_error"`
			Error          string `json:"error"`
			AdAccountError string `json:"ad_account_error"`
		} `json:"active"`
	}
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("status stdout is not JSON: %v\n%s", err, stdout)
	}
	if status.Active.Source != "ASC_ADS_ACCESS_TOKEN" || status.Active.OrgID != "ORG_FROM_ENV" || status.Active.OrgIDSource != "ASC_ADS_ORG_ID" || status.Active.OrgError != "" || status.Active.Error != "" || !strings.Contains(status.Active.AdAccountError, "failed to parse config") {
		t.Fatalf("active context = %+v, want resolved org and separate ad-account error", status.Active)
	}

	stdout, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "status", "--output", "table")
	if err != nil {
		t.Fatalf("table status error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("table status stderr = %q, want empty", stderr)
	}
	for _, want := range []string{
		"Org ID: ORG_FROM_ENV (ASC_ADS_ORG_ID)",
		"Ad account ID: unavailable (",
		"failed to parse config",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("table status = %q, missing %q", stdout, want)
		}
	}
}

func TestAdsAuthEvalValidatesUsageErrors(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")

	_, stderr, err := runRootWithDeps(t, nil, "ads", "auth", "login")
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "--name is required") {
		t.Fatalf("login error = %v stderr = %q, want missing name usage error", err, stderr)
	}

	_, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "login", "--local", "--name", "Marketing")
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "--client-id is required") {
		t.Fatalf("login partial error = %v stderr = %q, want missing client ID usage error", err, stderr)
	}

	_, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "status", "--output", "markdown")
	if !isUsageClassError(err) || !strings.Contains(stderr, `(got "markdown")`) {
		t.Fatalf("status error = %v stderr = %q, want invalid output usage error", err, stderr)
	}

	_, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "logout", "--all", "--name", "Marketing")
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "--all and --name are mutually exclusive") {
		t.Fatalf("logout error = %v stderr = %q, want mutually exclusive usage error", err, stderr)
	}

	_, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "logout", "--all")
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "--all requires --confirm") {
		t.Fatalf("logout error = %v stderr = %q, want confirm usage error", err, stderr)
	}

	_, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "logout")
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "provide --name or --all") {
		t.Fatalf("logout error = %v stderr = %q, want explicit target usage error", err, stderr)
	}
}

func TestAdsAuthTokenEvalRequiresConfirm(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("ASC_ADS_ACCESS_TOKEN", "ACCESS")

	stdout, stderr, err := runRootWithDeps(t, nil, "ads", "auth", "token", "--confirm", "--output", "json")
	if err != nil {
		t.Fatalf("token error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("token stderr = %q, want empty", stderr)
	}
	var parsed struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
		t.Fatalf("token stdout is not JSON: %v\n%s", err, stdout)
	}
	if parsed.AccessToken != "ACCESS" {
		t.Fatalf("access_token = %q, want ACCESS", parsed.AccessToken)
	}
}

func TestAdsAuthDefaultOutputHonorsNonTTYAndMarkdownFallback(t *testing.T) {
	isolateAdsGuideEnv(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_ADS_ACCESS_TOKEN", "ACCESS")
	t.Setenv("ASC_ADS_ORG_ID", "987654")
	t.Setenv("ASC_ADS_AD_ACCOUNT_ID", "111")

	resetDefaultOutput(t)
	t.Setenv("ASC_DEFAULT_OUTPUT", "")
	stdout, stderr, err := runRootWithDeps(t, nil, "ads", "auth", "status")
	if err != nil {
		t.Fatalf("ads auth status default error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	var status struct {
		Active struct {
			Source string `json:"source"`
		} `json:"active"`
	}
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("expected JSON default for ads auth status when non-TTY: %v\nstdout: %s", err, stdout)
	}
	if status.Active.Source != "ASC_ADS_ACCESS_TOKEN" {
		t.Fatalf("active.source = %q, want ASC_ADS_ACCESS_TOKEN", status.Active.Source)
	}

	resetDefaultOutput(t)
	t.Setenv("ASC_DEFAULT_OUTPUT", "markdown")
	stdout, stderr, err = runRootWithDeps(t, nil, "ads", "auth", "status")
	if err != nil {
		t.Fatalf("ads auth status markdown fallback error: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(stdout, "Active auth: ASC_ADS_ACCESS_TOKEN") {
		t.Fatalf("expected table fallback for ASC_DEFAULT_OUTPUT=markdown, got %q", stdout)
	}

	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/v1/me":
			return adsJSONResponse(`{"result":{"userId":"user-1","name":"Ada Example"}}`), nil
		case "/v1/acls":
			return adsJSONResponse(`{"result":{"acls":[{"adAccount":{"id":111,"orgId":987654,"name":"Example Org"},"roles":["Admin"]}]}}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})

	resetDefaultOutput(t)
	t.Setenv("ASC_DEFAULT_OUTPUT", "")
	stdout, stderr, err = runRootWithHTTPTransport(t, nil, transport, "ads", "auth", "discover")
	if err != nil {
		t.Fatalf("ads auth discover default error: %v\nstderr: %s", err, stderr)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	var discovered struct {
		AuthSource string `json:"auth_source"`
	}
	if err := json.Unmarshal([]byte(stdout), &discovered); err != nil {
		t.Fatalf("expected JSON default for ads auth discover when non-TTY: %v\nstdout: %s", err, stdout)
	}
	if discovered.AuthSource != "ASC_ADS_ACCESS_TOKEN" {
		t.Fatalf("auth_source = %q, want ASC_ADS_ACCESS_TOKEN", discovered.AuthSource)
	}

	resetDefaultOutput(t)
	t.Setenv("ASC_DEFAULT_OUTPUT", "markdown")
	stdout, stderr, err = runRootWithHTTPTransport(t, nil, transport, "ads", "auth", "discover")
	if err != nil {
		t.Fatalf("ads auth discover markdown fallback error: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(stdout, "Auth source: ASC_ADS_ACCESS_TOKEN") {
		t.Fatalf("expected table fallback for ASC_DEFAULT_OUTPUT=markdown, got %q", stdout)
	}
}

func TestAdsAuthDoctorFailsWhenCredentialsCannotBeRead(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(configPath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	isolateAdsGuideEnv(t)
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_ADS_BYPASS_KEYCHAIN", "1")

	stdout, _, err := runRootWithDeps(t, nil, "ads", "auth", "doctor", "--output", "json")
	if err == nil {
		t.Fatalf("error = nil with report %s, want a failure", stdout)
	}
	if !strings.Contains(stdout, `"status":"fail"`) {
		t.Fatalf("stdout = %s, want the failed check", stdout)
	}
}
