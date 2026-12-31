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

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

type metadataReviewDetailServer struct {
	detail       map[string]any
	storeOnWrite bool
	writes       []string
}

// metadataReviewInformationHTTP serves version resolution plus the review
// detail in server.detail (nil means none exists), and records each write as
// "METHOD attributes-json". When storeOnWrite is true, writes update detail.
func metadataReviewInformationHTTP(t *testing.T, server *metadataReviewDetailServer) {
	t.Helper()
	withMetadataReviewHTTP(t, func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == "/v1/apps/123456789/appStoreVersions":
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-1","attributes":{"versionString":"1.2.3","platform":"IOS"}}],"links":{"next":""}}`), nil
		case req.URL.Path == "/v1/appStoreVersions/version-1/appStoreVersionLocalizations" && req.Method == http.MethodGet:
			return jsonHTTPResponse(http.StatusOK, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"en-US","description":"Old"}}],"links":{"next":""}}`), nil
		case req.URL.Path == "/v1/appStoreVersions/version-1/appStoreReviewDetail" && req.Method == http.MethodGet:
			if server.detail == nil {
				return jsonHTTPResponse(http.StatusNotFound, `{"errors":[{"status":"404","code":"NOT_FOUND","title":"Not found"}]}`), nil
			}
			body, err := json.Marshal(map[string]any{"data": map[string]any{"type": "appStoreReviewDetails", "id": "rd-1", "attributes": server.detail}})
			if err != nil {
				t.Fatalf("encode review detail: %v", err)
			}
			return jsonHTTPResponse(http.StatusOK, string(body)), nil
		case (req.URL.Path == "/v1/appStoreReviewDetails/rd-1" && req.Method == http.MethodPatch) ||
			(req.URL.Path == "/v1/appStoreReviewDetails" && req.Method == http.MethodPost):
			var payload struct {
				Data struct {
					Attributes map[string]any `json:"attributes"`
				} `json:"data"`
			}
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatalf("decode write payload: %v", err)
			}
			encoded, err := json.Marshal(payload.Data.Attributes)
			if err != nil {
				t.Fatalf("encode attributes: %v", err)
			}
			server.writes = append(server.writes, req.Method+" "+string(encoded))
			if server.storeOnWrite {
				if server.detail == nil {
					server.detail = map[string]any{}
				}
				for name, value := range payload.Data.Attributes {
					server.detail[name] = value
				}
			}
			return jsonHTTPResponse(http.StatusOK, `{"data":{"type":"appStoreReviewDetails","id":"rd-1"}}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		}
	})
}

func TestMetadataReviewInformationPullPlanApplyKeepsPasswordOutOfFilesAndOutput(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	const oldPassword = "old-demo-secret"
	const newPassword = "new-demo-secret"
	t.Setenv("TEST_DEMO_PASSWORD", newPassword)

	server := &metadataReviewDetailServer{storeOnWrite: true, detail: map[string]any{
		"contactEmail": "review@example.com", "demoAccountRequired": true, "demoAccountName": "demo", "demoAccountPassword": oldPassword, "notes": "Use the demo account.",
	}}
	metadataReviewInformationHTTP(t, server)

	dir := t.TempDir()
	reviewDir := filepath.Join(t.TempDir(), "review")
	common := []string{"--app", "123456789", "--version", "1.2.3", "--dir", dir, "--include", "review-information", "--output", "json"}
	filePath := filepath.Join(dir, "review-information.json")

	runMetadataReviewCommand(t, append([]string{"metadata", "pull"}, common...))
	pulled, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatalf("read pulled review information: %v", err)
	}
	var pulledValues map[string]any
	if err := json.Unmarshal(pulled, &pulledValues); err != nil {
		t.Fatalf("parse pulled review information: %v\n%s", err, pulled)
	}
	if strings.Contains(string(pulled), oldPassword) || pulledValues["demoAccountPassword"] != "@env:ASC_DEMO_ACCOUNT_PASSWORD" ||
		pulledValues["demoAccountRequired"] != true || pulledValues["notes"] != "Use the demo account." {
		t.Fatalf("pulled review information = %s", pulled)
	}

	pulledValues["notes"] = "Sign in with the demo account."
	pulledValues["demoAccountPassword"] = "@env:TEST_DEMO_PASSWORD"
	edited, err := json.Marshal(pulledValues)
	if err != nil {
		t.Fatalf("encode edited file: %v", err)
	}
	if err := os.WriteFile(filePath, edited, 0o644); err != nil {
		t.Fatalf("write review information: %v", err)
	}

	planStdout := runMetadataReviewCommand(t, append([]string{"metadata", "plan", "--review-dir", reviewDir}, common...))
	planArtifact, err := os.ReadFile(filepath.Join(reviewDir, "plan.json"))
	if err != nil {
		t.Fatalf("read plan artifact: %v", err)
	}
	for _, text := range []string{planStdout, string(planArtifact)} {
		if strings.Contains(text, oldPassword) || strings.Contains(text, newPassword) {
			t.Fatalf("plan leaked a demo password: %s", text)
		}
	}
	var planOut struct {
		Plan struct {
			Updates []map[string]string `json:"updates"`
		} `json:"plan"`
	}
	if err := json.Unmarshal([]byte(planStdout), &planOut); err != nil {
		t.Fatalf("parse plan: %v\n%s", err, planStdout)
	}
	if len(planOut.Plan.Updates) != 2 ||
		planOut.Plan.Updates[0]["key"] != "review-information:demoAccountPassword" || planOut.Plan.Updates[0]["from"] != "<redacted>" || planOut.Plan.Updates[0]["to"] != "<redacted> @env:TEST_DEMO_PASSWORD" ||
		planOut.Plan.Updates[1]["key"] != "review-information:notes" || planOut.Plan.Updates[1]["to"] != "Sign in with the demo account." {
		t.Fatalf("plan updates = %v", planOut.Plan.Updates)
	}

	runMetadataReviewCommand(t, []string{"metadata", "approve", "--review-dir", reviewDir, "--scope", "review-information", "--output", "json"})
	applyStdout := runMetadataReviewCommand(t, append([]string{"metadata", "apply", "--review-dir", reviewDir, "--confirm"}, common...))
	if !strings.Contains(applyStdout, `"applied":true`) || strings.Contains(applyStdout, newPassword) {
		t.Fatalf("apply output = %s", applyStdout)
	}
	want := `PATCH {"demoAccountPassword":"` + newPassword + `","notes":"Sign in with the demo account."}`
	if len(server.writes) != 1 || server.writes[0] != want {
		t.Fatalf("writes = %v, want [%s]", server.writes, want)
	}
}

func TestMetadataReviewInformationPlanAndApplyReportMutation(t *testing.T) {
	for _, test := range []struct {
		name      string
		detail    map[string]any
		operation string
		write     string
	}{
		{"missing detail", nil, "create", `POST {"contactEmail":"ada@example.com","contactFirstName":"Ada","contactPhone":"+44 844 209 0611","demoAccountRequired":false}`},
		{"existing empty detail", map[string]any{}, "update", `PATCH {"contactEmail":"ada@example.com","contactFirstName":"Ada","contactPhone":"+44 844 209 0611"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			server := &metadataReviewDetailServer{storeOnWrite: true, detail: test.detail}
			metadataReviewInformationHTTP(t, server)

			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "review-information.json"), []byte(`{"contactFirstName":"Ada","contactEmail":"ada@example.com","contactPhone":"+44 844 209 0611","demoAccountRequired":false}`), 0o644); err != nil {
				t.Fatalf("write review information: %v", err)
			}
			common := []string{"--app", "123456789", "--version", "1.2.3", "--dir", dir, "--include", "review-information", "--output", "json"}
			planStdout := runMetadataReviewCommand(t, append([]string{"metadata", "plan", "--review-dir", filepath.Join(t.TempDir(), "review")}, common...))
			var planned struct {
				Plan struct {
					APICalls []map[string]any `json:"apiCalls"`
				} `json:"plan"`
			}
			if err := json.Unmarshal([]byte(planStdout), &planned); err != nil {
				t.Fatalf("decode plan: %v", err)
			}
			if calls := planned.Plan.APICalls; len(calls) != 1 || calls[0]["operation"] != test.operation || calls[0]["scope"] != "review-information" || calls[0]["count"] != float64(1) {
				t.Errorf("planned API calls = %v, want one review-information %s", calls, test.operation)
			}
			if len(server.writes) != 0 {
				t.Fatalf("plan sent writes: %v", server.writes)
			}
			stdout := runMetadataReviewCommand(t, append([]string{"metadata", "apply"}, common...))
			var applied struct {
				Applied bool             `json:"applied"`
				Actions []map[string]any `json:"actions"`
			}
			if err := json.Unmarshal([]byte(stdout), &applied); err != nil {
				t.Fatalf("decode apply receipt: %v", err)
			}
			if !applied.Applied || len(server.writes) != 1 || server.writes[0] != test.write {
				t.Fatalf("stdout=%s writes=%v, want [%s]", stdout, server.writes, test.write)
			}
			if actions := applied.Actions; len(actions) != 1 || actions[0]["action"] != test.operation || actions[0]["scope"] != "review-information" || actions[0]["status"] != "succeeded" {
				t.Errorf("apply actions = %v, want one successful review-information %s", actions, test.operation)
			}
		})
	}
}

// Catches an apply that writes other scopes before App Store Connect refuses
// a new review detail without a phone number.
func TestMetadataReviewInformationCreateNeedsContactsBeforeWrites(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	server := &metadataReviewDetailServer{}
	metadataReviewInformationHTTP(t, server)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "review-information.json"), []byte(`{"contactFirstName":"Ada","contactEmail":"ada@example.com"}`), 0o644); err != nil {
		t.Fatalf("write review information: %v", err)
	}
	// Any write of this pending description fails the test as unexpected.
	writeMetadataScopeFile(t, filepath.Join(dir, "version", "1.2.3", "en-US.json"), `{"description":"New"}`)
	_, stderr, err := runRootCommand(t, []string{
		"metadata", "apply", "--app", "123456789", "--version", "1.2.3", "--dir", dir, "--include", "localizations,review-information",
	})
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "review-information.json must set contactPhone") || len(server.writes) != 0 {
		t.Fatalf("err = %v, stderr = %q, writes = %v; want a usage error for contactPhone and no write", err, stderr, server.writes)
	}
}

func TestMetadataReviewInformationReadBackMismatchRedactsPassword(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Chdir(t.TempDir())
	const newPassword = "rejected-demo-secret"
	t.Setenv("TEST_DEMO_PASSWORD", newPassword)

	server := &metadataReviewDetailServer{detail: map[string]any{"demoAccountPassword": "kept-secret"}}
	metadataReviewInformationHTTP(t, server)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "review-information.json"), []byte(`{"demoAccountPassword":"@env:TEST_DEMO_PASSWORD"}`), 0o644); err != nil {
		t.Fatalf("write review information: %v", err)
	}
	stdout, stderr, runErr := runRootCommand(t, []string{
		"metadata", "apply", "--app", "123456789", "--version", "1.2.3", "--dir", dir, "--include", "review-information", "--output", "json",
	})
	if runErr == nil || len(server.writes) == 0 {
		t.Fatalf("expected a write and a failed apply, err=%v writes=%v", runErr, server.writes)
	}
	if !strings.Contains(stdout, "demoAccountPassword differs") {
		t.Fatalf("apply output = %s", stdout)
	}
	reports, _ := filepath.Glob(filepath.Join(".asc", "reports", "metadata-apply", "*.json"))
	texts := []string{stdout, stderr}
	for _, report := range reports {
		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatalf("read failure artifact: %v", err)
		}
		texts = append(texts, string(data))
	}
	for _, text := range texts {
		if strings.Contains(text, newPassword) || strings.Contains(text, "kept-secret") {
			t.Fatalf("failed apply leaked a demo password: %s", text)
		}
	}
}

func TestMetadataReviewInformationRejectsUnsafePasswordSources(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	asctest.NewRegistry(t).Install()

	parent := t.TempDir()
	if err := os.WriteFile(filepath.Join(parent, "outside.txt"), []byte("outside-secret"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	tests := []struct {
		name    string
		value   string
		wantErr string
	}{
		{name: "clear text", value: "plain-secret", wantErr: "demoAccountPassword must reference the secret with @env:NAME or @file:PATH"},
		{name: "file outside dir", value: "@file:../outside.txt", wantErr: "demoAccountPassword: cannot read the referenced file below the JSON file's directory"},
		{name: "file that holds a reference", value: "@file:reference.txt", wantErr: "demoAccountPassword resolved to another @env: or @file: reference"},
		{name: "unset variable pull does not write", value: "@env:ASC_TEST_UNSET_DEMO_PASSWORD", wantErr: "environment variable ASC_TEST_UNSET_DEMO_PASSWORD is not set"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := filepath.Join(parent, "metadata-"+strings.ReplaceAll(test.name, " ", "-"))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			writeMetadataScopeFile(t, filepath.Join(dir, "reference.txt"), "@env:ASC_DEMO_ACCOUNT_PASSWORD\n")
			if err := os.WriteFile(filepath.Join(dir, "review-information.json"), []byte(`{"demoAccountPassword":"`+test.value+`"}`), 0o644); err != nil {
				t.Fatalf("write review information: %v", err)
			}
			stdout, stderr, runErr := runRootCommand(t, []string{
				"metadata", "plan", "--app", "123456789", "--version", "1.2.3", "--dir", dir, "--include", "review-information",
				"--review-dir", filepath.Join(t.TempDir(), "review"),
			})
			if !errors.Is(runErr, flag.ErrHelp) || stdout != "" || !strings.Contains(stderr, test.wantErr) ||
				strings.Contains(stderr, "plain-secret") || strings.Contains(stderr, "outside-secret") {
				t.Fatalf("err=%v stdout=%q stderr=%q", runErr, stdout, stderr)
			}
		})
	}
}

func TestMetadataReviewInformationUnsetPulledPassword(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("ASC_DEMO_ACCOUNT_PASSWORD", "")
	if err := os.Unsetenv("ASC_DEMO_ACCOUNT_PASSWORD"); err != nil {
		t.Fatalf("unset ASC_DEMO_ACCOUNT_PASSWORD: %v", err)
	}
	body := `{"demoAccountRequired":true,"demoAccountName":"demo","demoAccountPassword":"@env:ASC_DEMO_ACCOUNT_PASSWORD","notes":"New notes"}`
	push := func(t *testing.T, server *metadataReviewDetailServer) (string, string, error) {
		metadataReviewInformationHTTP(t, server)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "review-information.json"), []byte(body), 0o644); err != nil {
			t.Fatalf("write review information: %v", err)
		}
		return runRootCommand(t, []string{
			"metadata", "push", "--app", "123456789", "--version", "1.2.3", "--dir", dir, "--include", "review-information", "--output", "json",
		})
	}

	t.Run("keeps the stored password", func(t *testing.T) {
		server := &metadataReviewDetailServer{storeOnWrite: true, detail: map[string]any{
			"demoAccountRequired": true, "demoAccountName": "demo", "demoAccountPassword": "kept-secret", "notes": "Old notes",
		}}
		stdout, stderr, runErr := push(t, server)
		if runErr != nil || stderr != "Note: demoAccountPassword stays unchanged in App Store Connect because ASC_DEMO_ACCOUNT_PASSWORD is not set.\n" {
			t.Fatalf("err=%v stderr=%q", runErr, stderr)
		}
		if len(server.writes) != 1 || server.writes[0] != `PATCH {"notes":"New notes"}` || strings.Contains(stdout, "kept-secret") {
			t.Fatalf("writes=%v stdout=%s", server.writes, stdout)
		}
	})

	t.Run("fails without a stored password", func(t *testing.T) {
		server := &metadataReviewDetailServer{detail: map[string]any{"demoAccountRequired": false}}
		stdout, stderr, runErr := push(t, server)
		if !errors.Is(runErr, flag.ErrHelp) || stdout != "" || len(server.writes) != 0 {
			t.Fatalf("err=%v stdout=%q stderr=%q writes=%v", runErr, stdout, stderr, server.writes)
		}
		for _, want := range []string{
			"demoAccountPassword: environment variable ASC_DEMO_ACCOUNT_PASSWORD is not set",
			"Hint: Set the referenced @env:NAME environment variable, switch demoAccountPassword to @file:PATH, or remove demoAccountPassword from review-information.json to keep the existing App Store Connect value unchanged.",
		} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr = %q, want %q", stderr, want)
			}
		}
	})
}

// --include replaces the default scope, so push says when --dir also holds
// localization files it left out.
func TestMetadataPushNotesExcludedLocalizationFiles(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	server := &metadataReviewDetailServer{storeOnWrite: true, detail: map[string]any{"notes": "Old notes", "demoAccountRequired": false}}
	metadataReviewInformationHTTP(t, server)
	dir := t.TempDir()
	writeMetadataScopeFile(t, filepath.Join(dir, "review-information.json"), `{"notes":"New notes"}`)
	args := []string{"metadata", "push", "--app", "123456789", "--version", "1.2.3", "--dir", dir, "--include", "review-information", "--output", "json"}

	if _, stderr, runErr := runRootCommand(t, append(args, "--dry-run")); runErr != nil || stderr != "" {
		t.Fatalf("without localization files: err=%v stderr=%q", runErr, stderr)
	}
	writeMetadataScopeFile(t, filepath.Join(dir, "version", "1.2.3", "en-US.json"), `{"description":"Text"}`)
	_, stderr, runErr := runRootCommand(t, args)
	if runErr != nil || stderr != "Note: the files in version/1.2.3/ are not part of this push; to see what they would change, run it with --include localizations,review-information --dry-run.\n" {
		t.Fatalf("err=%v stderr=%q", runErr, stderr)
	}
}
