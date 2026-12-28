package cmdtest

import (
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestNominationsValidationErrors(t *testing.T) {
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{
			name:    "nominations create missing app",
			args:    []string{"nominations", "create", "--name", "Launch", "--type", "APP_LAUNCH", "--description", "desc", "--submitted=false", "--publish-start-date", "2026-02-01T08:00:00Z"},
			wantErr: "--app is required",
		},
		{
			name:    "nominations create missing name",
			args:    []string{"nominations", "create", "--app", "APP_ID", "--type", "APP_LAUNCH", "--description", "desc", "--submitted=false", "--publish-start-date", "2026-02-01T08:00:00Z"},
			wantErr: "--name is required",
		},
		{
			name:    "nominations create missing type",
			args:    []string{"nominations", "create", "--app", "APP_ID", "--name", "Launch", "--description", "desc", "--submitted=false", "--publish-start-date", "2026-02-01T08:00:00Z"},
			wantErr: "--type is required",
		},
		{
			name:    "nominations create invalid type",
			args:    []string{"nominations", "create", "--app", "APP_ID", "--name", "Launch", "--type", "INVALID", "--description", "desc", "--submitted=false", "--publish-start-date", "2026-02-01T08:00:00Z"},
			wantErr: "--type must be one of",
		},
		{
			name:    "nominations create missing submitted",
			args:    []string{"nominations", "create", "--app", "APP_ID", "--name", "Launch", "--type", "APP_LAUNCH", "--description", "desc", "--publish-start-date", "2026-02-01T08:00:00Z"},
			wantErr: "--submitted is required",
		},
		{
			name:    "nominations create invalid publish date",
			args:    []string{"nominations", "create", "--app", "APP_ID", "--name", "Launch", "--type", "APP_LAUNCH", "--description", "desc", "--submitted=false", "--publish-start-date", "2026-02-01"},
			wantErr: "--publish-start-date must be in RFC3339 format",
		},
		{
			name:    "nominations create language without region",
			args:    []string{"nominations", "create", "--app", "APP_ID", "--name", "Launch", "--type", "APP_LAUNCH", "--description", "desc", "--submitted=false", "--publish-start-date", "2026-02-01T08:00:00Z", "--locales", "en"},
			wantErr: `--locales: unsupported locale "en"; use one of: en-AU, en-CA, en-GB, en-US`,
		},
		{
			name:    "nominations update missing id",
			args:    []string{"nominations", "update", "--name", "Updated"},
			wantErr: "--id is required",
		},
		{
			name:    "nominations update missing updates",
			args:    []string{"nominations", "update", "--id", "NOM_ID"},
			wantErr: "at least one update flag is required",
		},
		{
			name:    "nominations update invalid type",
			args:    []string{"nominations", "update", "--id", "NOM_ID", "--type", "INVALID", "--submitted=false"},
			wantErr: "--type must be one of",
		},
		{
			name:    "nominations update invalid publish date",
			args:    []string{"nominations", "update", "--id", "NOM_ID", "--publish-start-date", "2026-02-01", "--submitted=false"},
			wantErr: "--publish-start-date must be in RFC3339 format",
		},
		{
			name:    "nominations update missing submitted or archived",
			args:    []string{"nominations", "update", "--id", "NOM_ID", "--notes", "Updated"},
			wantErr: "--submitted or --archived is required by Apple's live API",
		},
		{
			name:    "nominations delete missing id",
			args:    []string{"nominations", "delete", "--confirm"},
			wantErr: "--id is required",
		},
		{
			name:    "nominations delete missing confirm",
			args:    []string{"nominations", "delete", "--id", "NOM_ID"},
			wantErr: "--confirm is required\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, err := runRootWithDeps(t, stubClient(t, asctest.NewRegistry(t)), test.args...)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("expected ErrHelp, got %v", err)
			}

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected error %q, got %q", test.wantErr, stderr)
			}
		})
	}
}

// TestNominationsListResolvesAppSelectors checks that --app accepts a bundle ID
// like the other --app flags: it is looked up and the numeric app ID, not the
// bundle ID, goes into filter[relatedApps].
func TestNominationsListResolvesAppSelectors(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_APP_ID", "")
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps", "filter[bundleId]=com.example.app", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"apps","id":"123456789","attributes":{"name":"Example","bundleId":"com.example.app"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/apps"}}`))
	reg.Register(asctest.GET("/v1/nominations", "filter[state]=DRAFT", "filter[relatedApps]=123456789,987654321"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"nominations","id":"nom-1","attributes":{"name":"Launch","type":"APP_LAUNCH","state":"DRAFT"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/nominations"}}`))

	stdout, stderr := captureOutput(t, func() {
		if code := cmd.Run([]string{"nominations", "list", "--status", "DRAFT", "--app", "com.example.app,987654321", "--output", "json"}, "1.2.3"); code != cmd.ExitSuccess {
			t.Fatalf("exit code = %d, want %d", code, cmd.ExitSuccess)
		}
	})
	if !strings.Contains(stdout, `"id":"nom-1"`) || stderr != "" {
		t.Fatalf("stdout = %q, stderr = %q", stdout, stderr)
	}
}

// TestNominationsListReadsEveryStatus checks that a list without --status asks
// Apple for one status at a time, follows each status's pages, and prints one
// list.
func TestNominationsListReadsEveryStatus(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Install()
	page := func(id, next string) asctest.Responder {
		return asctest.JSON(http.StatusOK, `{"data":[{"type":"nominations","id":"`+id+`","attributes":{"name":"Launch"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/nominations"`+next+`},"meta":{"paging":{"total":1,"limit":200}}}`)
	}
	reg.Register(asctest.GET("/v1/nominations", "filter[state]=DRAFT", "limit=200"), page("draft-1", `,"next":"https://api.appstoreconnect.apple.com/v1/nominations?cursor=2"`))
	reg.Register(asctest.GET("/v1/nominations", "cursor=2"), page("draft-2", ""))
	reg.Register(asctest.GET("/v1/nominations", "filter[state]=SUBMITTED", "limit=200"), page("submitted-1", ""))
	reg.Register(asctest.GET("/v1/nominations", "filter[state]=ARCHIVED", "limit=200"), page("archived-1", ""))

	stdout, stderr := captureOutput(t, func() {
		if code := cmd.Run([]string{"nominations", "list", "--output", "json"}, "1.2.3"); code != cmd.ExitSuccess {
			t.Fatalf("exit code = %d, want %d", code, cmd.ExitSuccess)
		}
	})
	var got struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		Links map[string]string `json:"links"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout = %q: %v", stdout, err)
	}
	var ids []string
	for _, item := range got.Data {
		ids = append(ids, item.ID)
	}
	if want := []string{"draft-1", "draft-2", "submitted-1", "archived-1"}; !slices.Equal(ids, want) || got.Links["next"] != "" || stderr != "" {
		t.Fatalf("ids = %v, want %v; links = %v, stderr = %q", ids, want, got.Links, stderr)
	}
}

// TestNominationsWritesResolveNames checks that create and update send the IDs
// Apple needs when apps are named by bundle ID and territories by name.
func TestNominationsWritesResolveNames(t *testing.T) {
	const relationships = `"relationships":{"relatedApps":{"data":[{"type":"apps","id":"123456789"}]},"supportedTerritories":{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"FRA"}]}}`
	for _, test := range []struct {
		name   string
		args   []string
		write  asctest.Matcher
		status int
	}{
		{
			name:   "create",
			args:   []string{"create", "--name", "Launch", "--type", "APP_LAUNCH", "--description", "desc", "--publish-start-date", "2026-02-01T08:00:00Z"},
			write:  asctest.POST("/v1/nominations").JSONBody(`{"data":{"type":"nominations","attributes":{"name":"Launch","type":"APP_LAUNCH","description":"desc","submitted":false,"publishStartDate":"2026-02-01T08:00:00Z"},` + relationships + `}}`),
			status: http.StatusCreated,
		},
		{
			name:   "update",
			args:   []string{"update", "--id", "nom-1"},
			write:  asctest.PATCH("/v1/nominations/nom-1").JSONBody(`{"data":{"type":"nominations","id":"nom-1","attributes":{"submitted":false},` + relationships + `}}`),
			status: http.StatusOK,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAuth(t)
			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.GET("/v1/apps", "filter[bundleId]=com.example.app", "limit=200"),
				asctest.JSON(http.StatusOK, `{"data":[{"type":"apps","id":"123456789","attributes":{"name":"Example","bundleId":"com.example.app"}}],"links":{"self":"https://api.appstoreconnect.apple.com/v1/apps"}}`))
			reg.Register(test.write, asctest.JSON(test.status, `{"data":{"type":"nominations","id":"nom-1"},"links":{"self":"https://api.appstoreconnect.apple.com/v1/nominations/nom-1"}}`))

			args := append([]string{"nominations"}, test.args...)
			args = append(args, "--submitted=false", "--app", "com.example.app", "--supported-territories", "US,France")
			_, stderr := captureOutput(t, func() {
				if code := cmd.Run(args, "1.2.3"); code != cmd.ExitSuccess {
					t.Errorf("exit code = %d, want %d", code, cmd.ExitSuccess)
				}
			})
			if stderr != "" {
				t.Errorf("stderr = %q", stderr)
			}
		})
	}
}
