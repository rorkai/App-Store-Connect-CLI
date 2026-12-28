package web

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestWebAnalyticsSubcommandsResolveSessionBeforeTimeoutContext(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() {
		resolveSessionFn = origResolveSession
	})

	resolveErr := errors.New("stop before network call")
	tests := []struct {
		name  string
		build func(*shared.Deps) *ffcli.Command
		args  []string
	}{
		{
			name:  "sources",
			build: newWebAnalyticsSourcesCommand,
			args: []string{
				"--apple-id", "user@example.com",
				"--app", "app-1",
				"--start", "2025-12-24",
				"--end", "2026-03-23",
			},
		},
		{
			name:  "product-pages",
			build: newWebAnalyticsProductPagesCommand,
			args: []string{
				"--apple-id", "user@example.com",
				"--app", "app-1",
			},
		},
		{
			name:  "experiments list",
			build: newWebAnalyticsExperimentsListCommand,
			args:  []string{"--apple-id", "user@example.com", "--app", "123456789"},
		},
		{
			name:  "experiment results",
			build: newWebAnalyticsExperimentResultsCommand,
			args:  []string{"--apple-id", "user@example.com", "--experiment", "11111111-1111-1111-1111-111111111111"},
		},
		{
			name:  "in-app-events",
			build: newWebAnalyticsInAppEventsCommand,
			args: []string{
				"--apple-id", "user@example.com",
				"--app", "app-1",
				"--start", "2025-12-24",
				"--end", "2026-03-23",
			},
		},
		{
			name:  "app-clips",
			build: newWebAnalyticsAppClipsCommand,
			args: []string{
				"--apple-id", "user@example.com",
				"--app", "app-1",
			},
		},
		{
			name:  "campaigns",
			build: newWebAnalyticsCampaignsCommand,
			args: []string{
				"--apple-id", "user@example.com",
				"--app", "app-1",
				"--start", "2025-12-24",
				"--end", "2026-03-23",
			},
		},
		{
			name:  "sales",
			build: newWebAnalyticsSalesCommand,
			args: []string{
				"--apple-id", "user@example.com",
				"--app", "app-1",
				"--start", "2025-12-24",
				"--end", "2026-03-23",
			},
		},
		{
			name:  "overview",
			build: newWebAnalyticsOverviewCommand,
			args: []string{
				"--apple-id", "user@example.com",
				"--app", "app-1",
				"--start", "2025-12-24",
				"--end", "2026-03-23",
			},
		},
		{
			name:  "subscriptions",
			build: newWebAnalyticsSubscriptionsCommand,
			args: []string{
				"--apple-id", "user@example.com",
				"--app", "app-1",
				"--start", "2025-12-24",
				"--end", "2026-03-23",
			},
		},
		{
			name:  "offers",
			build: newWebAnalyticsOffersCommand,
			args: []string{
				"--apple-id", "user@example.com",
				"--app", "app-1",
			},
		},
		{
			name:  "metrics",
			build: newWebAnalyticsMetricsCommand,
			args: []string{
				"--apple-id", "user@example.com",
				"--app", "app-1",
				"--start", "2025-12-24",
				"--end", "2026-03-23",
				"--measures", "units,redownloads",
			},
		},
		{
			name:  "benchmarks",
			build: newWebAnalyticsBenchmarksCommand,
			args: []string{
				"--apple-id", "user@example.com",
				"--app", "app-1",
			},
		},
		{
			name:  "retention",
			build: newWebAnalyticsRetentionCommand,
			args: []string{
				"--apple-id", "user@example.com",
				"--app", "app-1",
				"--start", "2026-02-22",
				"--end", "2026-03-23",
			},
		},
		{
			name:  "cohorts",
			build: newWebAnalyticsCohortsCommand,
			args: []string{
				"--apple-id", "user@example.com",
				"--app", "app-1",
				"--start", "2025-12-24",
				"--end", "2026-03-23",
				"--measures", "cohort-download-to-paid-rate",
				"--periods", "d1,d7,d35",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hadDeadline := false
			resolveSessionFn = func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
				_, hadDeadline = ctx.Deadline()
				return nil, "", resolveErr
			}

			d, _, _ := newWebTestDeps()
			cmd := tt.build(d)
			if err := cmd.FlagSet.Parse(tt.args); err != nil {
				t.Fatalf("parse error: %v", err)
			}

			err := cmd.Exec(context.Background(), nil)
			if !errors.Is(err, resolveErr) {
				t.Fatalf("expected resolveErr, got %v", err)
			}
			if hadDeadline {
				t.Fatal("expected resolveSession to run before the request timeout context is created")
			}
		})
	}
}

func TestWebAnalyticsOverviewCommandOutputsJSON(t *testing.T) {
	origResolveSession := resolveSessionFn
	origGetOverview := getAnalyticsOverviewFn
	t.Cleanup(func() {
		resolveSessionFn = origResolveSession
		getAnalyticsOverviewFn = origGetOverview
	})

	resolveSessionFn = func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{Client: &http.Client{}}, "cache", nil
	}
	getAnalyticsOverviewFn = func(ctx context.Context, client *webcore.Client, appID, startDate, endDate string) (*webcore.AnalyticsOverview, error) {
		if appID != "app-1" || startDate != "2025-12-24" || endDate != "2026-03-23" {
			t.Fatalf("unexpected overview args: %q %q %q", appID, startDate, endDate)
		}
		return &webcore.AnalyticsOverview{
			AppID:     appID,
			StartDate: startDate,
			EndDate:   endDate,
			Acquisition: []webcore.AnalyticsMeasureResult{
				{Measure: "units", Total: floatPtr(94), PercentChange: floatPtr(0.093)},
			},
		}, nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := newWebAnalyticsOverviewCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--app", "app-1",
		"--start", "2025-12-24",
		"--end", "2026-03-23",
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	stdout, _ := runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})

	if !strings.Contains(stdout, "\"appId\":\"app-1\"") {
		t.Fatalf("expected appId in JSON output, got %q", stdout)
	}
	if !strings.Contains(stdout, "\"measure\":\"units\"") {
		t.Fatalf("expected units measure in JSON output, got %q", stdout)
	}
	if !strings.Contains(stdout, "\"total\":94") {
		t.Fatalf("expected total 94 in JSON output, got %q", stdout)
	}
}

func TestWebAnalyticsSubscriptionsCommandTableIncludesSummaryLabels(t *testing.T) {
	origResolveSession := resolveSessionFn
	origGetSubscriptions := getAnalyticsSubscriptionsSummaryFn
	t.Cleanup(func() {
		resolveSessionFn = origResolveSession
		getAnalyticsSubscriptionsSummaryFn = origGetSubscriptions
	})

	resolveSessionFn = func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{Client: &http.Client{}}, "cache", nil
	}
	getAnalyticsSubscriptionsSummaryFn = func(ctx context.Context, client *webcore.Client, appID, startDate, endDate string) (*webcore.AnalyticsSubscriptionsSummary, error) {
		return &webcore.AnalyticsSubscriptionsSummary{
			AppID:     appID,
			StartDate: startDate,
			EndDate:   endDate,
			Summary: []webcore.AnalyticsMeasureResult{
				{Measure: "subscription-state-plans-active", Total: floatPtr(4), PercentChange: floatPtr(3)},
				{Measure: "revenue-recurring", Total: floatPtr(6), PercentChange: floatPtr(0.2)},
			},
		}, nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := newWebAnalyticsSubscriptionsCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--app", "app-1",
		"--start", "2025-12-24",
		"--end", "2026-03-23",
		"--output", "table",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	stdout, _ := runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})

	if !strings.Contains(stdout, "Active Plans") {
		t.Fatalf("expected Active Plans label in table output, got %q", stdout)
	}
	if !strings.Contains(stdout, "Monthly Recurring Revenue") {
		t.Fatalf("expected Monthly Recurring Revenue label in table output, got %q", stdout)
	}
	if !strings.Contains(stdout, "Summary Cards") {
		t.Fatalf("expected Summary Cards section in table output, got %q", stdout)
	}
	if !strings.Contains(stdout, "Subscriptions\n-------------") {
		t.Fatalf("expected sectioned table heading in table output, got %q", stdout)
	}
	if !strings.Contains(stdout, "+300.0%") {
		t.Fatalf("expected ratio-based percent change in table output, got %q", stdout)
	}
}

func TestAnalyticsPercentChangeStringUsesRatioValues(t *testing.T) {
	if got := analyticsPercentChangeString(floatPtr(3)); got != "+300.0%" {
		t.Fatalf("expected ratio value to render as +300.0%%, got %q", got)
	}
	if got := analyticsPercentChangeString(floatPtr(0.093)); got != "+9.3%" {
		t.Fatalf("expected 0.093 ratio to render as +9.3%%, got %q", got)
	}
}

func TestWebAnalyticsOverviewCommandTableUsesSectionedLayout(t *testing.T) {
	origResolveSession := resolveSessionFn
	origGetOverview := getAnalyticsOverviewFn
	t.Cleanup(func() {
		resolveSessionFn = origResolveSession
		getAnalyticsOverviewFn = origGetOverview
	})

	resolveSessionFn = func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{Client: &http.Client{}}, "cache", nil
	}
	getAnalyticsOverviewFn = func(ctx context.Context, client *webcore.Client, appID, startDate, endDate string) (*webcore.AnalyticsOverview, error) {
		return &webcore.AnalyticsOverview{
			AppID:     appID,
			StartDate: startDate,
			EndDate:   endDate,
			Acquisition: []webcore.AnalyticsMeasureResult{
				{Measure: "units", Total: floatPtr(94), PreviousTotal: floatPtr(86), PercentChange: floatPtr(0.093)},
			},
			Sales: []webcore.AnalyticsMeasureResult{
				{Measure: "proceeds", Total: floatPtr(46), PreviousTotal: floatPtr(38), PercentChange: floatPtr(0.211)},
			},
		}, nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := newWebAnalyticsOverviewCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--app", "app-1",
		"--start", "2025-12-24",
		"--end", "2026-03-23",
		"--output", "table",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	stdout, _ := runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})

	if !strings.Contains(stdout, "Overview\n--------") {
		t.Fatalf("expected Overview section heading in table output, got %q", stdout)
	}
	if !strings.Contains(stdout, "Acquisition\n-----------") {
		t.Fatalf("expected Acquisition section heading in table output, got %q", stdout)
	}
	if !strings.Contains(stdout, "Sales\n-----") {
		t.Fatalf("expected Sales section heading in table output, got %q", stdout)
	}
}

func TestWebAnalyticsMetricsCommandRequiresMeasures(t *testing.T) {
	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := newWebAnalyticsMetricsCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--app", "app-1",
		"--start", "2025-12-24",
		"--end", "2026-03-23",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	_, stderr := runWithWebTestDeps(depsStdout, depsStderr, func() {
		err := cmd.Exec(context.Background(), nil)
		if !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("expected flag.ErrHelp, got %v", err)
		}
	})
	if !strings.Contains(stderr, "--measures is required") {
		t.Fatalf("unexpected stderr: %q", stderr)
	}
}

func TestWebAnalyticsMetricsCommandOutputsJSON(t *testing.T) {
	origResolveSession := resolveSessionFn
	origGetMeasures := getAnalyticsMeasuresFn
	t.Cleanup(func() {
		resolveSessionFn = origResolveSession
		getAnalyticsMeasuresFn = origGetMeasures
	})

	resolveSessionFn = func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{Client: &http.Client{}}, "cache", nil
	}
	getAnalyticsMeasuresFn = func(ctx context.Context, client *webcore.Client, req webcore.AnalyticsMeasuresRequest) (*webcore.AnalyticsMeasuresResponse, error) {
		if req.AppID != "app-1" || len(req.Measures) != 2 {
			t.Fatalf("unexpected metrics request: %#v", req)
		}
		return &webcore.AnalyticsMeasuresResponse{
			Size: 2,
			Results: []webcore.AnalyticsMeasureResult{
				{Measure: "units", Total: floatPtr(94)},
				{Measure: "redownloads", Total: floatPtr(32)},
			},
		}, nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := newWebAnalyticsMetricsCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--app", "app-1",
		"--start", "2025-12-24",
		"--end", "2026-03-23",
		"--measures", "units,redownloads",
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	stdout, _ := runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})

	if !strings.Contains(stdout, "\"measure\":\"units\"") || !strings.Contains(stdout, "\"measure\":\"redownloads\"") {
		t.Fatalf("expected measures in JSON output, got %q", stdout)
	}
	if strings.Contains(stdout, "dimensionFilters") {
		t.Fatalf("expected unfiltered JSON output to omit dimensionFilters, got %q", stdout)
	}
}

func TestWebAnalyticsMetricsRejectedQueryNamesTheProblem(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() { resolveSessionFn = origResolveSession })

	const settings = `{
		"measures": [{"key": "units"}, {"key": "crashes"}],
		"dimensions": [{"key": "campaignId"}],
		"configuration": {"dataStartDate": "2015-04-01T00:00:00Z", "dataEndDate": "2026-03-22T17:00:00-07:00"}
	}`
	for _, test := range []struct {
		name     string
		status   int
		settings string
		args     []string
		want     []string
		wantJSON []string
		notWant  []string
	}{
		{
			name: "unlisted measure and dimension", status: 400, settings: settings,
			args:     []string{"--start", "2025-12-24", "--end", "2026-03-23", "--measures", "units,crashes,eventOpens,downloads", "--filter", "inAppEvent=a", "--filter", "country=US"},
			want:     []string{"Possible reasons: --measures downloads is not a measure Apple lists", "--filter country is not a dimension Apple lists", "redownloads"},
			wantJSON: []string{"Possible reasons: --measures has a key", "--filter has a dimension", "redownloads"},
			notWant:  []string{"inAppEvent,country", "--end 2026", "--start 2025", "--frequency month"},
		},
		{
			name: "dates and frequency", status: 452, settings: settings,
			args:     []string{"--start", "2015-01-01", "--end", "2026-03-24", "--measures", "revenue-recurring"},
			want:     []string{"--start 2015-01-01 is before 2015-04-01", "--end 2026-03-24 is after 2026-03-23", "revenue-recurring needs --frequency month"},
			wantJSON: []string{"--start is before", "--end is after", "revenue-recurring needs --frequency month"},
			notWant:  []string{"Apple lists"},
		},
		{
			name: "first and last day of the data", status: 400,
			settings: `{"measures": [{"key": "units"}], "configuration": {"dataStartDate": "2025-01-01T08:00:00Z", "dataEndDate": "2026-03-22T17:00:00-07:00"}}`,
			args:     []string{"--start", "2025-01-01", "--end", "2026-03-23", "--measures", "units"},
			want:     []string{"Known --measures keys include"},
			notWant:  []string{"Possible reasons"},
		},
		{
			name: "settings unavailable", status: 400,
			args:     []string{"--start", "2025-12-24", "--end", "2026-03-23", "--measures", "downloads"},
			want:     []string{"Known --measures keys include", "--frequency"},
			wantJSON: []string{"Known --measures keys include", "--frequency"},
			notWant:  []string{"Possible reasons"},
		},
		{
			name: "server error", status: 500, settings: settings,
			args:    []string{"--start", "2025-12-24", "--end", "2026-03-23", "--measures", "downloads"},
			notWant: []string{"--measures"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			resolveSessionFn = func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
				return &webcore.AuthSession{Client: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					status, body := test.status, `{}`
					if req.URL.Path == "/analytics/api/v1/settings/all" {
						status, body = http.StatusOK, test.settings
						if body == "" {
							status = http.StatusForbidden
						}
					} else if sent, _ := io.ReadAll(req.Body); strings.Contains(string(sent), `"downloads"`) != strings.Contains(strings.Join(test.args, " "), "downloads") {
						t.Errorf("sent %s, want the unlisted measure passed to Apple", sent)
					}
					return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
				})}}, "cache", nil
			}
			d, depsStdout, depsStderr := newWebTestDeps()
			cmd := newWebAnalyticsMetricsCommand(d)
			if err := cmd.FlagSet.Parse(append([]string{"--app", "app-1"}, test.args...)); err != nil {
				t.Fatal(err)
			}
			var err error
			runWithWebTestDeps(depsStdout, depsStderr, func() { err = cmd.Exec(context.Background(), nil) })
			if apiErr, ok := errors.AsType[*webcore.APIError](err); !ok || apiErr.Status != test.status {
				t.Fatalf("err = %v, want status %d", err, test.status)
			}
			text, jsonHint := errfmt.FormatStderr(err), shared.JSONRecoveryHint(err)
			for _, want := range test.want {
				if !strings.Contains(text, want) {
					t.Errorf("text = %q, want %q", text, want)
				}
			}
			for _, want := range test.wantJSON {
				if !strings.Contains(jsonHint, want) {
					t.Errorf("JSON hint = %q, want %q", jsonHint, want)
				}
			}
			for _, notWant := range test.notWant {
				if strings.Contains(text+jsonHint, notWant) {
					t.Errorf("text = %q, JSON hint = %q, do not want %q", text, jsonHint, notWant)
				}
			}
			if strings.Contains(jsonHint, "downloads is") || strings.Contains(jsonHint, "country") {
				t.Errorf("JSON hint = %q holds an invocation value", jsonHint)
			}
		})
	}
}

func TestWebAnalyticsMetricsCommandPassesDimensionFilters(t *testing.T) {
	origResolveSession := resolveSessionFn
	origGetMeasures := getAnalyticsMeasuresFn
	t.Cleanup(func() {
		resolveSessionFn = origResolveSession
		getAnalyticsMeasuresFn = origGetMeasures
	})

	resolveSessionFn = func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
		return &webcore.AuthSession{Client: &http.Client{}}, "cache", nil
	}

	var gotReq webcore.AnalyticsMeasuresRequest
	getAnalyticsMeasuresFn = func(ctx context.Context, client *webcore.Client, req webcore.AnalyticsMeasuresRequest) (*webcore.AnalyticsMeasuresResponse, error) {
		gotReq = req
		return &webcore.AnalyticsMeasuresResponse{
			Size: 2,
			Results: []webcore.AnalyticsMeasureResult{
				{Measure: "iap", Total: floatPtr(12)},
				{Measure: "proceeds", Total: floatPtr(84.5)},
			},
		}, nil
	}

	d, depsStdout, depsStderr := newWebTestDeps()
	cmd := newWebAnalyticsMetricsCommand(d)
	if err := cmd.FlagSet.Parse([]string{
		"--app", "app-1",
		"--start", "2025-12-24",
		"--end", "2026-03-23",
		"--measures", "iap,proceeds",
		"--frequency", "day",
		"--filter", "productPage=page-1",
		"--filter", "campaignId=tok=1,2",
		"--filter", "productPage=page-2",
		"--filter", "productPage=page-1",
		"--output", "json",
	}); err != nil {
		t.Fatalf("parse error: %v", err)
	}

	stdout, _ := runWithWebTestDeps(depsStdout, depsStderr, func() {
		if err := cmd.Exec(context.Background(), nil); err != nil {
			t.Fatalf("exec error: %v", err)
		}
	})

	wantFilters := []webcore.AnalyticsDimensionFilter{
		{"dimensionKey": "productPage", "optionKeys": []string{"page-1", "page-2"}},
		{"dimensionKey": "campaignId", "optionKeys": []string{"tok=1,2"}},
	}
	if !reflect.DeepEqual(gotReq.DimensionFilters, wantFilters) {
		t.Fatalf("DimensionFilters = %#v, want %#v", gotReq.DimensionFilters, wantFilters)
	}

	var decoded struct {
		DimensionFilters []map[string]any `json:"dimensionFilters"`
	}
	if err := json.Unmarshal([]byte(stdout), &decoded); err != nil {
		t.Fatalf("json.Unmarshal stdout error: %v (stdout=%q)", err, stdout)
	}
	if len(decoded.DimensionFilters) != 2 {
		t.Fatalf("expected 2 dimensionFilters in JSON output, got %#v", decoded.DimensionFilters)
	}
	if decoded.DimensionFilters[0]["dimensionKey"] != "productPage" || decoded.DimensionFilters[1]["dimensionKey"] != "campaignId" {
		t.Fatalf("unexpected dimensionFilters in JSON output: %#v", decoded.DimensionFilters)
	}
}

func TestWebAnalyticsMetricsCommandRejectsMalformedFilterBeforeSession(t *testing.T) {
	origResolveSession := resolveSessionFn
	t.Cleanup(func() {
		resolveSessionFn = origResolveSession
	})
	resolveSessionFn = func(ctx context.Context, appleID, password, twoFactorCode string) (*webcore.AuthSession, string, error) {
		t.Fatal("resolveSession should not run when --filter is malformed")
		return nil, "", nil
	}

	for _, raw := range []string{"productPage", "=page-1", "productPage=", "   =   ", "--provider-id=123", "-x=1"} {
		t.Run(raw, func(t *testing.T) {
			d, depsStdout, depsStderr := newWebTestDeps()
			cmd := newWebAnalyticsMetricsCommand(d)
			if err := cmd.FlagSet.Parse([]string{
				"--app", "app-1",
				"--start", "2025-12-24",
				"--end", "2026-03-23",
				"--measures", "iap",
				"--filter", raw,
			}); err != nil {
				t.Fatalf("parse error: %v", err)
			}

			_, stderr := runWithWebTestDeps(depsStdout, depsStderr, func() {
				err := cmd.Exec(context.Background(), nil)
				if !errors.Is(err, flag.ErrHelp) {
					t.Fatalf("expected flag.ErrHelp, got %v", err)
				}
			})
			if !strings.Contains(stderr, "--filter") {
				t.Fatalf("expected --filter in stderr, got %q", stderr)
			}
		})
	}
}

func TestSortedAnalyticsPeriodsCoversExtendedPeriods(t *testing.T) {
	values := map[string]*float64{
		"d90":  floatPtr(1),
		"d14":  floatPtr(1),
		"d180": floatPtr(1),
		"d35":  floatPtr(1),
		"d7":   floatPtr(1),
		"m2":   floatPtr(1),
		"m12":  floatPtr(1),
		"m9":   floatPtr(1),
		"m1":   floatPtr(1),
	}

	got := strings.Join(sortedAnalyticsPeriods(values), ",")
	want := "d7,d14,d35,d90,d180,m1,m2,m9,m12"
	if got != want {
		t.Fatalf("unexpected sorted periods: got %q want %q", got, want)
	}
}

func floatPtr(v float64) *float64 {
	return &v
}
