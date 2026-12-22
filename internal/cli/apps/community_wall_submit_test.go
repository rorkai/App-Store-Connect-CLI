package apps

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
)

func TestCollectCommunityWallSubmitInputAllowsAppIDOnlyWhenNonInteractive(t *testing.T) {
	previousPromptEnabled := communityWallPromptEnabled
	communityWallPromptEnabled = func() bool { return false }
	t.Cleanup(func() { communityWallPromptEnabled = previousPromptEnabled })

	input, err := collectCommunityWallSubmitInput(
		"1234567890",
		"",
		"",
		"",
	)
	if err != nil {
		t.Fatalf("collect input: %v", err)
	}

	if input.AppID != "1234567890" {
		t.Fatalf("expected app ID to be preserved, got %q", input.AppID)
	}
}

func TestCollectCommunityWallSubmitInputNormalizesAppStoreIDPrefix(t *testing.T) {
	previousPromptEnabled := communityWallPromptEnabled
	communityWallPromptEnabled = func() bool { return false }
	t.Cleanup(func() { communityWallPromptEnabled = previousPromptEnabled })

	input, err := collectCommunityWallSubmitInput("id1234567890", "", "", "")
	if err != nil {
		t.Fatalf("collect input: %v", err)
	}

	if input.AppID != "1234567890" {
		t.Fatalf("expected app ID prefix to be normalized, got %q", input.AppID)
	}
}

func TestNormalizeCommunityWallAppID(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "strips lowercase id prefix",
			input: "id1234567890",
			want:  "1234567890",
		},
		{
			name:  "strips uppercase id prefix",
			input: "ID1234567890",
			want:  "1234567890",
		},
		{
			name:  "trims whitespace",
			input: "  1234567890  ",
			want:  "1234567890",
		},
		{
			name:  "keeps bare numeric id",
			input: "1234567890",
			want:  "1234567890",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := normalizeCommunityWallAppID(test.input); got != test.want {
				t.Fatalf("normalizeCommunityWallAppID(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

func TestCommunityWallAppStoreURLUsesBareAppID(t *testing.T) {
	got := communityWallAppStoreURL("1234567890")
	want := "https://apps.apple.com/app/id1234567890"
	if got != want {
		t.Fatalf("communityWallAppStoreURL() = %q, want %q", got, want)
	}
}

func TestCommunityWallAppStoreURLCanonicalizesZeroPaddedID(t *testing.T) {
	got := communityWallAppStoreURL("00123")
	want := "https://apps.apple.com/app/id123"
	if got != want {
		t.Fatalf("communityWallAppStoreURL() = %q, want %q", got, want)
	}
}

func TestResolveCommunityWallCandidatePassesCountryToLookup(t *testing.T) {
	var capturedCountry string
	previousLookupDetails := communityWallLookupAppDetails
	communityWallLookupAppDetails = func(ctx context.Context, ids []string, country string) (map[string]communityWallAppDetails, error) {
		capturedCountry = country
		return map[string]communityWallAppDetails{
			"1435783608": {
				Name: "PayPay-ペイペイ",
				Link: "https://apps.apple.com/jp/app/paypay/id1435783608",
			},
		}, nil
	}
	t.Cleanup(func() {
		communityWallLookupAppDetails = previousLookupDetails
	})

	candidate, warnings, err := resolveCommunityWallCandidate(context.Background(), communityWallSubmitInput{
		AppID:   "1435783608",
		Country: "jp",
	})
	if err != nil {
		t.Fatalf("resolve candidate: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %+v", warnings)
	}
	if capturedCountry != "jp" {
		t.Fatalf("lookup country = %q, want %q", capturedCountry, "jp")
	}
	if candidate.App != "PayPay-ペイペイ" {
		t.Fatalf("App = %q, want PayPay-ペイペイ", candidate.App)
	}
	if candidate.Link != "https://apps.apple.com/jp/app/paypay/id1435783608" {
		t.Fatalf("Link = %q, want the JP storefront URL", candidate.Link)
	}
}

func TestResolveCommunityWallCandidateMentionsCountryFlagWhenLookupMissesInDefaultStorefront(t *testing.T) {
	previousLookupDetails := communityWallLookupAppDetails
	communityWallLookupAppDetails = func(ctx context.Context, ids []string, country string) (map[string]communityWallAppDetails, error) {
		return map[string]communityWallAppDetails{}, nil
	}
	t.Cleanup(func() {
		communityWallLookupAppDetails = previousLookupDetails
	})

	_, _, err := resolveCommunityWallCandidate(context.Background(), communityWallSubmitInput{
		AppID: "1435783608",
	})
	if err == nil {
		t.Fatalf("expected an error when the lookup returns no results")
	}
	if !strings.Contains(err.Error(), "--country") {
		t.Fatalf("expected error to suggest --country, got: %v", err)
	}
}

func TestCollectCommunityWallSubmitInputNormalizesCountry(t *testing.T) {
	previousPromptEnabled := communityWallPromptEnabled
	communityWallPromptEnabled = func() bool { return false }
	t.Cleanup(func() { communityWallPromptEnabled = previousPromptEnabled })

	input, err := collectCommunityWallSubmitInput("1234567890", "", "", "JP")
	if err != nil {
		t.Fatalf("collect input: %v", err)
	}
	if input.Country != "jp" {
		t.Fatalf("Country = %q, want %q", input.Country, "jp")
	}
}

func TestCollectCommunityWallSubmitInputRejectsInvalidCountry(t *testing.T) {
	previousPromptEnabled := communityWallPromptEnabled
	communityWallPromptEnabled = func() bool { return false }
	t.Cleanup(func() { communityWallPromptEnabled = previousPromptEnabled })

	_, err := collectCommunityWallSubmitInput("1234567890", "", "", "zz")
	if err == nil {
		t.Fatalf("expected an error for an unsupported country code")
	}
	if !strings.Contains(err.Error(), "--country") {
		t.Fatalf("expected error to mention --country, got: %v", err)
	}
}

func TestCollectCommunityWallSubmitInputRejectsCountryWithLink(t *testing.T) {
	previousPromptEnabled := communityWallPromptEnabled
	communityWallPromptEnabled = func() bool { return false }
	t.Cleanup(func() { communityWallPromptEnabled = previousPromptEnabled })

	_, err := collectCommunityWallSubmitInput("", "My Beta", "https://example.com/beta", "jp")
	if err == nil {
		t.Fatalf("expected an error when --country is combined with --link")
	}
	if !strings.Contains(err.Error(), "--country") {
		t.Fatalf("expected error to mention --country, got: %v", err)
	}
}

func TestCollectCommunityWallSubmitInputRejectsPromptedManualLinkWithCountry(t *testing.T) {
	previousPromptEnabled := communityWallPromptEnabled
	previousPromptText := communityWallPromptSubmitText
	communityWallPromptEnabled = func() bool { return true }
	responses := []string{"", "https://example.com/beta"}
	communityWallPromptSubmitText = func(message, help string, validator shared.PromptValidator) (string, error) {
		if len(responses) == 0 {
			t.Fatalf("unexpected prompt %q", message)
		}
		response := responses[0]
		responses = responses[1:]
		if validator != nil {
			if err := validator(response); err != nil {
				return "", err
			}
		}
		return response, nil
	}
	t.Cleanup(func() {
		communityWallPromptEnabled = previousPromptEnabled
		communityWallPromptSubmitText = previousPromptText
	})

	_, err := collectCommunityWallSubmitInput("", "My Beta", "", "jp")
	if err == nil {
		t.Fatal("expected an error when --country is kept after prompting for a manual link")
	}
	if !strings.Contains(err.Error(), "--country") {
		t.Fatalf("expected error to mention --country, got: %v", err)
	}
}

func TestAppsWallSubmitCommandPassesCountryFlagToDryRunLookup(t *testing.T) {
	previousPromptEnabled := communityWallPromptEnabled
	previousRunner := communityWallGHCommandRunner
	previousAPIBase := communityWallGitHubAPIBase
	previousHTTPClient := communityWallGitHubClient
	previousLookupDetails := communityWallLookupAppDetails
	communityWallPromptEnabled = func() bool { return false }
	communityWallGHCommandRunner = func(ctx context.Context, args ...string) ([]byte, []byte, error) {
		switch strings.Join(args, " ") {
		case "auth status":
			return nil, nil, nil
		case "auth token":
			return []byte("token"), nil, nil
		default:
			t.Fatalf("unexpected gh command: %v", args)
			return nil, nil, nil
		}
	}
	var capturedCountry string
	communityWallLookupAppDetails = func(ctx context.Context, ids []string, country string) (map[string]communityWallAppDetails, error) {
		capturedCountry = country
		return map[string]communityWallAppDetails{
			"1435783608": {
				Name: "PayPay-ペイペイ",
				Link: "https://apps.apple.com/jp/app/paypay/id1435783608",
				Icon: "https://example.com/paypay.png",
			},
		}, nil
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/user":
			_ = json.NewEncoder(w).Encode(map[string]string{"login": "tester"})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/tester/App-Store-Connect-CLI":
			http.NotFound(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/repos/rorkai/App-Store-Connect-CLI/git/ref/heads/main":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": map[string]any{
					"sha": "base-sha-123",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/rorkai/App-Store-Connect-CLI/contents/docs/wall-of-apps.json":
			if got := r.URL.Query().Get("ref"); got != "base-sha-123" {
				t.Fatalf("expected ref=base-sha-123, got %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sha":      "blob123",
				"encoding": "base64",
				"content":  base64.StdEncoding.EncodeToString([]byte(`[{"app":"Alpha","link":"https://example.com/alpha"}]`)),
			})
		default:
			t.Fatalf("unexpected request during command dry-run: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()
	communityWallGitHubAPIBase = server.URL
	communityWallGitHubClient = func() *http.Client { return server.Client() }
	t.Cleanup(func() {
		communityWallPromptEnabled = previousPromptEnabled
		communityWallGHCommandRunner = previousRunner
		communityWallGitHubAPIBase = previousAPIBase
		communityWallGitHubClient = previousHTTPClient
		communityWallLookupAppDetails = previousLookupDetails
	})

	d, stderrBuf := newWallSubmitTestDeps(func() time.Time {
		return time.Date(2026, time.March, 10, 12, 0, 0, 0, time.UTC)
	})
	cmd := newAppsWallSubmitCommand(d)
	cmd.FlagSet.SetOutput(io.Discard)
	if err := cmd.Parse([]string{"--dry-run", "--country", "JP", "--app", "1435783608"}); err != nil {
		t.Fatalf("parse command: %v", err)
	}
	runErr := cmd.Run(context.Background())
	stderr := stderrBuf.String()

	if runErr != nil {
		t.Fatalf("run command: %v", runErr)
	}
	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if capturedCountry != "jp" {
		t.Fatalf("lookup country = %q, want %q", capturedCountry, "jp")
	}
}

func TestResolveCommunityWallCandidateCanonicalizesFallbackAppStoreURL(t *testing.T) {
	previousLookupDetails := communityWallLookupAppDetails
	communityWallLookupAppDetails = func(ctx context.Context, ids []string, country string) (map[string]communityWallAppDetails, error) {
		return map[string]communityWallAppDetails{
			"00123": {
				Name: "Beta",
				Link: "",
			},
		}, nil
	}
	t.Cleanup(func() {
		communityWallLookupAppDetails = previousLookupDetails
	})

	candidate, warnings, err := resolveCommunityWallCandidate(context.Background(), communityWallSubmitInput{
		AppID: "00123",
	})
	if err != nil {
		t.Fatalf("resolve candidate: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings, got %+v", warnings)
	}
	if candidate.App != "Beta" {
		t.Fatalf("App = %q, want Beta", candidate.App)
	}
	if candidate.Link != "https://apps.apple.com/app/id123" {
		t.Fatalf("Link = %q, want canonical App Store URL", candidate.Link)
	}
}

func TestSubmitCommunityWallEntryDryRunReturnsPlan(t *testing.T) {
	sourceJSON := `[
  {
    "app": "Alpha",
    "link": "https://example.com/alpha",
    "creator": "alpha-dev",
    "platform": ["iOS"]
  }
]`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/tester/App-Store-Connect-CLI":
			http.NotFound(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/repos/rorkai/App-Store-Connect-CLI/git/ref/heads/main":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": map[string]any{
					"sha": "base-sha-123",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/rorkai/App-Store-Connect-CLI/contents/docs/wall-of-apps.json":
			if got := r.URL.Query().Get("ref"); got != "base-sha-123" {
				t.Fatalf("expected ref=base-sha-123, got %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sha":      "blob123",
				"encoding": "base64",
				"content":  base64.StdEncoding.EncodeToString([]byte(sourceJSON)),
			})
		default:
			t.Fatalf("unexpected request during dry-run: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	previousAPIBase := communityWallGitHubAPIBase
	previousHTTPClient := communityWallGitHubClient
	previousLookupDetails := communityWallLookupAppDetails
	communityWallGitHubAPIBase = server.URL
	communityWallGitHubClient = func() *http.Client { return server.Client() }
	communityWallLookupAppDetails = func(ctx context.Context, ids []string, country string) (map[string]communityWallAppDetails, error) {
		return map[string]communityWallAppDetails{
			"1234567890": {
				Name: "Beta",
				Link: "https://apps.apple.com/us/app/beta/id1234567890",
				Icon: "https://example.com/icon.png",
			},
		}, nil
	}
	t.Cleanup(func() {
		communityWallGitHubAPIBase = previousAPIBase
		communityWallGitHubClient = previousHTTPClient
		communityWallLookupAppDetails = previousLookupDetails
	})

	d, _ := newWallSubmitTestDeps(func() time.Time {
		return time.Date(2026, time.March, 10, 12, 0, 0, 0, time.UTC)
	})
	result, err := submitCommunityWallEntry(context.Background(), d, communityWallSubmitRequest{
		Input: communityWallSubmitInput{
			AppID: "1234567890",
		},
		GitHubToken: "token",
		GitHubLogin: "tester",
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("submit dry-run: %v", err)
	}

	if result.Mode != "dry-run" {
		t.Fatalf("expected dry-run mode, got %q", result.Mode)
	}
	if !result.WillCreateFork {
		t.Fatalf("expected dry-run to indicate fork creation")
	}
	if result.PullRequestURL != "" {
		t.Fatalf("expected no PR URL in dry-run, got %q", result.PullRequestURL)
	}
	if len(result.ChangedFiles) != 1 || result.ChangedFiles[0] != communityWallSourcePath {
		t.Fatalf("expected only %s to change, got %+v", communityWallSourcePath, result.ChangedFiles)
	}
	if result.AppID != "1234567890" {
		t.Fatalf("expected app ID in result, got %q", result.AppID)
	}
	if result.Link != "https://apps.apple.com/us/app/beta/id1234567890" {
		t.Fatalf("expected resolved App Store link, got %q", result.Link)
	}
	if !strings.Contains(result.PullRequestTitle, "apps wall: add Beta") {
		t.Fatalf("unexpected PR title %q", result.PullRequestTitle)
	}
}

func TestSubmitCommunityWallEntryRejectsDuplicateAppID(t *testing.T) {
	sourceJSON := `[
  {
    "app": "Beta",
    "link": "https://apps.apple.com/us/app/beta/id1234567890",
    "creator": "beta-dev",
    "platform": ["iOS"]
  }
]`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/tester/App-Store-Connect-CLI":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"full_name":"tester/App-Store-Connect-CLI","fork":true,"parent":{"full_name":"rorkai/App-Store-Connect-CLI"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/rorkai/App-Store-Connect-CLI/git/ref/heads/main":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": map[string]any{
					"sha": "base-sha-123",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/rorkai/App-Store-Connect-CLI/contents/docs/wall-of-apps.json":
			if got := r.URL.Query().Get("ref"); got != "base-sha-123" {
				t.Fatalf("expected ref=base-sha-123, got %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sha":      "blob123",
				"encoding": "base64",
				"content":  base64.StdEncoding.EncodeToString([]byte(sourceJSON)),
			})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	previousAPIBase := communityWallGitHubAPIBase
	previousHTTPClient := communityWallGitHubClient
	previousLookupDetails := communityWallLookupAppDetails
	communityWallGitHubAPIBase = server.URL
	communityWallGitHubClient = func() *http.Client { return server.Client() }
	communityWallLookupAppDetails = func(ctx context.Context, ids []string, country string) (map[string]communityWallAppDetails, error) {
		return map[string]communityWallAppDetails{
			"1234567890": {
				Name: "Beta 2",
				Link: "https://apps.apple.com/us/app/beta-2/id1234567890",
			},
		}, nil
	}
	t.Cleanup(func() {
		communityWallGitHubAPIBase = previousAPIBase
		communityWallGitHubClient = previousHTTPClient
		communityWallLookupAppDetails = previousLookupDetails
	})

	_, err := submitCommunityWallEntry(context.Background(), systemWallSubmitTestDeps(), communityWallSubmitRequest{
		Input: communityWallSubmitInput{
			AppID: "1234567890",
		},
		GitHubToken: "token",
		GitHubLogin: "tester",
		DryRun:      true,
	})
	if err == nil {
		t.Fatal("expected duplicate app ID error")
	}
	if !strings.Contains(err.Error(), `app ID "1234567890" already exists`) {
		t.Fatalf("expected duplicate app ID message, got %v", err)
	}
}

func TestSubmitCommunityWallEntryAcceptsTransferredForkParent(t *testing.T) {
	sourceJSON := `[
  {
    "app": "Alpha",
    "link": "https://example.com/alpha",
    "creator": "alpha-dev",
    "platform": ["iOS"]
  }
]`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/tester/App-Store-Connect-CLI":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"full_name":"tester/App-Store-Connect-CLI","fork":true,"parent":{"full_name":"rudrankriyam/App-Store-Connect-CLI"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/rorkai/App-Store-Connect-CLI/git/ref/heads/main":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": map[string]any{
					"sha": "base-sha-123",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/rorkai/App-Store-Connect-CLI/contents/docs/wall-of-apps.json":
			if got := r.URL.Query().Get("ref"); got != "base-sha-123" {
				t.Fatalf("expected ref=base-sha-123, got %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sha":      "blob123",
				"encoding": "base64",
				"content":  base64.StdEncoding.EncodeToString([]byte(sourceJSON)),
			})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	previousAPIBase := communityWallGitHubAPIBase
	previousHTTPClient := communityWallGitHubClient
	previousLookupDetails := communityWallLookupAppDetails
	communityWallGitHubAPIBase = server.URL
	communityWallGitHubClient = func() *http.Client { return server.Client() }
	communityWallLookupAppDetails = func(ctx context.Context, ids []string, country string) (map[string]communityWallAppDetails, error) {
		return map[string]communityWallAppDetails{
			"1234567890": {
				Name: "Beta",
				Link: "https://apps.apple.com/us/app/beta/id1234567890",
			},
		}, nil
	}
	t.Cleanup(func() {
		communityWallGitHubAPIBase = previousAPIBase
		communityWallGitHubClient = previousHTTPClient
		communityWallLookupAppDetails = previousLookupDetails
	})

	result, err := submitCommunityWallEntry(context.Background(), systemWallSubmitTestDeps(), communityWallSubmitRequest{
		Input: communityWallSubmitInput{
			AppID: "1234567890",
		},
		GitHubToken: "token",
		GitHubLogin: "tester",
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("submit dry-run with transferred parent: %v", err)
	}
	if result.WillCreateFork {
		t.Fatalf("expected existing transferred fork to be reused")
	}
	if result.UpstreamRepo != "rorkai/App-Store-Connect-CLI" {
		t.Fatalf("UpstreamRepo = %q, want rorkai/App-Store-Connect-CLI", result.UpstreamRepo)
	}
}

func TestSubmitCommunityWallEntryRejectsMalformedExistingSource(t *testing.T) {
	sourceJSON := `[
  {
    "app": "Alpha",
    "link": "",
    "creator": "",
    "platform": ["iOS"]
  }
]`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/tester/App-Store-Connect-CLI":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"full_name":"tester/App-Store-Connect-CLI","fork":true,"parent":{"full_name":"rorkai/App-Store-Connect-CLI"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/rorkai/App-Store-Connect-CLI/git/ref/heads/main":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": map[string]any{
					"sha": "base-sha-123",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/repos/rorkai/App-Store-Connect-CLI/contents/docs/wall-of-apps.json":
			if got := r.URL.Query().Get("ref"); got != "base-sha-123" {
				t.Fatalf("expected ref=base-sha-123, got %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sha":      "blob123",
				"encoding": "base64",
				"content":  base64.StdEncoding.EncodeToString([]byte(sourceJSON)),
			})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer server.Close()

	previousAPIBase := communityWallGitHubAPIBase
	previousHTTPClient := communityWallGitHubClient
	previousLookupDetails := communityWallLookupAppDetails
	communityWallGitHubAPIBase = server.URL
	communityWallGitHubClient = func() *http.Client { return server.Client() }
	communityWallLookupAppDetails = func(ctx context.Context, ids []string, country string) (map[string]communityWallAppDetails, error) {
		return map[string]communityWallAppDetails{
			"1234567890": {
				Name: "Beta",
				Link: "https://apps.apple.com/us/app/beta/id1234567890",
			},
		}, nil
	}
	t.Cleanup(func() {
		communityWallGitHubAPIBase = previousAPIBase
		communityWallGitHubClient = previousHTTPClient
		communityWallLookupAppDetails = previousLookupDetails
	})

	_, err := submitCommunityWallEntry(context.Background(), systemWallSubmitTestDeps(), communityWallSubmitRequest{
		Input: communityWallSubmitInput{
			AppID: "1234567890",
		},
		GitHubToken: "token",
		GitHubLogin: "tester",
		DryRun:      true,
	})
	if err == nil {
		t.Fatal("expected malformed source error")
	}
	if !strings.Contains(err.Error(), "entry #1: 'link' is required") {
		t.Fatalf("expected source validation error, got %v", err)
	}
}

func TestSubmitCommunityWallEntryRejectsExistingNonForkRepo(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/repos/tester/App-Store-Connect-CLI" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		_, _ = w.Write([]byte(`{"full_name":"tester/App-Store-Connect-CLI","fork":false}`))
	}))
	defer server.Close()

	previousAPIBase := communityWallGitHubAPIBase
	previousHTTPClient := communityWallGitHubClient
	previousLookupDetails := communityWallLookupAppDetails
	communityWallGitHubAPIBase = server.URL
	communityWallGitHubClient = func() *http.Client { return server.Client() }
	communityWallLookupAppDetails = func(ctx context.Context, ids []string, country string) (map[string]communityWallAppDetails, error) {
		return map[string]communityWallAppDetails{
			"1234567890": {
				Name: "Beta",
				Link: "https://apps.apple.com/us/app/beta/id1234567890",
			},
		}, nil
	}
	t.Cleanup(func() {
		communityWallGitHubAPIBase = previousAPIBase
		communityWallGitHubClient = previousHTTPClient
		communityWallLookupAppDetails = previousLookupDetails
	})

	_, err := submitCommunityWallEntry(context.Background(), systemWallSubmitTestDeps(), communityWallSubmitRequest{
		Input: communityWallSubmitInput{
			AppID: "1234567890",
		},
		GitHubToken: "token",
		GitHubLogin: "tester",
		DryRun:      true,
	})
	if err == nil {
		t.Fatal("expected non-fork repo error")
	}
	if !strings.Contains(err.Error(), "is not a fork of rorkai/App-Store-Connect-CLI") {
		t.Fatalf("expected non-fork repo error, got %v", err)
	}
}

func TestRenderCommunityWallSourceEntriesOmitsOptionalMetadata(t *testing.T) {
	entries := []communityWallEntry{
		{
			App:  "Beta",
			Link: "https://apps.apple.com/app/id1234567890",
			Icon: "https://example.com/icon.png",
		},
	}

	rendered, err := renderCommunityWallSourceEntries(entries)
	if err != nil {
		t.Fatalf("render wall source: %v", err)
	}

	expected := `[
  {
    "app": "Beta",
    "link": "https://apps.apple.com/app/id1234567890",
    "icon": "https://example.com/icon.png"
  }
]
`
	if rendered != expected {
		t.Fatalf("unexpected rendered wall source:\n%s", rendered)
	}

	parsed, err := parseCommunityWallSourceEntries([]byte(rendered), "testdata")
	if err != nil {
		t.Fatalf("parse rendered wall source: %v", err)
	}
	if len(parsed) != 1 {
		t.Fatalf("expected one parsed entry, got %d", len(parsed))
	}
}

func TestCommunityWallPullRequestBodyOmitsOptionalMetadata(t *testing.T) {
	body := communityWallPullRequestBody(
		communityWallSubmitInput{AppID: "1234567890"},
		communityWallEntry{
			App:  "Beta",
			Link: "https://apps.apple.com/app/id1234567890",
		},
	)

	if strings.Contains(body, "- Creator:") {
		t.Fatalf("expected creator line to be omitted, got %q", body)
	}
	if strings.Contains(body, "- Platform:") {
		t.Fatalf("expected platform line to be omitted, got %q", body)
	}
}

func TestWaitForRepoReturnsFriendlyTimeoutAfterSleepCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/repos/tester/App-Store-Connect-CLI" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	previousAPIBase := communityWallGitHubAPIBase
	previousHTTPClient := communityWallGitHubClient
	communityWallGitHubAPIBase = server.URL
	communityWallGitHubClient = func() *http.Client { return server.Client() }
	t.Cleanup(func() {
		communityWallGitHubAPIBase = previousAPIBase
		communityWallGitHubClient = previousHTTPClient
	})

	ctx, cancel := context.WithCancel(context.Background())
	client := communityWallGitHubClientAPI{Token: "token", after: func(time.Duration) <-chan time.Time {
		cancel()
		fired := make(chan time.Time, 1)
		fired <- time.Time{}
		return fired
	}}
	err := client.waitForRepo(ctx, "tester", "App-Store-Connect-CLI")
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !strings.Contains(err.Error(), "timed out waiting for fork tester/App-Store-Connect-CLI") {
		t.Fatalf("expected friendly timeout error, got %v", err)
	}
}

func TestWaitForRepoGivesUpWhenTheForkNeverAppears(t *testing.T) {
	// The fork appears only long after the wait's limit, so a wait without a
	// limit of its own returns success instead of an error.
	var mu sync.Mutex
	checks := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		checks++
		appeared := checks > 10*communityWallForkWaitChecks
		mu.Unlock()
		if !appeared {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"full_name":"tester/App-Store-Connect-CLI"}`))
	}))
	defer server.Close()

	previousAPIBase := communityWallGitHubAPIBase
	previousHTTPClient := communityWallGitHubClient
	communityWallGitHubAPIBase = server.URL
	communityWallGitHubClient = func() *http.Client { return server.Client() }
	t.Cleanup(func() {
		communityWallGitHubAPIBase = previousAPIBase
		communityWallGitHubClient = previousHTTPClient
	})

	client := communityWallGitHubClientAPI{Token: "token", after: func(time.Duration) <-chan time.Time {
		fired := make(chan time.Time, 1)
		fired <- time.Time{}
		return fired
	}}
	err := client.waitForRepo(context.Background(), "tester", "App-Store-Connect-CLI")
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for fork tester/App-Store-Connect-CLI") {
		t.Fatalf("waitForRepo() error = %v, want the fork wait to time out", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if checks != communityWallForkWaitChecks {
		t.Fatalf("checked for the fork %d times, want %d", checks, communityWallForkWaitChecks)
	}
}

func TestFetchCommunityWallAppDetailsOmitsCountryFilter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Path; got != "/lookup" {
			t.Fatalf("expected /lookup path, got %q", got)
		}
		if got := r.URL.Query().Get("id"); got != "1234567890" {
			t.Fatalf("expected id query, got %q", got)
		}
		if got := r.URL.Query().Get("country"); got != "" {
			t.Fatalf("expected no country query filter, got %q", got)
		}
		if got := r.URL.Query().Get("entity"); got != "software" {
			t.Fatalf("expected entity=software, got %q", got)
		}
		_, _ = w.Write([]byte(`{"results":[{"trackId":1234567890,"trackName":"Beta","trackViewUrl":"https://apps.apple.com/app/id1234567890","artworkUrl100":"https://example.com/icon.png"}]}`))
	}))
	defer server.Close()

	previousLookupURL := communityWallAppStoreLookupURL
	communityWallAppStoreLookupURL = server.URL
	t.Cleanup(func() {
		communityWallAppStoreLookupURL = previousLookupURL
	})

	details, err := fetchCommunityWallAppDetails(context.Background(), []string{"1234567890"}, "")
	if err != nil {
		t.Fatalf("fetch app details: %v", err)
	}
	if got := details["1234567890"].Name; got != "Beta" {
		t.Fatalf("expected app details for requested ID, got %+v", details)
	}
}

func TestFetchCommunityWallAppDetailsPreservesZeroPaddedRequestKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Path; got != "/lookup" {
			t.Fatalf("expected /lookup path, got %q", got)
		}
		if got := r.URL.Query().Get("id"); got != "123" {
			t.Fatalf("expected canonical id query, got %q", got)
		}
		_, _ = w.Write([]byte(`{"results":[{"trackId":123,"trackName":"Beta","trackViewUrl":"https://apps.apple.com/app/id123","artworkUrl100":"https://example.com/icon.png"}]}`))
	}))
	defer server.Close()

	previousLookupURL := communityWallAppStoreLookupURL
	communityWallAppStoreLookupURL = server.URL
	t.Cleanup(func() {
		communityWallAppStoreLookupURL = previousLookupURL
	})

	details, err := fetchCommunityWallAppDetails(context.Background(), []string{"00123"}, "")
	if err != nil {
		t.Fatalf("fetch app details: %v", err)
	}
	if got := details["00123"].Name; got != "Beta" {
		t.Fatalf("expected app details for zero-padded requested ID, got %+v", details)
	}
}

func TestCommunityWallIconForLinkUsesStorefrontCountry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Path; got != "/lookup" {
			t.Fatalf("expected /lookup path, got %q", got)
		}
		if got := r.URL.Query().Get("id"); got != "6758220887" {
			t.Fatalf("expected id query, got %q", got)
		}
		if got := r.URL.Query().Get("country"); got != "il" {
			t.Fatalf("expected country=il, got %q", got)
		}
		if got := r.URL.Query().Get("entity"); got != "software" {
			t.Fatalf("expected entity=software, got %q", got)
		}
		_, _ = w.Write([]byte(`{"results":[{"trackId":6758220887,"trackName":"Tamloot","trackViewUrl":"https://apps.apple.com/il/app/tamloot/id6758220887","artworkUrl100":"https://example.com/tamloot.png"}]}`))
	}))
	defer server.Close()

	previousLookupURL := communityWallAppStoreLookupURL
	communityWallAppStoreLookupURL = server.URL
	t.Cleanup(func() {
		communityWallAppStoreLookupURL = previousLookupURL
	})

	iconURL, err := communityWallIconForLink(context.Background(), "https://apps.apple.com/il/app/tamloot/id6758220887")
	if err != nil {
		t.Fatalf("refresh icon: %v", err)
	}
	if iconURL != "https://example.com/tamloot.png" {
		t.Fatalf("icon URL = %q, want storefront lookup result", iconURL)
	}
}

// newWallSubmitTestDeps returns deps with the given clock, real timers and
// request timeout, stdout discarded and stderr in a buffer.
func newWallSubmitTestDeps(now func() time.Time) (*shared.Deps, *bytes.Buffer) {
	var stderr bytes.Buffer
	return &shared.Deps{
		IO:        &shared.IO{Out: io.Discard, ErrOut: &stderr},
		Now:       now,
		Timeout:   shared.ContextWithTimeout,
		After:     time.After,
		LookupEnv: os.LookupEnv,
	}, &stderr
}

func systemWallSubmitTestDeps() *shared.Deps {
	d, _ := newWallSubmitTestDeps(time.Now)
	return d
}

func TestAppsWallSubmitCommandClassifiesFailures(t *testing.T) {
	const sourceJSON = `[{"app":"Beta","link":"https://apps.apple.com/us/app/beta/id1234567890"}]`
	upstreamRef := `{"object":{"sha":"base-sha-123"}}`
	upstreamContents := `{"sha":"blob123","encoding":"base64","content":"` + base64.StdEncoding.EncodeToString([]byte(sourceJSON)) + `"}`
	existingFork := `{"full_name":"tester/App-Store-Connect-CLI","fork":true,"parent":{"full_name":"rorkai/App-Store-Connect-CLI"}}`

	type reply struct {
		status int
		body   string
	}
	okGitHub := map[string]reply{
		"GET /user": {http.StatusOK, `{"login":"tester"}`},
		"GET /repos/rorkai/App-Store-Connect-CLI/git/ref/heads/main":              {http.StatusOK, upstreamRef},
		"GET /repos/rorkai/App-Store-Connect-CLI/contents/docs/wall-of-apps.json": {http.StatusOK, upstreamContents},
	}
	with := func(extra map[string]reply) map[string]reply {
		merged := map[string]reply{}
		for key, value := range okGitHub {
			merged[key] = value
		}
		for key, value := range extra {
			merged[key] = value
		}
		return merged
	}
	foundApp := func(id, name string) func(context.Context, []string, string) (map[string]communityWallAppDetails, error) {
		return func(context.Context, []string, string) (map[string]communityWallAppDetails, error) {
			return map[string]communityWallAppDetails{id: {Name: name, Link: "https://apps.apple.com/us/app/x/id" + id}}, nil
		}
	}

	tests := []struct {
		name         string
		args         []string
		ghAuthStatus error
		github       map[string]reply
		headers      map[string]string
		lookup       func(context.Context, []string, string) (map[string]communityWallAppDetails, error)
		wantMessage  string
		wantCode     shared.DiagnosticCode
		wantStatus   int
		wantHint     string
		wantNetwork  bool
	}{
		{
			name:         "gh not authenticated",
			args:         []string{"--app", "2222222222", "--confirm"},
			ghAuthStatus: errors.New("exit status 1"),
			wantMessage:  "gh auth status failed; run 'gh auth login' first",
			wantCode:     shared.DiagnosticAuthenticationRejected,
			wantHint:     "gh auth login",
		},
		{
			name: "app already on the wall",
			args: []string{"--app", "1234567890", "--dry-run"},
			github: with(map[string]reply{
				"GET /repos/tester/App-Store-Connect-CLI": {http.StatusOK, existingFork},
			}),
			lookup:      foundApp("1234567890", "Beta 2"),
			wantMessage: `app ID "1234567890" already exists`,
			wantCode:    shared.DiagnosticResourceConflict,
			wantHint:    "already on the Wall of Apps",
		},
		{
			name: "GitHub refuses the fork",
			args: []string{"--app", "2222222222", "--confirm"},
			github: with(map[string]reply{
				"GET /repos/tester/App-Store-Connect-CLI":        {http.StatusNotFound, `{"message":"Not Found"}`},
				"POST /repos/rorkai/App-Store-Connect-CLI/forks": {http.StatusForbidden, `{"message":"Resource not accessible by integration"}`},
			}),
			lookup:      foundApp("2222222222", "Gamma"),
			wantMessage: "failed to create fork",
			wantCode:    shared.DiagnosticAuthenticationRejected,
			wantStatus:  http.StatusForbidden,
			wantHint:    "gh auth login",
		},
		{
			name: "GitHub secondary rate limit",
			args: []string{"--app", "2222222222", "--confirm"},
			github: with(map[string]reply{
				"GET /repos/tester/App-Store-Connect-CLI":        {http.StatusNotFound, `{"message":"Not Found"}`},
				"POST /repos/rorkai/App-Store-Connect-CLI/forks": {http.StatusForbidden, `{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`},
			}),
			headers:     map[string]string{"Retry-After": "60"},
			lookup:      foundApp("2222222222", "Gamma"),
			wantMessage: "retry after 1m0s",
			wantStatus:  http.StatusTooManyRequests,
		},
		{
			// GitHub documents the headers, not a body, for a primary limit.
			name:        "GitHub primary rate limit",
			args:        []string{"--app", "2222222222", "--confirm"},
			github:      map[string]reply{"GET /user": {http.StatusForbidden, ""}},
			headers:     map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1800000000"},
			wantMessage: "retry after 2027-01-15T08:00:00Z",
			wantStatus:  http.StatusTooManyRequests,
		},
		{
			name: "pull request already exists",
			args: []string{"--app", "2222222222", "--confirm"},
			github: with(map[string]reply{
				"GET /repos/tester/App-Store-Connect-CLI":                                 {http.StatusOK, existingFork},
				"POST /repos/tester/App-Store-Connect-CLI/git/refs":                       {http.StatusCreated, `{}`},
				"PUT /repos/tester/App-Store-Connect-CLI/contents/docs/wall-of-apps.json": {http.StatusOK, `{}`},
				"POST /repos/rorkai/App-Store-Connect-CLI/pulls":                          {http.StatusUnprocessableEntity, `{"message":"Validation Failed","errors":[{"resource":"PullRequest","code":"custom","message":"A pull request already exists for tester:wall-of-apps/gamma."}]}`},
			}),
			lookup:      foundApp("2222222222", "Gamma"),
			wantMessage: "a pull request for this branch already exists",
			wantCode:    shared.DiagnosticResourceConflict,
			wantStatus:  http.StatusUnprocessableEntity,
			wantHint:    "existing pull request",
		},
		{
			name:        "App Store lookup unreachable",
			args:        []string{"--app", "2222222222", "--dry-run"},
			github:      okGitHub,
			lookup:      fetchCommunityWallAppDetails,
			wantMessage: "app store lookup request failed",
			wantNetwork: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				response, ok := test.github[r.Method+" "+r.URL.Path]
				if !ok {
					t.Errorf("unexpected GitHub request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusTeapot)
					return
				}
				for name, value := range test.headers {
					w.Header().Set(name, value)
				}
				w.WriteHeader(response.status)
				_, _ = io.WriteString(w, response.body)
			}))
			t.Cleanup(server.Close)
			unreachable := httptest.NewServer(http.NotFoundHandler())
			unreachable.Close()

			previousPromptEnabled := communityWallPromptEnabled
			previousRunner := communityWallGHCommandRunner
			previousAPIBase := communityWallGitHubAPIBase
			previousHTTPClient := communityWallGitHubClient
			previousLookupDetails := communityWallLookupAppDetails
			previousLookupURL := communityWallAppStoreLookupURL
			t.Cleanup(func() {
				communityWallPromptEnabled = previousPromptEnabled
				communityWallGHCommandRunner = previousRunner
				communityWallGitHubAPIBase = previousAPIBase
				communityWallGitHubClient = previousHTTPClient
				communityWallLookupAppDetails = previousLookupDetails
				communityWallAppStoreLookupURL = previousLookupURL
			})
			communityWallPromptEnabled = func() bool { return false }
			communityWallGHCommandRunner = func(ctx context.Context, args ...string) ([]byte, []byte, error) {
				switch strings.Join(args, " ") {
				case "auth status":
					return nil, nil, test.ghAuthStatus
				case "auth token":
					return []byte("token"), nil, nil
				}
				t.Fatalf("unexpected gh command: %v", args)
				return nil, nil, nil
			}
			communityWallGitHubAPIBase = server.URL
			communityWallGitHubClient = func() *http.Client { return server.Client() }
			communityWallLookupAppDetails = test.lookup
			communityWallAppStoreLookupURL = unreachable.URL

			d, _ := newWallSubmitTestDeps(func() time.Time {
				return time.Date(2026, time.March, 10, 12, 0, 0, 0, time.UTC)
			})
			cmd := newAppsWallSubmitCommand(d)
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.Parse(test.args); err != nil {
				t.Fatalf("parse command: %v", err)
			}
			err := cmd.Run(context.Background())
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), test.wantMessage) {
				t.Fatalf("error = %q, want it to contain %q", err, test.wantMessage)
			}

			diagnostic, _ := shared.DiagnosticFromError(err)
			if diagnostic.Code != test.wantCode {
				t.Fatalf("diagnostic = %q, want %q (error %v)", diagnostic.Code, test.wantCode, err)
			}
			status := 0
			if statusErr, ok := errors.AsType[interface {
				error
				HTTPStatusCode() int
			}](err); ok {
				status = statusErr.HTTPStatusCode()
			}
			if status != test.wantStatus {
				t.Fatalf("HTTP status = %d, want %d", status, test.wantStatus)
			}
			if got := errfmt.IsNetworkFailure(err); got != test.wantNetwork {
				t.Fatalf("network failure = %v, want %v (error %v)", got, test.wantNetwork, err)
			}
			hint := ""
			if hinted, ok := errors.AsType[*shared.HintedError](err); ok {
				hint = hinted.Hint
			}
			if !strings.Contains(hint, test.wantHint) {
				t.Fatalf("hint = %q, want it to contain %q", hint, test.wantHint)
			}
			if test.wantHint != "" && shared.JSONRecoveryHint(err) == "" {
				t.Fatal("expected a JSON recovery hint")
			}
		})
	}
}
