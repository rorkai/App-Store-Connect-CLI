package cmdtest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestSubscriptionsOfferCodesCreateNormalizesValuesAndBuildsPayload(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.POST("/v1/subscriptionOfferCodes").JSONBody(`{"data":{"type":"subscriptionOfferCodes","attributes":{"name":"Spring Promo","offerEligibility":"REPLACE_INTRO_OFFERS","customerEligibilities":["NEW","EXISTING"],"duration":"ONE_MONTH","offerMode":"PAY_AS_YOU_GO","numberOfPeriods":2,"autoRenewEnabled":true},"relationships":{"subscription":{"data":{"type":"subscriptions","id":"8000000001"}},"prices":{"data":[{"type":"subscriptionOfferCodePrices","id":"${local-price-1}"}]}}},"included":[{"type":"subscriptionOfferCodePrices","id":"${local-price-1}","relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-us"}}}}]}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"subscriptionOfferCodes","id":"sub-offer-1","attributes":{"name":"Spring Promo","active":true}}}`))

	stdout, stderr, err := runCommand(t, []string{
		"subscriptions", "offers", "offer-codes", "create",
		"--subscription-id", "8000000001",
		"--name", "Spring Promo",
		"--offer-eligibility", "replace_intro_offers",
		"--customer-eligibilities", "new,existing",
		"--offer-duration", "one_month",
		"--offer-mode", "pay_as_you_go",
		"--number-of-periods", "2",
		"--prices", "usa:pp-us",
		"--auto-renew-enabled", "true",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var out struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout: %s", err, stdout)
	}
	if out.Data.ID != "sub-offer-1" {
		t.Fatalf("expected created offer code id sub-offer-1, got %q", out.Data.ID)
	}
}

func TestSubscriptionsOfferCodesCreateFreeTrialIncludesTerritoryOnlyPrice(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.POST("/v1/subscriptionOfferCodes").JSONBody(`{"data":{"type":"subscriptionOfferCodes","attributes":{"name":"One Year Free","offerEligibility":"STACK_WITH_INTRO_OFFERS","customerEligibilities":["NEW"],"duration":"ONE_YEAR","offerMode":"FREE_TRIAL","numberOfPeriods":1},"relationships":{"subscription":{"data":{"type":"subscriptions","id":"8000000001"}},"prices":{"data":[{"type":"subscriptionOfferCodePrices","id":"${local-price-1}"}]}}},"included":[{"type":"subscriptionOfferCodePrices","id":"${local-price-1}","relationships":{"territory":{"data":{"type":"territories","id":"DEU"}}}}]}`),
		asctest.JSON(http.StatusCreated, `{"data":{"type":"subscriptionOfferCodes","id":"sub-offer-ft-1","attributes":{"name":"One Year Free","active":true}}}`))

	stdout, stderr, err := runCommand(t, []string{
		"subscriptions", "offers", "offer-codes", "create",
		"--subscription-id", "8000000001",
		"--name", "One Year Free",
		"--offer-eligibility", "stack_with_intro_offers",
		"--customer-eligibilities", "new",
		"--offer-duration", "one_year",
		"--offer-mode", "free_trial",
		"--number-of-periods", "1",
		"--prices", "de",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}

	var out struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("unmarshal output: %v\nstdout: %s", err, stdout)
	}
	if out.Data.ID != "sub-offer-ft-1" {
		t.Fatalf("expected created offer code id sub-offer-ft-1, got %q", out.Data.ID)
	}
}

func TestSubscriptionsOfferCodesCreateRequiresPrices(t *testing.T) {
	tests := []struct {
		name      string
		offerMode string
	}{
		{"pay_as_you_go", "pay_as_you_go"},
		{"pay_up_front", "pay_up_front"},
		{"free_trial", "free_trial"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			var runErr error
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse([]string{
					"subscriptions", "offers", "offer-codes", "create",
					"--subscription-id", "8000000001",
					"--name", "Spring Promo",
					"--offer-eligibility", "stack_with_intro_offers",
					"--customer-eligibilities", "new",
					"--offer-duration", "one_month",
					"--offer-mode", test.offerMode,
					"--number-of-periods", "1",
				}); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				runErr = root.Run(context.Background())
			})

			if runErr == nil {
				t.Fatal("expected error, got nil")
			}
			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected flag.ErrHelp, got %v", runErr)
			}
			if !strings.Contains(stderr, "--prices is required") {
				t.Fatalf("expected --prices is required in stderr, got %q", stderr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
		})
	}
}

func TestSubscriptionsOfferCodesCreateReturnsCreateFailure(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.POST("/v1/subscriptionOfferCodes").JSONBody(`{"data":{"type":"subscriptionOfferCodes","attributes":{"name":"Spring Promo","offerEligibility":"REPLACE_INTRO_OFFERS","customerEligibilities":["NEW"],"duration":"ONE_MONTH","offerMode":"PAY_AS_YOU_GO","numberOfPeriods":1},"relationships":{"subscription":{"data":{"type":"subscriptions","id":"8000000001"}},"prices":{"data":[{"type":"subscriptionOfferCodePrices","id":"${local-price-1}"}]}}},"included":[{"type":"subscriptionOfferCodePrices","id":"${local-price-1}","relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-us"}}}}]}`),
		asctest.JSON(http.StatusUnprocessableEntity, `{"errors":[{"status":"422","title":"Unprocessable Entity","detail":"invalid offer settings"}]}`))

	stdout, _, runErr := runCommand(t, []string{
		"subscriptions", "offers", "offer-codes", "create",
		"--subscription-id", "8000000001",
		"--name", "Spring Promo",
		"--offer-eligibility", "replace_intro_offers",
		"--customer-eligibilities", "new",
		"--offer-duration", "one_month",
		"--offer-mode", "pay_as_you_go",
		"--number-of-periods", "1",
		"--prices", "usa:pp-us",
	})

	if runErr == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(runErr.Error(), "subscriptions offers offer-codes create: failed to create") {
		t.Fatalf("expected create failure, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
}

func TestSubscriptionsOfferCodesListPaginateReturnsSecondPageFailure(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	const nextURL = "https://api.appstoreconnect.apple.com/v1/subscriptions/8000000001/offerCodes?cursor=AQ&limit=200"

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/offerCodes", "limit=200"),
		asctest.JSON(http.StatusOK, `{
			"data":[{"type":"subscriptionOfferCodes","id":"code-1"}],
			"links":{"next":"`+nextURL+`"}
		}`))
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/offerCodes", "cursor=AQ", "limit=200"),
		asctest.JSON(http.StatusInternalServerError, `{"errors":[{"status":"500","title":"Server Error","detail":"page 2 failed"}]}`))

	stdout, _, runErr := runCommand(t, []string{
		"subscriptions", "offers", "offer-codes", "list",
		"--subscription-id", "8000000001",
		"--paginate",
	})

	if runErr == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(runErr.Error(), "subscriptions offers offer-codes list: page 2:") {
		t.Fatalf("expected paginated page 2 error context, got %v", runErr)
	}
	if stdout != "" {
		t.Fatalf("expected empty stdout, got %q", stdout)
	}
}

func TestSubscriptionsOfferCodesListRejectsInvalidNextURL(t *testing.T) {
	tests := []struct {
		name    string
		next    string
		wantErr string
	}{
		{
			name:    "invalid host",
			next:    "https://example.com/v1/subscriptions/8000000001/offerCodes?cursor=AQ",
			wantErr: "subscriptions offers offer-codes list: --next must be an App Store Connect URL",
		},
		{
			name:    "malformed URL",
			next:    "https://api.appstoreconnect.apple.com/%zz",
			wantErr: "subscriptions offers offer-codes list: --next must be a valid URL:",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root := RootCommand("1.2.3")
			root.FlagSet.SetOutput(io.Discard)

			var runErr error
			stdout, stderr := captureOutput(t, func() {
				if err := root.Parse([]string{
					"subscriptions", "offers", "offer-codes", "list",
					"--next", test.next,
				}); err != nil {
					t.Fatalf("parse error: %v", err)
				}
				runErr = root.Run(context.Background())
			})

			if !errors.Is(runErr, flag.ErrHelp) {
				t.Fatalf("expected flag.ErrHelp, got %v", runErr)
			}
			if !strings.Contains(runErr.Error(), test.wantErr) {
				t.Fatalf("expected error %q, got %v", test.wantErr, runErr)
			}
			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, "Error: "+test.wantErr) {
				t.Fatalf("expected stderr to contain %q, got %q", "Error: "+test.wantErr, stderr)
			}
		})
	}
}

func TestSubscriptionsOfferCodesListPaginateFromNextWithoutSubscription(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	const firstURL = "https://api.appstoreconnect.apple.com/v1/subscriptions/8000000001/offerCodes?cursor=AQ&limit=200"
	const secondURL = "https://api.appstoreconnect.apple.com/v1/subscriptions/8000000001/offerCodes?cursor=BQ&limit=200"

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/offerCodes", "cursor=AQ", "limit=200"),
		asctest.JSON(http.StatusOK, `{
			"data":[{"type":"subscriptionOfferCodes","id":"sub-code-next-1"}],
			"links":{"next":"`+secondURL+`"}
		}`))
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/offerCodes", "cursor=BQ", "limit=200"),
		asctest.JSON(http.StatusOK, `{
			"data":[{"type":"subscriptionOfferCodes","id":"sub-code-next-2"}],
			"links":{"next":""}
		}`))

	stdout, stderr, err := runCommand(t, []string{"subscriptions", "offers", "offer-codes", "list", "--paginate", "--next", firstURL})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, `"id":"sub-code-next-1"`) || !strings.Contains(stdout, `"id":"sub-code-next-2"`) {
		t.Fatalf("expected both paginated subscription offer codes in output, got %q", stdout)
	}
}

func TestSubscriptionsOfferCodesListTableOutput(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/offerCodes"),
		asctest.JSON(http.StatusOK, `{
			"data":[{"type":"subscriptionOfferCodes","id":"sub-code-table-1","attributes":{"name":"Spring","offerEligibility":"REPLACE_INTRO_OFFERS","customerEligibilities":["NEW","EXISTING"],"duration":"ONE_MONTH","offerMode":"FREE_TRIAL","numberOfPeriods":1,"active":true,"totalNumberOfCodes":500,"productionCodeCount":300,"sandboxCodeCount":200}}],
			"links":{"next":""}
		}`))

	stdout, stderr, err := runCommand(t, []string{
		"subscriptions", "offers", "offer-codes", "list",
		"--subscription-id", "8000000001",
		"--output", "table",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if strings.Contains(stdout, `"data"`) {
		t.Fatalf("expected table output, got JSON: %q", stdout)
	}
	for _, want := range []string{"ID", "Name", "Customer Eligibilities", "sub-code-table-1", "Spring", "NEW, EXISTING", "500"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("expected table output to contain %q, got %q", want, stdout)
		}
	}
	for _, want := range []string{
		"Follow-up commands",
		`asc subscriptions offers offer-codes one-time-codes list --offer-code-id "sub-code-table-1"`,
		`asc subscriptions offers offer-codes values --batch-id "ONE_TIME_USE_CODE_ID" --output "./offer-codes.csv" --format csv`,
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("expected table output to contain follow-up hint %q, got %q", want, stdout)
		}
	}
}

func TestSubscriptionsOfferCodesListMarkdownOutput(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/offerCodes"),
		asctest.JSON(http.StatusOK, `{
			"data":[{"type":"subscriptionOfferCodes","id":"sub-code-md-1","attributes":{"name":"Spring","active":true}}],
			"links":{"next":""}
		}`))

	stdout, stderr, err := runCommand(t, []string{
		"subscriptions", "offers", "offer-codes", "list",
		"--subscription-id", "8000000001",
		"--output", "markdown",
	})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}

	if stderr != "" {
		t.Fatalf("expected empty stderr, got %q", stderr)
	}
	if !strings.Contains(stdout, "sub-code-md-1") {
		t.Fatalf("expected markdown output to contain offer code id, got %q", stdout)
	}
	if strings.Contains(stdout, "Follow-up commands") {
		t.Fatalf("expected markdown output without follow-up hints, got %q", stdout)
	}
}

func offerCodeAllTerritoriesRegistry(t *testing.T, territories ...string) *asctest.Registry {
	t.Helper()
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	reg := asctest.NewRegistry(t)
	reg.Install()
	data := make([]string, 0, len(territories))
	for _, territory := range territories {
		data = append(data, `{"type":"territories","id":"`+territory+`"}`)
	}
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/subscriptionAvailability"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"availability-1"}}`))
	reg.Register(asctest.GET("/v1/subscriptionAvailabilities/availability-1/availableTerritories", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[`+strings.Join(data, ",")+`],"links":{}}`))
	return reg
}

func registerOfferCodeEqualPrices(reg *asctest.Registry) {
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/pricePoints", "filter[territory]=ITA", "limit=8000"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"subscriptionPricePoints","id":"pp-it","attributes":{"customerPrice":"4.79"}}],"links":{}}`))
	reg.Register(asctest.GET("/v1/subscriptionPricePoints/pp-it/equalizations", "include=territory", "fields[subscriptionPricePoints]=customerPrice,territory", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[
			{"type":"subscriptionPricePoints","id":"pp-us","attributes":{"customerPrice":"4.99"},"relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}},
			{"type":"subscriptionPricePoints","id":"pp-jp","attributes":{"customerPrice":"800"},"relationships":{"territory":{"data":{"type":"territories","id":"JPN"}}}}
		],"links":{}}`))
}

func offerCodeAllTerritoriesArgs(mode string, extra ...string) []string {
	return append([]string{
		"subscriptions", "offers", "offer-codes", "create",
		"--subscription-id", "8000000001", "--name", "Spring",
		"--offer-eligibility", "STACK_WITH_INTRO_OFFERS", "--customer-eligibilities", "NEW",
		"--offer-duration", "ONE_MONTH", "--offer-mode", mode, "--number-of-periods", "1",
		"--all-territories", "--output", "json",
	}, extra...)
}

func TestSubscriptionsOfferCodesCreateAllTerritories(t *testing.T) {
	tests := []struct {
		name     string
		mode     string
		extra    []string
		included string
	}{
		{
			name: "free trial", mode: "FREE_TRIAL",
			included: `[{"type":"subscriptionOfferCodePrices","id":"${local-price-1}","relationships":{"territory":{"data":{"type":"territories","id":"ITA"}}}},
				{"type":"subscriptionOfferCodePrices","id":"${local-price-2}","relationships":{"territory":{"data":{"type":"territories","id":"USA"}}}}]`,
		},
		{
			name: "paid", mode: "PAY_AS_YOU_GO", extra: []string{"--price", "4.79", "--price-territory", "Italy"},
			included: `[{"type":"subscriptionOfferCodePrices","id":"${local-price-1}","relationships":{"territory":{"data":{"type":"territories","id":"ITA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-it"}}}},
				{"type":"subscriptionOfferCodePrices","id":"${local-price-2}","relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-us"}}}}]`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := offerCodeAllTerritoriesRegistry(t, "USA", "ITA")
			if len(test.extra) > 0 {
				registerOfferCodeEqualPrices(reg)
			}
			reg.Register(asctest.POST("/v1/subscriptionOfferCodes").JSONBody(`{"data":{"type":"subscriptionOfferCodes","attributes":{"name":"Spring","offerEligibility":"STACK_WITH_INTRO_OFFERS","customerEligibilities":["NEW"],"duration":"ONE_MONTH","offerMode":"`+test.mode+`","numberOfPeriods":1},"relationships":{"subscription":{"data":{"type":"subscriptions","id":"8000000001"}},"prices":{"data":[{"type":"subscriptionOfferCodePrices","id":"${local-price-1}"},{"type":"subscriptionOfferCodePrices","id":"${local-price-2}"}]}}},"included":`+test.included+`}`),
				asctest.JSON(http.StatusCreated, `{"data":{"type":"subscriptionOfferCodes","id":"offer-1","attributes":{"name":"Spring"}}}`))
			stdout, stderr, err := runCommand(t, offerCodeAllTerritoriesArgs(test.mode, test.extra...))
			if err != nil || stderr != "" || !strings.Contains(stdout, "offer-1") {
				t.Fatalf("stdout %q, stderr %q, error %v", stdout, stderr, err)
			}
		})
	}
}

func TestSubscriptionsOfferCodesCreateAllTerritoriesNamesTerritoriesWithoutPrice(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		reg := offerCodeAllTerritoriesRegistry(t, "USA", "ITA", "XKS")
		registerOfferCodeEqualPrices(reg)
		_, _, err := runCommand(t, offerCodeAllTerritoriesArgs("PAY_AS_YOU_GO", "--price", "4.79", "--price-territory", "ITA"))
		if err == nil || !strings.Contains(err.Error(), "nothing was created, because Apple lists no equal price for XKS") {
			t.Fatalf("expected the missing territory in the error, got %v", err)
		}
	})
	t.Run("dry run", func(t *testing.T) {
		reg := offerCodeAllTerritoriesRegistry(t, "USA", "ITA", "XKS")
		registerOfferCodeEqualPrices(reg)
		stdout, _, err := runCommand(t, offerCodeAllTerritoriesArgs("PAY_AS_YOU_GO", "--price", "4.790", "--price-territory", "ITA", "--dry-run"))
		if err != nil {
			t.Fatalf("dry run error: %v", err)
		}
		want := `{"subscriptionId":"8000000001","name":"Spring","offerMode":"PAY_AS_YOU_GO","dryRun":true,"allTerritories":true,"total":2,"prices":[{"territory":"ITA","customerPrice":"4.79","pricePointId":"pp-it"},{"territory":"USA","customerPrice":"4.99","pricePointId":"pp-us"}],"missingTerritories":["XKS"]}`
		assertJSONDocumentEqual(t, []byte(stdout), []byte(want))
	})
}

func TestSubscriptionsOfferCodesCreateAllTerritoriesRefusesIncompleteAvailability(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/subscriptions/8000000001/subscriptionAvailability"),
		asctest.JSON(http.StatusOK, `{"data":{"type":"subscriptionAvailabilities","id":"availability-1"}}`))
	reg.Register(asctest.GET("/v1/subscriptionAvailabilities/availability-1/availableTerritories", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"territories","id":"USA"},{"type":"territories","id":"ITA"}],"links":{},"meta":{"paging":{"total":3,"limit":200}}}`))
	_, _, err := runCommand(t, offerCodeAllTerritoriesArgs("FREE_TRIAL"))
	if err == nil || !strings.Contains(err.Error(), "received 2 of 3") {
		t.Fatalf("error = %v, want a refusal before the write", err)
	}
}

func TestSubscriptionsOfferCodesCreateRefusesConflictingPriceSelectors(t *testing.T) {
	asctest.NewRegistry(t).Install()
	for _, test := range []struct {
		mode    string
		extra   []string
		wantErr string
	}{
		{"FREE_TRIAL", []string{"--prices", "US"}, "--prices and --all-territories are mutually exclusive"},
		{"FREE_TRIAL", []string{"--price", "1.99"}, "--price cannot be used with --offer-mode FREE_TRIAL"},
		{"PAY_UP_FRONT", nil, "--price is required with --all-territories when --offer-mode is PAY_UP_FRONT"},
		{"PAY_UP_FRONT", []string{"--price", "1.99"}, "--price-territory is required with --price"},
		{"PAY_UP_FRONT", []string{"--price", "1.99", "--price-territory", "US", "--all-territories=false"}, "--price requires --all-territories"},
	} {
		_, stderr, err := runCommand(t, offerCodeAllTerritoriesArgs(test.mode, test.extra...))
		if err == nil || !strings.Contains(stderr, test.wantErr) {
			t.Errorf("%v: stderr %q, error %v; want %q", test.extra, stderr, err, test.wantErr)
		}
	}
}

func TestSubscriptionsOfferCodePricesTableShowsTerritoryAndPrice(t *testing.T) {
	setupAuth(t)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))

	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/subscriptionOfferCodes/code-1/prices", "include=territory,subscriptionPricePoint", "filter[territory]=USA,DEU"),
		asctest.JSON(http.StatusOK, `{"data":[
			{"type":"subscriptionOfferCodePrices","id":"price-us","relationships":{"territory":{"data":{"type":"territories","id":"USA"}},"subscriptionPricePoint":{"data":{"type":"subscriptionPricePoints","id":"pp-us"}}}},
			{"type":"subscriptionOfferCodePrices","id":"price-de","relationships":{"territory":{"data":{"type":"territories","id":"DEU"}}}}
		],"included":[
			{"type":"territories","id":"USA","attributes":{"currency":"USD"}},
			{"type":"territories","id":"DEU","attributes":{"currency":"EUR"}},
			{"type":"subscriptionPricePoints","id":"pp-us","attributes":{"customerPrice":"39.99"}}
		],"links":{"self":"https://api.appstoreconnect.apple.com/v1/subscriptionOfferCodes/code-1/prices"}}`))

	stdout, stderr, err := runCommand(t, []string{
		"subscriptions", "offers", "offer-codes", "prices",
		"--offer-code-id", "code-1", "--territory", "US,Germany", "--output", "markdown",
	})
	if err != nil || stderr != "" {
		t.Fatalf("run error: %v, stderr %q", err, stderr)
	}
	rows := strings.Join(strings.Fields(stdout), " ")
	for _, want := range []string{"| price-us | USA | pp-us | 39.99 | USD |", "| price-de | DEU | | | EUR |"} {
		if !strings.Contains(rows, want) {
			t.Fatalf("expected row %q in %q", want, stdout)
		}
	}
}
