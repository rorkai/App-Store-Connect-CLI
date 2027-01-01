package cmdtest

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestRun_IntroductoryOffersImportInvalidStartDateReturnsExitUsage(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_CONFIG_PATH", t.TempDir()+"/config.json")

	csvPath := filepath.Join(t.TempDir(), "offers.csv")
	if err := os.WriteFile(csvPath, []byte("territory\nUSA\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	_, stderr := captureOutput(t, func() {
		code := cmd.Run([]string{
			"subscriptions", "offers", "introductory", "import",
			"--subscription-id", "8000000003",
			"--input", csvPath,
			"--start-date", "2026-99-99",
		}, "1.0.0")
		if code != cmd.ExitUsage {
			t.Fatalf("expected exit code %d, got %d", cmd.ExitUsage, code)
		}
	})

	if !strings.Contains(stderr, "--start-date must be in YYYY-MM-DD format") {
		t.Fatalf("expected start-date validation in stderr, got %q", stderr)
	}
}

func TestRun_IntroductoryOffersImportPartialFailureReturnsExitError(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	offersRead := asctest.GET("/v1/subscriptions/8000000003/introductoryOffers",
		"fields[subscriptionIntroductoryOffers]=startDate,endDate,duration,offerMode,numberOfPeriods,targetSubscriptionPlanType,territory,subscriptionPricePoint",
		"include=territory,subscriptionPricePoint", "limit=200")
	offerCreate := func(territory string) asctest.Matcher {
		return asctest.POST("/v1/subscriptionIntroductoryOffers").JSONBody(`{"data":{"type":"subscriptionIntroductoryOffers","attributes":{"duration":"ONE_WEEK","offerMode":"FREE_TRIAL","numberOfPeriods":1,"targetSubscriptionPlanType":"UPFRONT"},"relationships":{"subscription":{"data":{"type":"subscriptions","id":"8000000003"}},"territory":{"data":{"type":"territories","id":"` + territory + `"}}}}}`)
	}
	reg.Register(offersRead, asctest.JSON(http.StatusOK, `{"data":[]}`))
	reg.Register(offerCreate("USA"), asctest.JSON(http.StatusCreated, `{"data":{"type":"subscriptionIntroductoryOffers","id":"offer-1"}}`))
	reg.Register(offerCreate("AFG"), asctest.JSON(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","title":"Unprocessable Entity","detail":"invalid intro offer"}]}`))

	csvPath := filepath.Join(t.TempDir(), "offers.csv")
	if err := os.WriteFile(csvPath, []byte("territory\nUSA\nAFG\n"), 0o600); err != nil {
		t.Fatalf("WriteFile() error: %v", err)
	}

	stdout, stderr := captureOutput(t, func() {
		code := cmd.Run([]string{
			"subscriptions", "offers", "introductory", "import",
			"--subscription-id", "8000000003",
			"--input", csvPath,
			"--offer-duration", "ONE_WEEK",
			"--offer-mode", "FREE_TRIAL",
			"--number-of-periods", "1",
			"--confirm",
		}, "1.0.0")
		if code != cmd.ExitError {
			t.Fatalf("expected exit code %d, got %d", cmd.ExitError, code)
		}
	})

	if want := "Error: subscriptions offers introductory import: 1 row(s) failed\n"; stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	if !strings.Contains(stdout, `"failed":1`) {
		t.Fatalf("expected failure summary in stdout, got %q", stdout)
	}
	getCount, postCount := 0, 0
	for _, req := range reg.Requests() {
		switch req.Method {
		case http.MethodGet:
			getCount++
		case http.MethodPost:
			postCount++
		}
	}
	// A 422 is a definite rejection, so it is reported without a readback.
	if getCount != 1 || postCount != 2 {
		t.Fatalf("expected initial GET and two POSTs; got GET=%d POST=%d", getCount, postCount)
	}
}

func TestRun_IntroductoryOffersImportStopsBeforeWritesWhenRowOverlapsExistingOffer(t *testing.T) {
	const existingOffers = `{"data":[` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-afg","attributes":{"startDate":"2026-11-23","duration":"ONE_WEEK","offerMode":"FREE_TRIAL","numberOfPeriods":1,"targetSubscriptionPlanType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"AFG"}}}},` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-usa","attributes":{"startDate":"2026-11-23","duration":"THREE_DAYS","offerMode":"FREE_TRIAL","numberOfPeriods":1,"targetSubscriptionPlanType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}},` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-gbr","attributes":{"startDate":"2026-11-23","endDate":"2099-01-01","duration":"THREE_DAYS","offerMode":"FREE_TRIAL","numberOfPeriods":1,"targetSubscriptionPlanType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"GBR"}}}},` +
		`{"type":"subscriptionIntroductoryOffers","id":"offer-can","attributes":{"startDate":"2026-11-23","endDate":"2099-01-01","duration":"THREE_DAYS","offerMode":"FREE_TRIAL","numberOfPeriods":1,"targetSubscriptionPlanType":"UPFRONT"},"relationships":{"territory":{"data":{"type":"territories","id":"CAN"}}}}` +
		`],"links":{}}`
	// Only GBR can start later: USA's offer never ends, and CAN's row ends before
	// its offer does. FRA row 6 conflicts with FRA row 5, which the import would
	// create first and which keeps the one future slot whatever row 6's dates.
	const wantError = "Error: subscriptions offers introductory import: 4 row(s) overlap or share the one future offer slot with an existing introductory offer or an earlier input row in the same territory: USA (row 2, offer offer-usa: FREE_TRIAL, THREE_DAYS, 1 period(s), starts 2026-11-23, no end date); GBR (row 3, offer offer-gbr: FREE_TRIAL, THREE_DAYS, 1 period(s), starts 2026-11-23, ends 2099-01-01); CAN (row 4, offer offer-can: FREE_TRIAL, THREE_DAYS, 1 period(s), starts 2026-11-23, ends 2099-01-01); FRA (row 6, input row 5: FREE_TRIAL, ONE_WEEK, 1 period(s), starts 2097-01-01, ends 2097-02-01)\n" +
		"Hint: Apple allows only one future introductory offer per territory, even when the dates do not overlap. Delete each overlapping offer and rerun: `asc subscriptions offers introductory delete --id offer-usa --confirm`, `asc subscriptions offers introductory delete --id offer-gbr --confirm`, `asc subscriptions offers introductory delete --id offer-can --confirm`. Remove from the input each row that overlaps an earlier row. Or change these rows' start dates: GBR row 3 on or after 2099-01-01.\n"

	for _, tc := range []struct {
		name       string
		flag       string
		wantStdout []string
	}{
		{name: "confirm", flag: "--confirm"},
		{name: "dry-run", flag: "--dry-run", wantStdout: []string{
			`"total":6,"created":1,"skipped":1,"failed":4,`,
			`{"row":1,"territory":"AFG","offerMode":"FREE_TRIAL","offerDuration":"ONE_WEEK","numberOfPeriods":1,"targetSubscriptionPlanType":"UPFRONT","status":"skipped"}`,
			`{"row":2,"territory":"USA","offerMode":"FREE_TRIAL","offerDuration":"ONE_WEEK","numberOfPeriods":1,"targetSubscriptionPlanType":"UPFRONT","status":"conflict","error":"overlaps offer offer-usa: FREE_TRIAL, THREE_DAYS, 1 period(s), starts 2026-11-23, no end date"}`,
			`{"row":6,"territory":"FRA","offerMode":"FREE_TRIAL","offerDuration":"ONE_WEEK","numberOfPeriods":1,"startDate":"2097-01-15","targetSubscriptionPlanType":"UPFRONT","status":"conflict","error":"conflicts with input row 5: FREE_TRIAL, ONE_WEEK, 1 period(s), starts 2097-01-01, ends 2097-02-01; only one future offer is allowed per territory"}`,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.GET("/v1/subscriptions/8000000003/introductoryOffers",
				"fields[subscriptionIntroductoryOffers]=startDate,endDate,duration,offerMode,numberOfPeriods,targetSubscriptionPlanType,territory,subscriptionPricePoint",
				"include=territory,subscriptionPricePoint", "limit=200"), asctest.JSON(http.StatusOK, existingOffers))

			csvPath := filepath.Join(t.TempDir(), "offers.csv")
			if err := os.WriteFile(csvPath, []byte("territory,start_date,end_date\nAFG,,\nUSA,,\nGBR,,\nCAN,,2098-01-01\nFRA,2097-01-01,2097-02-01\nFRA,2097-01-15,\n"), 0o600); err != nil {
				t.Fatalf("WriteFile() error: %v", err)
			}

			stdout, stderr := captureOutput(t, func() {
				code := cmd.Run([]string{
					"subscriptions", "offers", "introductory", "import",
					"--subscription-id", "8000000003",
					"--input", csvPath,
					"--offer-duration", "ONE_WEEK",
					"--offer-mode", "FREE_TRIAL",
					"--number-of-periods", "1",
					"--output", "json",
					tc.flag,
				}, "1.0.0")
				if code != cmd.ExitConflict {
					t.Fatalf("expected exit code %d, got %d", cmd.ExitConflict, code)
				}
			})

			if stderr != wantError {
				t.Fatalf("stderr = %q, want %q", stderr, wantError)
			}
			if len(tc.wantStdout) == 0 && stdout != "" {
				t.Fatalf("expected no summary before any write, got %q", stdout)
			}
			for _, want := range tc.wantStdout {
				if !strings.Contains(stdout, want) {
					t.Fatalf("stdout = %q, want %s", stdout, want)
				}
			}
			for _, req := range reg.Requests() {
				if req.Method != http.MethodGet {
					t.Fatalf("expected no writes, got %s %s", req.Method, req.URL)
				}
			}
		})
	}
}

func TestRun_IntroductoryOffersImportNamesOneCommandWhenManyRowsOverlap(t *testing.T) {
	territories := []string{"USA", "GBR", "CAN", "AUS", "DEU", "FRA"}
	introductoryOfferBetween := func(id, territory, planType, startDate, endDate string) string {
		end := ""
		if endDate != "" {
			end = `"endDate":"` + endDate + `",`
		}
		return `{"type":"subscriptionIntroductoryOffers","id":"` + id + `","attributes":{"startDate":"` + startDate + `",` + end + `"duration":"THREE_DAYS","offerMode":"FREE_TRIAL","numberOfPeriods":1,"targetSubscriptionPlanType":"` + planType + `"},"relationships":{"territory":{"data":{"type":"territories","id":"` + territory + `"}}}}`
	}
	introductoryOffer := func(id, territory, planType string) string {
		return introductoryOfferBetween(id, territory, planType, "2026-11-23", "")
	}
	const scope = "--subscription-id 8000000003 --territory USA,GBR,CAN,AUS,DEU,FRA"
	for _, tc := range []struct {
		name        string
		baseEndDate string
		extraOffers []string
		wantDetail  string
		wantHint    string
	}{
		{
			name:     "every offer in those territories overlaps",
			wantHint: "Hint: Delete the 6 overlapping offers with `asc subscriptions offers introductory delete " + scope + " --confirm` and rerun; preview with --dry-run in place of --confirm, which should report 6 offers. The conflict rows of `--dry-run --output json` list every overlapping row and the end dates of what it overlaps.\n",
		},
		{
			// The row starts before 2099, so it overlaps both back-to-back USA offers
			// and no later start date clears it. The other rows can still start later.
			name:        "a row overlaps two offers in its territory",
			baseEndDate: "2099-01-01",
			extraOffers: []string{introductoryOfferBetween("offer-usa-later", "USA", "UPFRONT", "2099-01-01", "")},
			wantDetail:  "USA (row 1, offer offer-usa-later: FREE_TRIAL, THREE_DAYS, 1 period(s), starts 2099-01-01, no end date; offer offer-usa: FREE_TRIAL, THREE_DAYS, 1 period(s), starts 2026-11-23, ends 2099-01-01); ",
			wantHint:    "Hint: Delete the 7 overlapping offers with `asc subscriptions offers introductory delete " + scope + " --confirm` and rerun; preview with --dry-run in place of --confirm, which should report 7 offers. Or change these rows' start dates: GBR row 2 on or after 2099-01-01, CAN row 3 on or after 2099-01-01, AUS row 4 on or after 2099-01-01, DEU row 5 on or after 2099-01-01, FRA row 6 on or after 2099-01-01. The conflict rows of `--dry-run --output json` list every overlapping row and the end dates of what it overlaps.\n",
		},
		{
			// The later USA offer holds the one future slot, so no later start clears
			// the USA row although both offers end.
			name:        "a row overlaps a current and a future offer that both end",
			baseEndDate: "2099-01-01",
			extraOffers: []string{introductoryOfferBetween("offer-usa-later", "USA", "UPFRONT", "2099-01-01", "2100-01-01")},
			wantDetail:  "USA (row 1, offer offer-usa-later: FREE_TRIAL, THREE_DAYS, 1 period(s), starts 2099-01-01, ends 2100-01-01; offer offer-usa: FREE_TRIAL, THREE_DAYS, 1 period(s), starts 2026-11-23, ends 2099-01-01); ",
			wantHint:    "Hint: Delete the 7 overlapping offers with `asc subscriptions offers introductory delete " + scope + " --confirm` and rerun; preview with --dry-run in place of --confirm, which should report 7 offers. Or change these rows' start dates: GBR row 2 on or after 2099-01-01, CAN row 3 on or after 2099-01-01, AUS row 4 on or after 2099-01-01, DEU row 5 on or after 2099-01-01, FRA row 6 on or after 2099-01-01. The conflict rows of `--dry-run --output json` list every overlapping row and the end dates of what it overlaps.\n",
		},
		{
			name:        "another plan type's offer shares a territory",
			extraOffers: []string{introductoryOffer("offer-usa-monthly", "USA", "MONTHLY")},
			wantHint:    "Hint: Those territories also have introductory offers the import does not overlap, so deleting by territory would remove them too. Delete each of the 6 overlapping offers with `asc subscriptions offers introductory delete --id OFFER_ID --confirm` and rerun; the conflict rows of `--dry-run --output json` name them.\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupAuth(t)
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

			offers := slices.Clone(tc.extraOffers)
			for _, territory := range territories {
				offers = append(offers, introductoryOfferBetween("offer-"+strings.ToLower(territory), territory, "UPFRONT", "2026-11-23", tc.baseEndDate))
			}
			reg := asctest.NewRegistry(t)
			reg.Install()
			reg.Register(asctest.GET("/v1/subscriptions/8000000003/introductoryOffers",
				"fields[subscriptionIntroductoryOffers]=startDate,endDate,duration,offerMode,numberOfPeriods,targetSubscriptionPlanType,territory,subscriptionPricePoint",
				"include=territory,subscriptionPricePoint", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[`+strings.Join(offers, ",")+`],"links":{}}`))

			csvPath := filepath.Join(t.TempDir(), "offers.csv")
			if err := os.WriteFile(csvPath, []byte("territory\n"+strings.Join(territories, "\n")+"\n"), 0o600); err != nil {
				t.Fatalf("WriteFile() error: %v", err)
			}

			_, stderr := captureOutput(t, func() {
				code := cmd.Run([]string{
					"subscriptions", "offers", "introductory", "import",
					"--subscription-id", "8000000003",
					"--input", csvPath,
					"--offer-duration", "ONE_WEEK",
					"--offer-mode", "FREE_TRIAL",
					"--number-of-periods", "1",
					"--confirm",
				}, "1.0.0")
				if code != cmd.ExitConflict {
					t.Fatalf("expected exit code %d, got %d", cmd.ExitConflict, code)
				}
			})

			if !strings.Contains(stderr, "6 row(s) overlap an existing introductory offer in the same territory: ") ||
				!strings.Contains(stderr, "DEU (row 5, offer offer-deu: FREE_TRIAL, THREE_DAYS, 1 period(s), starts 2026-11-23, ") ||
				!strings.Contains(stderr, "); and 1 more\n") ||
				!strings.Contains(stderr, tc.wantDetail) ||
				strings.Contains(stderr, "offer-fra") {
				t.Fatalf("expected the first 5 overlaps and a remainder count, got %q", stderr)
			}
			if !strings.HasSuffix(stderr, tc.wantHint) {
				t.Fatalf("stderr = %q, want hint %q", stderr, tc.wantHint)
			}
		})
	}
}

func TestExitCodeMapper_APIError(t *testing.T) {
	tests := []struct {
		name string
		code string
		want int
	}{
		{"NOT_FOUND", "NOT_FOUND", cmd.ExitNotFound},
		{"CONFLICT", "CONFLICT", cmd.ExitConflict},
		{"UNAUTHORIZED", "UNAUTHORIZED", cmd.ExitAuth},
		{"FORBIDDEN", "FORBIDDEN", cmd.ExitAuth},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := &asc.APIError{Code: tt.code, Title: "Test", Detail: "Detail"}
			result := cmd.ExitCodeFromError(err)
			if result != tt.want {
				t.Errorf("ExitCodeFromError(APIError[%s]) = %d, want %d", tt.code, result, tt.want)
			}
		})
	}
}

func TestRun_MissingAuth(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_CONFIG_PATH", t.TempDir()+"/config.json")

	_, stderr := captureOutput(t, func() {
		code := cmd.Run([]string{"apps", "list"}, "1.0.0")
		if code != cmd.ExitAuth {
			t.Errorf("expected exit code %d, got %d", cmd.ExitAuth, code)
		}
	})

	if !strings.Contains(stderr, "authentication") && !strings.Contains(stderr, "auth") {
		t.Errorf("expected auth-related error, got: %s", stderr)
	}
}

// TestRun_UsageValidationErrorsReturnExitUsage verifies representative command-level
// validation failures map to usage exit code (2).
func TestRun_UsageValidationErrorsReturnExitUsage(t *testing.T) {
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv("ASC_KEY_ID", "")
	t.Setenv("ASC_ISSUER_ID", "")
	t.Setenv("ASC_PRIVATE_KEY_PATH", "")
	t.Setenv("ASC_APP_ID", "")
	t.Setenv("ASC_CONFIG_PATH", t.TempDir()+"/config.json")

	tests := []struct {
		name    string
		args    []string
		wantErr string
		deps    bool // the command is built on shared.Deps: run it through RunWithDeps
	}{
		{
			name:    "report file without report",
			args:    []string{"--report-file", "/tmp/report.xml", "apps", "list"},
			wantErr: "--report is required when --report-file is specified",
		},
		{
			name:    "invalid report format",
			args:    []string{"--report", "invalid", "apps", "list"},
			wantErr: `--report must be "junit" if specified, got "invalid"`,
		},
		{
			name:    "submit status conflicting selectors",
			args:    []string{"submit", "status", "--id", "SUB_123", "--version-id", "V123"},
			wantErr: "--id and --version-id are mutually exclusive",
		},
		{
			name: "auth login mutually exclusive validation flags",
			args: []string{
				"auth", "login",
				"--name", "demo",
				"--key-id", "KEY",
				"--issuer-id", "ISS",
				"--private-key", "/tmp/AuthKey.p8",
				"--skip-validation",
				"--network",
			},
			wantErr: "--skip-validation and --network are mutually exclusive",
		},
		{
			name: "auth login invalid key type",
			args: []string{
				"auth", "login",
				"--name", "demo",
				"--key-id", "KEY",
				"--key-type", "personal",
				"--private-key", "/tmp/AuthKey.p8",
			},
			wantErr: "--key-type must be one of: team, individual, enterprise",
		},
		{
			name:    "apps info view conflicting version flags",
			args:    []string{"apps", "info", "view", "--app", "APP_ID", "--version", "1.0.0", "--version-id", "VERSION_ID"},
			wantErr: "--version and --version-id are mutually exclusive",
			deps:    true,
		},
		{
			name:    "performance download mutually exclusive selectors",
			args:    []string{"performance", "download", "--app", "APP_ID", "--build-id", "BUILD_ID"},
			wantErr: "mutually exclusive",
			deps:    true,
		},
		{
			name:    "xcode-cloud run mutually exclusive workflow flags",
			args:    []string{"xcode-cloud", "run", "--workflow", "CI", "--workflow-id", "WF_ID", "--branch", "main"},
			wantErr: "--workflow and --workflow-id are mutually exclusive",
			deps:    true,
		},
		{
			name:    "xcode-cloud run source-run conflicts with workflow flags",
			args:    []string{"xcode-cloud", "run", "--source-run-id", "RUN_123", "--workflow-id", "WF_ID"},
			wantErr: "--source-run-id is mutually exclusive with --workflow and --workflow-id",
			deps:    true,
		},
		{
			name:    "xcode-cloud issues list conflicting selectors",
			args:    []string{"xcode-cloud", "issues", "list", "--action-id", "ACT_123", "--run-id", "RUN_123"},
			wantErr: "--action-id and --run-id are mutually exclusive",
			deps:    true,
		},
		{
			name:    "xcode-cloud issues list next with run-id",
			args:    []string{"xcode-cloud", "issues", "list", "--run-id", "RUN_123", "--next", "https://api.appstoreconnect.apple.com/v1/ciBuildActions/ACT_123/issues?cursor=abc"},
			wantErr: "--next is not supported with --run-id",
			deps:    true,
		},
		{
			name:    "xcode-cloud build-runs invalid sort",
			args:    []string{"xcode-cloud", "build-runs", "--workflow-id", "WF_ID", "--sort", "nope"},
			wantErr: "--sort must be one of",
			deps:    true,
		},
		{
			name:    "xcode-cloud build-runs invalid limit",
			args:    []string{"xcode-cloud", "build-runs", "--workflow-id", "WF_ID", "--limit", "201"},
			wantErr: "--limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "xcode-cloud build-runs invalid next",
			args:    []string{"xcode-cloud", "build-runs", "--next", "http://example.com/not-asc"},
			wantErr: "--next must be an App Store Connect URL",
			deps:    true,
		},
		{
			name:    "publish appstore invalid timeout",
			args:    []string{"publish", "appstore", "--app", "APP_123", "--ipa", "app.ipa", "--version", "1.0.0", "--timeout", "-1s"},
			wantErr: "--timeout must be greater than 0",
			deps:    true,
		},
		{
			name:    "builds list invalid processing-state",
			args:    []string{"builds", "list", "--app", "APP_123", "--processing-state", "WRONG"},
			wantErr: "--processing-state must be one of",
			deps:    true,
		},
		{
			name:    "builds list invalid platform",
			args:    []string{"builds", "list", "--app", "APP_123", "--platform", "ANDROID"},
			wantErr: "--platform must be one of",
			deps:    true,
		},
		{
			name:    "builds upload invalid verify-timeout",
			args:    []string{"builds", "upload", "--app", "APP_123", "--ipa", "app.ipa", "--version", "1.0.0", "--build-number", "42", "--verify-timeout", "-1s"},
			wantErr: "--verify-timeout must be zero or greater",
			deps:    true,
		},
		{
			name:    "builds upload dry-run rejects verify-timeout",
			args:    []string{"builds", "upload", "--app", "APP_123", "--ipa", "app.ipa", "--version", "1.0.0", "--build-number", "42", "--dry-run", "--verify-timeout", "5s"},
			wantErr: "--verify-timeout is not supported with --dry-run",
			deps:    true,
		},
		{
			name:    "builds wait missing selector",
			args:    []string{"builds", "wait"},
			wantErr: "--app is required when --build-id is not provided",
			deps:    true,
		},
		{
			name:    "builds info missing build-number",
			args:    []string{"builds", "info", "--app", "APP_123"},
			wantErr: "--build-id, --latest, or --build-number is required",
			deps:    true,
		},
		{
			name: "apps wall submit parent wall flags",
			args: []string{
				"apps", "wall",
				"--limit", "20",
				"--output", "markdown",
				"submit",
				"--app", "1234567890",
				"--dry-run",
			},
			wantErr: "--output must be passed after the subcommand name (asc apps wall submit [flags]); --limit is only valid for asc apps wall",
		},
		{
			name:    "apps public view missing app",
			args:    []string{"apps", "public", "view"},
			wantErr: "--app is required",
			deps:    true,
		},
		{
			name:    "apps public search invalid limit",
			args:    []string{"apps", "public", "search", "--term", "focus", "--limit", "0"},
			wantErr: "--limit must be between 1 and 200",
			deps:    true,
		},
		{
			name:    "apps public rank invalid platform",
			args:    []string{"apps", "public", "rank", "--app", "123", "--term", "focus", "--platform", "MAC_OS"},
			wantErr: "--platform must be one of: IOS, TV_OS",
			deps:    true,
		},
		{
			name:    "reviews ratings rejects positional args",
			args:    []string{"reviews", "ratings", "--app", "123", "extra"},
			deps:    true,
			wantErr: `unexpected argument "extra"`,
		},
		{
			name:    "reviews ratings unsupported country",
			args:    []string{"reviews", "ratings", "--app", "123", "--country", "zz"},
			deps:    true,
			wantErr: "unsupported country code",
		},
		{
			name:    "apps public view unsupported country",
			args:    []string{"apps", "public", "view", "--app", "123", "--country", "zz"},
			wantErr: "unsupported country code",
			deps:    true,
		},
		{
			name:    "apps public view signed app id",
			args:    []string{"apps", "public", "view", "--app", "-123"},
			wantErr: "--app must be a numeric App Store app ID",
			deps:    true,
		},
		{
			name:    "subscriptions offer-codes create non-free-trial without prices",
			args:    []string{"subscriptions", "offers", "offer-codes", "create", "--subscription-id", "SUB_ID", "--name", "Spring", "--offer-eligibility", "STACK_WITH_INTRO_OFFERS", "--customer-eligibilities", "NEW", "--offer-duration", "ONE_MONTH", "--offer-mode", "PAY_AS_YOU_GO", "--number-of-periods", "1"},
			wantErr: "--prices is required",
			deps:    true,
		},
		{
			name:    "subscriptions offer-codes create free-trial without prices",
			args:    []string{"subscriptions", "offers", "offer-codes", "create", "--subscription-id", "SUB_ID", "--name", "Spring", "--offer-eligibility", "STACK_WITH_INTRO_OFFERS", "--customer-eligibilities", "NEW", "--offer-duration", "ONE_MONTH", "--offer-mode", "FREE_TRIAL", "--number-of-periods", "1"},
			wantErr: "--prices is required",
			deps:    true,
		},
		{
			name:    "subscriptions offer-codes create free-trial with price point rejected",
			args:    []string{"subscriptions", "offers", "offer-codes", "create", "--subscription-id", "SUB_ID", "--name", "Spring", "--offer-eligibility", "STACK_WITH_INTRO_OFFERS", "--customer-eligibilities", "NEW", "--offer-duration", "ONE_MONTH", "--offer-mode", "FREE_TRIAL", "--number-of-periods", "1", "--prices", "USA:PRICE_ID"},
			wantErr: "--prices for FREE_TRIAL must use TERRITORY entries without price point IDs",
			deps:    true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stderr string
			if test.deps {
				var code int
				_, stderr, code = runWithDeps(t, nil, test.args...)
				if code != cmd.ExitUsage {
					t.Fatalf("expected exit code %d, got %d", cmd.ExitUsage, code)
				}
			} else {
				_, stderr = captureOutput(t, func() {
					code := cmd.Run(test.args, "1.0.0")
					if code != cmd.ExitUsage {
						t.Fatalf("expected exit code %d, got %d", cmd.ExitUsage, code)
					}
				})
			}
			if !strings.Contains(stderr, test.wantErr) {
				t.Fatalf("expected stderr to contain %q, got %q", test.wantErr, stderr)
			}
		})
	}
}
