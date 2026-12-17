package cmdtest

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	rootcmd "github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
)

// Bodies below are Apple's, captured from api.icloud.apple.com, or follow the
// TeamsResponse, ContainersResponse and RequestError types of Apple's CKTool JS
// client (@apple/cktool.api.base 1.3.2).
const (
	cloudKitOneTeamBody     = `{"recentTeamId":"TEAM123","teams":[{"roles":["ADMIN"],"teamId":"TEAM123","teamName":"Example Team","teamType":"teams"}]}`
	cloudKitContainersBody  = `{"containers":[{"id":"iCloud.com.example.app","isCompliant":true,"isHidden":false,"name":"Example","teamId":"TEAM123"}],"nextKey":"k1"}`
	cloudKitExpiredBody     = `{"code":401,"message":"invalid-or-expired-session","reason":"Failed to validate management token","requestUuid":"7c3e62ba-0ef5-42df-9738-15ccb05a8e51"}`
	cloudKitNoTokenBody     = `{"code":401,"message":"authentication-failed","reason":"There was a problem with your request.","requestUuid":"c791dcdc-6e26-4d2d-8df0-fa9be91a0e14"}`
	cloudKitUnknownTeamBody = `{"code":403,"message":"authorization-failed","reason":"User doesn't have access to team or team does not exist","requestUuid":"6bf8b241-e929-4ee6-8125-17d16611ae5f"}`
	cloudKitAuthNeededBody  = `{"code":421,"message":"AUTHENTICATION_REQUIRED","reason":"request needs authorization","redirectUrl":"https://idmsa.apple.com/"}`
)

func isolateCloudKitEnv(t *testing.T) string {
	t.Helper()
	setCmdtestHome(t)
	configPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("ASC_CONFIG_PATH", configPath)
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "")
	t.Setenv("CLOUDKIT_USER_TOKEN", "")
	t.Setenv("ASC_CLOUDKIT_KEY_ID", "")
	t.Setenv("ASC_CLOUDKIT_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_WEB_APPLE_ID", "")
	t.Setenv("ASC_WEB_SESSION_CACHE_DIR", filepath.Join(t.TempDir(), "web"))
	return configPath
}

func cloudKitJSONResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// runCloudKit runs args through the root runner with rt as the transport of
// CloudKit clients and stdin as the command's stdin.
func runCloudKit(t *testing.T, rt http.RoundTripper, stdin string, args ...string) (string, string, int) {
	t.Helper()
	d, stdout, stderr := newTestDeps(t, nil)
	d.IO.In = strings.NewReader(stdin)
	d.HTTPTransport = func() http.RoundTripper { return rt }
	code := rootcmd.RunWithDeps(args, "1.2.3", d)
	return stdout.String(), stderr.String(), code
}

func TestCloudKitManagementRequestWiring(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		want     []string
		wantBody string
	}{
		{
			name:     "teams list",
			args:     []string{"cloudkit", "teams", "list", "--output", "json"},
			want:     []string{"/users/current/teams?"},
			wantBody: cloudKitOneTeamBody,
		},
		{
			name:     "containers list with flags",
			args:     []string{"cloudkit", "containers", "list", "--team-id", "TEAM123", "--limit", "5", "--query", "example", "--include-hidden", "--output", "json"},
			want:     []string{"/teams/TEAM123/containers?limit=5&q=example&showHidden=true"},
			wantBody: cloudKitContainersBody,
		},
		{
			name:     "containers list resolves the only team",
			args:     []string{"cloudkit", "containers", "list", "--output", "json"},
			want:     []string{"/users/current/teams?", "/teams/TEAM123/containers?"},
			wantBody: cloudKitContainersBody,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
			var got []string
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				got = append(got, req.URL.Path+"?"+req.URL.RawQuery)
				if req.Method != http.MethodGet || req.URL.Scheme != "https" || req.URL.Host != "api.icloud.apple.com" {
					t.Fatalf("request = %s %s, want GET https://api.icloud.apple.com", req.Method, req.URL)
				}
				if token := req.Header.Get("X-Apple-CloudKit-Management-Token"); token != "ck-mgmt-secret" {
					t.Fatalf("management token header = %q", token)
				}
				if req.URL.Path == "/users/current/teams" {
					return cloudKitJSONResponse(http.StatusOK, cloudKitOneTeamBody), nil
				}
				return cloudKitJSONResponse(http.StatusOK, cloudKitContainersBody), nil
			})
			stdout, stderr, code := runCloudKit(t, transport, "", tc.args...)
			if code != rootcmd.ExitSuccess {
				t.Fatalf("exit code = %d, stderr = %q", code, stderr)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("requests = %q, want %q", got, tc.want)
			}
			if strings.TrimSpace(stdout) != tc.wantBody {
				t.Fatalf("stdout = %q, want Apple's body %q", stdout, tc.wantBody)
			}
		})
	}
}

func TestCloudKitUsageErrorsBeforeRequests(t *testing.T) {
	twoTeams := `{"teams":[{"teamId":"TEAM123","teamName":"A"},{"teamId":"TEAM456","teamName":"B"}]}`
	for _, tc := range []struct {
		name      string
		args      []string
		stdin     string
		teams     string
		noBypass  bool
		wantErr   string
		wantTeams bool
	}{
		{name: "dot team id", args: []string{"cloudkit", "containers", "list", "--team-id", ".."}, wantErr: `--team-id must not be "." or ".."`},
		{name: "zero limit", args: []string{"cloudkit", "containers", "list", "--limit", "0"}, wantErr: "--limit must be greater than 0"},
		{name: "several teams", args: []string{"cloudkit", "containers", "list"}, teams: twoTeams, wantTeams: true, wantErr: "--team-id is required: the CloudKit management token reaches 2 teams (TEAM123, TEAM456)"},
		{name: "no teams", args: []string{"cloudkit", "containers", "list"}, teams: `{"teams":[]}`, wantTeams: true, wantErr: "--team-id is required: the CloudKit management token reaches no teams"},
		{name: "login without type", args: []string{"cloudkit", "auth", "login", "--token-stdin"}, stdin: "tok", wantErr: "--type is required"},
		{name: "login unknown type", args: []string{"cloudkit", "auth", "login", "--type", "api", "--token-stdin"}, stdin: "tok", wantErr: "--type must be management or user"},
		{name: "login without token-stdin", args: []string{"cloudkit", "auth", "login", "--type", "management"}, wantErr: "--token-stdin is required"},
		{name: "login empty stdin", args: []string{"cloudkit", "auth", "login", "--type", "management", "--token-stdin"}, stdin: " \n", wantErr: "the token on stdin is empty"},
		{name: "login two lines", args: []string{"cloudkit", "auth", "login", "--type", "management", "--token-stdin"}, stdin: "a\nb\n", wantErr: "the token on stdin must be a single line"},
		{name: "login local without bypass", args: []string{"cloudkit", "auth", "login", "--type", "user", "--token-stdin", "--local"}, stdin: "tok", noBypass: true, wantErr: "--local requires --bypass-keychain or ASC_BYPASS_KEYCHAIN set to 1/true/yes/on"},
		{name: "logout without confirm", args: []string{"cloudkit", "auth", "logout", "--type", "user"}, wantErr: "--confirm is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configPath := isolateCloudKitEnv(t)
			t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")
			if tc.noBypass {
				t.Setenv("ASC_BYPASS_KEYCHAIN", "")
			}
			var paths []string
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				paths = append(paths, req.URL.Path)
				return cloudKitJSONResponse(http.StatusOK, tc.teams), nil
			})
			stdout, stderr, code := runCloudKit(t, transport, tc.stdin, tc.args...)
			if code != rootcmd.ExitUsage {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, rootcmd.ExitUsage, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			assertUsageErrorStderr(t, stderr, tc.wantErr)
			wantPaths := []string(nil)
			if tc.wantTeams {
				wantPaths = []string{"/users/current/teams"}
			}
			if !slices.Equal(paths, wantPaths) {
				t.Fatalf("requests = %q, want %q", paths, wantPaths)
			}
			if _, err := os.Stat(configPath); !os.IsNotExist(err) {
				t.Fatalf("config stat error = %v, want nothing written", err)
			}
		})
	}
}

func TestCloudKitContainersListPaginate(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")

	var queries []string
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		queries = append(queries, req.URL.RawQuery)
		if req.URL.Query().Get("startingAfterKey") == "" {
			return cloudKitJSONResponse(http.StatusOK, `{"containers":[{"id":"iCloud.com.example.a","teamId":"TEAM123","name":"A"}],"recentContainers":[],"nextKey":"k1"}`), nil
		}
		return cloudKitJSONResponse(http.StatusOK, `{"containers":[{"id":"iCloud.com.example.b","teamId":"TEAM123","name":"B"}],"previousKey":"k0"}`), nil
	})
	stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "containers", "list", "--team-id", "TEAM123", "--limit", "1", "--paginate", "--output", "json")
	if code != rootcmd.ExitSuccess {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if !slices.Equal(queries, []string{"limit=1", "limit=1&startingAfterKey=k1"}) {
		t.Fatalf("queries = %q", queries)
	}
	want := `{"containers":[{"id":"iCloud.com.example.a","teamId":"TEAM123","name":"A"},{"id":"iCloud.com.example.b","teamId":"TEAM123","name":"B"}],"recentContainers":[]}`
	if strings.TrimSpace(stdout) != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}

	looping := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return cloudKitJSONResponse(http.StatusOK, `{"containers":[],"nextKey":"same"}`), nil
	})
	_, stderr, code = runCloudKit(t, looping, "", "cloudkit", "containers", "list", "--team-id", "TEAM123", "--paginate", "--output", "json")
	if code != rootcmd.ExitError || !strings.Contains(stderr, `repeated nextKey "same"`) {
		t.Fatalf("repeated nextKey: exit %d, stderr %q", code, stderr)
	}
}

func TestCloudKitManagementClientDoesNotFollowRedirects(t *testing.T) {
	isolateCloudKitEnv(t)
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "ck-mgmt-secret")

	var leaked []string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = append(leaked, r.Header.Get("X-Apple-CloudKit-Management-Token"))
		_, _ = io.WriteString(w, `{"teams":[]}`)
	}))
	t.Cleanup(target.Close)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(origin.Close)
	originURL, err := url.Parse(origin.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		req = req.Clone(req.Context())
		req.URL.Scheme, req.URL.Host = originURL.Scheme, originURL.Host
		return http.DefaultTransport.RoundTrip(req)
	})

	_, stderr, code := runCloudKit(t, transport, "", "cloudkit", "teams", "list", "--output", "json")
	if code == rootcmd.ExitSuccess || !strings.Contains(stderr, "HTTP 307") {
		t.Fatalf("exit %d, stderr %q, want the unfollowed HTTP 307", code, stderr)
	}
	if len(leaked) != 0 {
		t.Fatalf("redirect target received %d request(s) with token headers %q", len(leaked), leaked)
	}
}

func TestCloudKitErrorsExitWithTheRightCodeAndHint(t *testing.T) {
	tokenHint := "Hint: Set CLOUDKIT_MANAGEMENT_TOKEN, or save a token with `asc cloudkit auth login --type management --token-stdin`."
	for _, tc := range []struct {
		name     string
		token    string
		status   int
		body     string
		wantExit int
		wantErr  string
		wantHint string
	}{
		{name: "missing token", wantExit: rootcmd.ExitAuth, wantErr: "no CloudKit management token found", wantHint: tokenHint},
		{name: "expired token", token: "garbage", status: http.StatusUnauthorized, body: cloudKitExpiredBody, wantExit: rootcmd.ExitAuth, wantErr: "CloudKit API HTTP 401: invalid-or-expired-session: Failed to validate management token (request 7c3e62ba-0ef5-42df-9738-15ccb05a8e51)", wantHint: tokenHint},
		{name: "token header missing upstream", token: "ck", status: http.StatusUnauthorized, body: cloudKitNoTokenBody, wantExit: rootcmd.ExitAuth, wantErr: "authentication-failed", wantHint: tokenHint},
		{name: "authentication required", token: "ck", status: 421, body: cloudKitAuthNeededBody, wantExit: rootcmd.ExitAuth, wantErr: "CloudKit API HTTP 421", wantHint: tokenHint},
		{name: "unknown team", token: "ck", status: http.StatusForbidden, body: cloudKitUnknownTeamBody, wantExit: rootcmd.ExitNotFound, wantErr: "User doesn't have access to team or team does not exist", wantHint: "Hint: Check the team ID with `asc cloudkit teams list`."},
		{name: "unknown container", token: "ck", status: http.StatusForbidden, body: `{"code":403,"message":"authorization-failed","reason":"User doesn't have access to container or container does not exist","requestUuid":"0d5774e3-2a3b-4c76-9311-76c50583338d"}`, wantExit: rootcmd.ExitNotFound, wantErr: "container does not exist", wantHint: "Hint: Check the container ID with `asc cloudkit containers list`."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateCloudKitEnv(t)
			t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", tc.token)
			requests := 0
			transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
				requests++
				return cloudKitJSONResponse(tc.status, tc.body), nil
			})
			_, stderr, code := runCloudKit(t, transport, "", "cloudkit", "containers", "list", "--team-id", "TEAM123", "--output", "json")
			if code != tc.wantExit {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, tc.wantExit, stderr)
			}
			if !strings.Contains(stderr, tc.wantErr) || !strings.Contains(stderr, tc.wantHint+"\n") {
				t.Fatalf("stderr = %q, want %q and %q", stderr, tc.wantErr, tc.wantHint)
			}
			if tc.wantExit == rootcmd.ExitNotFound && strings.Contains(stderr, "CLOUDKIT_MANAGEMENT_TOKEN") {
				t.Fatalf("stderr = %q blames the token for a missing resource", stderr)
			}
			if tc.token == "" && requests != 0 {
				t.Fatalf("requests = %d without a token, want 0", requests)
			}
		})
	}

	isolateCloudKitEnv(t)
	_, stderr, code := runCloudKit(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected request")
		return nil, nil
	}), "", "--error-format", "json", "cloudkit", "teams", "list")
	var envelope struct {
		Error struct {
			ExitCode int    `json:"exit_code"`
			Hint     string `json:"hint"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stderr)), &envelope); err != nil {
		t.Fatalf("decode JSON error %q: %v", stderr, err)
	}
	if code != rootcmd.ExitAuth || envelope.Error.ExitCode != rootcmd.ExitAuth || "Hint: "+envelope.Error.Hint != tokenHint {
		t.Fatalf("exit %d, JSON error %+v, want exit 3 with the CloudKit token hint", code, envelope.Error)
	}
}

// The JSON hint is source-defined guidance: it names the command to run with
// placeholders and never echoes an Apple ID, team, container or field name.
func TestCloudKitJSONHintsOmitInvocationAndAppleValues(t *testing.T) {
	const container = "iCloud.com.example.app"
	for _, tc := range []struct {
		name     string
		run      func(t *testing.T) (string, int)
		wantExit int
		wantHint string
		omit     []string
	}{
		{
			name: "console unknown container",
			run: func(t *testing.T) (string, int) {
				isolateCloudKitEnv(t)
				seedConsoleSession(t)
				diffPath := "GET " + consoleContainerPath + "/schema/diff"
				transport, _ := consoleFake(t,
					map[string][]string{diffPath: {`{"code":403,"message":"authorization-failed","reason":"User doesn't have access to container or container does not exist","requestUuid":"1d2c3b4a-0000-4000-8000-000000000000"}`}},
					map[string]int{diffPath: http.StatusForbidden})
				_, stderr, code := runCloudKit(t, transport, "", "--error-format", "json", "cloudkit", "schema", "deploy", "--container", container, "--team-id", "TEAM123", "--apple-id", consoleTestAppleID)
				return stderr, code
			},
			wantExit: rootcmd.ExitNotFound,
			wantHint: "asc cloudkit containers list --team-id TEAM_ID",
			omit:     []string{container, "TEAM123", consoleTestAppleID},
		},
		{
			name: "missing zone",
			run: func(t *testing.T) (string, int) {
				setupCloudKitUserToken(t)
				fake := &ckUserFake{respond: func(ckCall, int) (int, string) {
					return http.StatusOK, `{"zones":[{"atomic":true,"zoneName":"Notes","zoneType":"REGULAR_CUSTOM_ZONE"}]}`
				}}
				_, stderr, code := runCloudKitRecords(t, fake, append([]string{"--error-format", "json"}, ckDevArgs("cloudkit", "zones", "delete", "--name", "Gone", "--dry-run")...)...)
				return stderr, code
			},
			wantExit: rootcmd.ExitNotFound,
			wantHint: "asc cloudkit zones list --container ID --environment ENV --database DB",
			omit:     []string{container, "Gone"},
		},
		{
			name: "missing subscription",
			run: func(t *testing.T) (string, int) {
				key := ckSubEnv(t, true)
				transport, _ := ckSubServer(t, key, map[string][]*http.Response{"POST " + ckSubWebPrefix + "lookup": {cloudKitJSONResponse(http.StatusOK, ckSubWebMissing)}})
				_, stderr, code := runCloudKit(t, transport, "", "--error-format", "json", "cloudkit", "subscriptions", "delete", "--container", container, "--environment", "development", "--id", "new-notes", "--confirm")
				return stderr, code
			},
			wantExit: rootcmd.ExitNotFound,
			wantHint: "asc cloudkit subscriptions list --container ID --environment ENV --database DB",
			omit:     []string{container, "new-notes"},
		},
		{
			name: "field not marked queryable",
			run: func(t *testing.T) (string, int) {
				setupCloudKitUserToken(t)
				fake := &ckUserFake{respond: func(ckCall, int) (int, string) {
					return http.StatusBadRequest, `{"code":400,"message":"bad-request","reason":"Field 'noteBody' is not marked queryable","requestUuid":"u1"}`
				}}
				_, stderr, code := runCloudKitRecords(t, fake, append([]string{"--error-format", "json"}, ckDevArgs("cloudkit", "records", "query", "--database", "private", "--type", "Note", "--filter", "noteBody == x")...)...)
				return stderr, code
			},
			wantExit: rootcmd.ExitHTTPBadRequest,
			wantHint: "Mark the field named in the error QUERYABLE",
			omit:     []string{"noteBody"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stderr, code := tc.run(t)
			var envelope struct {
				Error struct {
					Hint string `json:"hint"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(strings.TrimSpace(stderr)), &envelope); err != nil {
				t.Fatalf("decode JSON error %q: %v", stderr, err)
			}
			if code != tc.wantExit || !strings.Contains(envelope.Error.Hint, tc.wantHint) {
				t.Fatalf("exit %d, hint %q; want exit %d with %q", code, envelope.Error.Hint, tc.wantExit, tc.wantHint)
			}
			for _, value := range tc.omit {
				if strings.Contains(envelope.Error.Hint, value) {
					t.Fatalf("hint %q echoes %q", envelope.Error.Hint, value)
				}
			}
		})
	}
}

func TestCloudKitAuthLoginStatusLogout(t *testing.T) {
	configPath := isolateCloudKitEnv(t)
	const token = "0123456789abcdef0123456789abcdefWXYZ"
	var seen []string
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		seen = append(seen, req.Header.Get("X-Apple-CloudKit-Management-Token"))
		return cloudKitJSONResponse(http.StatusOK, cloudKitOneTeamBody), nil
	})
	type statusEntry struct {
		Type       string `json:"type"`
		Configured bool   `json:"configured"`
		Source     string `json:"source"`
		EnvVar     string `json:"envVar"`
		ConfigPath string `json:"configPath"`
		Token      string `json:"token"`
		Accepted   *bool  `json:"accepted"`
	}
	status := func() []statusEntry {
		t.Helper()
		stdout, stderr, code := runCloudKit(t, transport, "", "cloudkit", "auth", "status", "--output", "json")
		if code != rootcmd.ExitSuccess {
			t.Fatalf("status exit %d, stderr %q", code, stderr)
		}
		if strings.Contains(stdout, token) {
			t.Fatalf("status printed the token: %q", stdout)
		}
		var out struct {
			Credentials []statusEntry `json:"credentials"`
		}
		if err := json.Unmarshal([]byte(stdout), &out); err != nil {
			t.Fatalf("decode status %q: %v", stdout, err)
		}
		return out.Credentials
	}

	stdout, stderr, code := runCloudKit(t, transport, "  "+token+"\n", "cloudkit", "auth", "login", "--type", "management", "--token-stdin")
	if code != rootcmd.ExitSuccess || strings.Contains(stdout+stderr, token) {
		t.Fatalf("login exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		CloudKit struct {
			ManagementToken string `json:"management_token"`
		} `json:"cloudkit"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil || cfg.CloudKit.ManagementToken != token {
		t.Fatalf("config = %s (err %v), want the trimmed management token", data, err)
	}

	got := status()
	want := []statusEntry{
		{Type: "management", Configured: true, Source: "config", ConfigPath: configPath, Token: "****WXYZ", Accepted: new(true)},
		{Type: "user"},
		{Type: "serverKey"},
		{Type: "consoleSession"},
	}
	if len(got) != 4 || got[0].Accepted == nil || *got[0].Accepted != *want[0].Accepted {
		t.Fatalf("status = %+v, want %+v", got, want)
	}
	got[0].Accepted, want[0].Accepted = nil, nil
	if !slices.Equal(got, want) || !slices.Equal(seen, []string{token}) {
		t.Fatalf("status = %+v (tokens sent %q), want %+v", got, seen, want)
	}

	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "env-token-0123456789-ENVV")
	if got := status(); got[0].Source != "environment" || got[0].EnvVar != "CLOUDKIT_MANAGEMENT_TOKEN" || got[0].Token != "****ENVV" {
		t.Fatalf("status with env = %+v, want the environment token first", got[0])
	}
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "")

	stdout, stderr, code = runCloudKit(t, transport, "", "cloudkit", "auth", "logout", "--type", "management", "--confirm")
	if code != rootcmd.ExitSuccess || stdout != `{"type":"management","removed":true}`+"\n" {
		t.Fatalf("logout exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if got := status(); got[0].Configured || got[0].Accepted != nil {
		t.Fatalf("status after logout = %+v, want not configured", got[0])
	}
}

func TestCloudKitAuthBypassKeychainWarnsKeychainTokenStays(t *testing.T) {
	isolateCloudKitEnv(t)
	const want = "Warning: ASC_BYPASS_KEYCHAIN is set, so any CloudKit management token in the keychain is left in place and is still used when the keychain is read.\n"
	for _, args := range [][]string{
		{"cloudkit", "auth", "login", "--type", "management", "--token-stdin"},
		{"cloudkit", "auth", "logout", "--type", "management", "--confirm"},
	} {
		_, stderr, code := runCloudKit(t, nil, "0123456789abcdef-mgmt\n", args...)
		if code != rootcmd.ExitSuccess || stderr != want {
			t.Fatalf("%v exit %d, stderr %q, want %q", args[2], code, stderr, want)
		}
	}
}

func TestCloudKitAuthLoginWarnsWhenAnEarlierTokenWins(t *testing.T) {
	isolateCloudKitEnv(t)
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".asc"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".asc", "config.json"), []byte(`{"cloudkit":{"management_token":"old-repo-token"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	t.Setenv("ASC_CONFIG_PATH", "")
	t.Setenv("CLOUDKIT_MANAGEMENT_TOKEN", "env-token")
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	localPath := filepath.Join(wd, ".asc", "config.json")

	_, stderr, code := runCloudKit(t, nil, "0123456789abcdef-mgmt\n", "cloudkit", "auth", "login", "--type", "management", "--token-stdin")
	for _, want := range []string{
		"Warning: CLOUDKIT_MANAGEMENT_TOKEN is set and takes precedence over the saved CloudKit management token; unset it to use the saved one.\n",
		"Warning: " + localPath + " holds a CloudKit management token that takes precedence over the saved one; rerun with --bypass-keychain --local to replace it, or remove it from that file.\n",
	} {
		if code != rootcmd.ExitSuccess || !strings.Contains(stderr, want) {
			t.Fatalf("login exit %d, stderr %q, want %q", code, stderr, want)
		}
	}
}

func TestCloudKitAuthLoginLocalWarnsPlainText(t *testing.T) {
	isolateCloudKitEnv(t)
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	t.Setenv("ASC_CONFIG_PATH", "")
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	want := "Warning: the CloudKit user token is stored in plain text in " + filepath.Join(wd, ".asc", "config.json") + "; keep that file out of version control.\n"

	_, stderr, code := runCloudKit(t, nil, "0123456789abcdef-user\n", "cloudkit", "auth", "login", "--type", "user", "--token-stdin", "--local")
	if code != rootcmd.ExitSuccess || !strings.Contains(stderr, want) {
		t.Fatalf("login exit %d, stderr %q, want %q", code, stderr, want)
	}
}

// TestCloudKitAuthLoginBypassKeychainDestinations covers where a keychain-
// bypassing login writes, that the token resolves from there, and that logout
// clears it. --bypass-keychain alone stands in for ASC_BYPASS_KEYCHAIN.
func TestCloudKitAuthLoginBypassKeychainDestinations(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdefUSER"
	for _, local := range []bool{false, true} {
		t.Run(map[bool]string{false: "default", true: "local"}[local], func(t *testing.T) {
			configPath := isolateCloudKitEnv(t)
			t.Setenv("ASC_BYPASS_KEYCHAIN", "")
			args := []string{"cloudkit", "auth", "login", "--type", "user", "--token-stdin", "--bypass-keychain", "--output", "json"}
			if local {
				repo := t.TempDir()
				if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
				t.Chdir(repo)
				t.Setenv("ASC_CONFIG_PATH", "")
				wd, err := os.Getwd()
				if err != nil {
					t.Fatal(err)
				}
				configPath = filepath.Join(wd, ".asc", "config.json")
				args = append(args, "--local")
			}
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				t.Fatalf("unexpected request %s", req.URL)
				return nil, nil
			})

			stdout, stderr, code := runCloudKit(t, transport, token+"\n", args...)
			if code != rootcmd.ExitSuccess || strings.Contains(stdout+stderr, token) {
				t.Fatalf("login exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
			var login map[string]any
			if err := json.Unmarshal([]byte(stdout), &login); err != nil {
				t.Fatalf("decode login %q: %v", stdout, err)
			}
			wantLogin := map[string]any{"type": "user", "storage": "config", "configPath": configPath}
			if !maps.Equal(login, wantLogin) {
				t.Fatalf("login = %v, want %v", login, wantLogin)
			}
			if data, err := os.ReadFile(configPath); err != nil || !strings.Contains(string(data), token) {
				t.Fatalf("config %s = %q (err %v), want the token", configPath, data, err)
			}

			stdout, stderr, code = runCloudKit(t, transport, "", "cloudkit", "auth", "status", "--output", "json")
			if code != rootcmd.ExitSuccess || !strings.Contains(stdout, `{"type":"user","configured":true,"source":"config","configPath":`+strconv.Quote(configPath)) {
				t.Fatalf("status exit %d, stdout %q, stderr %q, want the user token from %s", code, stdout, stderr, configPath)
			}

			stdout, stderr, code = runCloudKit(t, transport, "", "cloudkit", "auth", "logout", "--type", "user", "--confirm", "--output", "json")
			if code != rootcmd.ExitSuccess || stdout != `{"type":"user","removed":true}`+"\n" {
				t.Fatalf("logout exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
			if data, err := os.ReadFile(configPath); err != nil || strings.Contains(string(data), token) {
				t.Fatalf("config %s after logout = %q (err %v), want no token", configPath, data, err)
			}
		})
	}
}
