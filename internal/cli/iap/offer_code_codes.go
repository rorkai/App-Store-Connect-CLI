package iap

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/offercodes"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newIAPOfferCodesCustomCodesCommand returns the custom codes command group.
func newIAPOfferCodesCustomCodesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "offer-codes custom-codes",
		Name:        "custom-codes",
		ShortUsage:  "asc iap offer-codes custom-codes <subcommand> [flags]",
		ShortHelp:   "Manage custom codes for in-app purchase offer codes.",
		LongHelp: `Manage custom codes for in-app purchase offer codes.

Examples:
  asc iap offer-codes custom-codes list --offer-code-id "OFFER_CODE_ID"
  asc iap offer-codes custom-codes view --custom-code-id "CUSTOM_CODE_ID"
  asc iap offer-codes custom-codes create --offer-code-id "OFFER_CODE_ID" --custom-code "SUMMER26" --quantity 100
  asc iap offer-codes custom-codes update --custom-code-id "CUSTOM_CODE_ID" --active false`,
	},
		newIAPOfferCodesCustomCodesListCommand(d),
		newIAPOfferCodesCustomCodesGetCommand(d),
		newIAPOfferCodesCustomCodesCreateCommand(d),
		newIAPOfferCodesCustomCodesUpdateCommand(d),
	)
}

// newIAPOfferCodesCustomCodesListCommand returns the custom codes list subcommand.
func newIAPOfferCodesCustomCodesListCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:        d,
		FlagSetName: "offer-codes custom-codes list",
		Name:        "list",
		ShortUsage:  "asc iap offer-codes custom-codes list --offer-code-id \"OFFER_CODE_ID\" [flags]",
		ShortHelp:   "List custom codes for an offer code.",
		LongHelp: `List custom codes for an offer code.

Examples:
  asc iap offer-codes custom-codes list --offer-code-id "OFFER_CODE_ID"
  asc iap offer-codes custom-codes list --offer-code-id "OFFER_CODE_ID" --paginate`,
		ParentFlag:           "offer-code-id",
		ParentUsage:          "Offer code ID",
		ParentType:           "inAppPurchaseOfferCodes",
		RequiredDiagnostic:   true,
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		FetchPage: func(ctx context.Context, client *asc.Client, offerCodeID string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetInAppPurchaseOfferCodeCustomCodes(ctx, offerCodeID,
				asc.Limit[asc.IAPOfferCodeCustomCodesOption](limit),
				asc.NextURL[asc.IAPOfferCodeCustomCodesOption](next),
			)
		},
	})
}

// newIAPOfferCodesCustomCodesGetCommand returns the custom codes get subcommand.
func newIAPOfferCodesCustomCodesGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:        d,
		FlagSetName: "offer-codes custom-codes view",
		Name:        "view",
		ShortUsage:  "asc iap offer-codes custom-codes view --custom-code-id \"CUSTOM_CODE_ID\"",
		ShortHelp:   "View a custom code by ID.",
		LongHelp: `View a custom code by ID.

Examples:
  asc iap offer-codes custom-codes view --custom-code-id "CUSTOM_CODE_ID"`,
		IDFlag:             "custom-code-id",
		IDUsage:            "Custom code ID",
		IDType:             "inAppPurchaseOfferCodeCustomCodes",
		RequiredDiagnostic: true,
		NotFoundHint:       "List the offer code's custom codes with asc iap offer-codes custom-codes list --offer-code-id OFFER_CODE_ID --paginate --output json and use a data[].id.",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetInAppPurchaseOfferCodeCustomCode(ctx, id)
		},
	})
}

// newIAPOfferCodesCustomCodesCreateCommand returns the custom codes create subcommand.
func newIAPOfferCodesCustomCodesCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("offer-codes custom-codes create", flag.ExitOnError)

	offerCodeID := shared.BindResourceIDFlag(fs, "offer-code-id", "inAppPurchaseOfferCodes", "Offer code ID (required)")
	customCode := fs.String("custom-code", "", "Custom code value (required)")
	quantity := fs.Int("quantity", 0, "Number of codes to create (required, positive integer)")
	expirationDate := fs.String("expiration-date", "", "Expiration date (YYYY-MM-DD)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc iap offer-codes custom-codes create --offer-code-id \"OFFER_CODE_ID\" --custom-code \"CODE\" --quantity N [flags]",
		ShortHelp:  "Create custom codes for an in-app purchase offer code.",
		LongHelp: `Create custom codes for an in-app purchase offer code.

Examples:
  asc iap offer-codes custom-codes create --offer-code-id "OFFER_CODE_ID" --custom-code "SUMMER26" --quantity 100
  asc iap offer-codes custom-codes create --offer-code-id "OFFER_CODE_ID" --custom-code "HOLIDAY2026" --quantity 50 --expiration-date "2026-12-31"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*offerCodeID)
			if id == "" {
				return d.RequiredFlag("--offer-code-id")
			}

			code := strings.TrimSpace(*customCode)
			if code == "" {
				return d.RequiredFlag("--custom-code")
			}

			if *quantity <= 0 {
				fmt.Fprintln(d.IO.ErrOut, "Error: --quantity must be a positive integer")
				return flag.ErrHelp
			}

			var normalizedExpiration *string
			if strings.TrimSpace(*expirationDate) != "" {
				normalized, err := shared.NormalizeDate(*expirationDate, "--expiration-date")
				if err != nil {
					fmt.Fprintln(d.IO.ErrOut, "Error:", err)
					return flag.ErrHelp
				}
				normalizedExpiration = &normalized
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap offer-codes custom-codes create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			req := asc.InAppPurchaseOfferCodeCustomCodeCreateRequest{
				Data: asc.InAppPurchaseOfferCodeCustomCodeCreateData{
					Type: asc.ResourceTypeInAppPurchaseOfferCodeCustomCodes,
					Attributes: asc.InAppPurchaseOfferCodeCustomCodeCreateAttributes{
						CustomCode:     code,
						NumberOfCodes:  *quantity,
						ExpirationDate: normalizedExpiration,
					},
					Relationships: asc.InAppPurchaseOfferCodeCustomCodeCreateRelationships{
						OfferCode: asc.Relationship{
							Data: asc.ResourceData{
								Type: asc.ResourceTypeInAppPurchaseOfferCodes,
								ID:   id,
							},
						},
					},
				},
			}

			resp, err := client.CreateInAppPurchaseOfferCodeCustomCode(requestCtx, req)
			if err != nil {
				return fmt.Errorf("iap offer-codes custom-codes create: failed to create: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newIAPOfferCodesCustomCodesUpdateCommand returns the custom codes update subcommand.
func newIAPOfferCodesCustomCodesUpdateCommand(d *shared.Deps) *ffcli.Command {
	return offercodes.NewActiveUpdateCommand(offercodes.ActiveUpdateCommandConfig{
		Deps:        d,
		FlagSetName: "offer-codes custom-codes update",
		Name:        "update",
		ShortUsage:  "asc iap offer-codes custom-codes update --custom-code-id \"CUSTOM_CODE_ID\" --active false",
		ShortHelp:   "Turn a custom code on or off.",
		LongHelp: `Turn a custom code on or off.

Examples:
  asc iap offer-codes custom-codes update --custom-code-id "CUSTOM_CODE_ID" --active false`,
		IDFlag:      "custom-code-id",
		IDUsage:     "Custom code ID (required)",
		IDType:      "inAppPurchaseOfferCodeCustomCodes",
		ErrorPrefix: "iap offer-codes custom-codes update",
		Update: func(ctx context.Context, client *asc.Client, id string, active *bool) (any, error) {
			return client.UpdateInAppPurchaseOfferCodeCustomCode(ctx, id, asc.InAppPurchaseOfferCodeCustomCodeUpdateAttributes{Active: active})
		},
	})
}

// newIAPOfferCodesOneTimeCodesCommand returns the one-time codes command group.
func newIAPOfferCodesOneTimeCodesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "offer-codes one-time-codes",
		Name:        "one-time-codes",
		ShortUsage:  "asc iap offer-codes one-time-codes <subcommand> [flags]",
		ShortHelp:   "Manage one-time use codes for in-app purchase offer codes.",
		LongHelp: `Manage one-time use codes for in-app purchase offer codes.

Examples:
  asc iap offer-codes one-time-codes list --offer-code-id "OFFER_CODE_ID"
  asc iap offer-codes one-time-codes view --one-time-code-id "ONE_TIME_USE_CODE_ID"
  asc iap offer-codes one-time-codes create --offer-code-id "OFFER_CODE_ID" --quantity 500 --expiration-date "YYYY-MM-DD"
  asc iap offer-codes one-time-codes update --one-time-code-id "ONE_TIME_USE_CODE_ID" --active false --confirm
  asc iap offer-codes one-time-codes values --one-time-code-id "ONE_TIME_USE_CODE_ID"`,
	},
		newIAPOfferCodesOneTimeCodesListCommand(d),
		newIAPOfferCodesOneTimeCodesGetCommand(d),
		newIAPOfferCodesOneTimeCodesCreateCommand(d),
		newIAPOfferCodesOneTimeCodesUpdateCommand(d),
		newIAPOfferCodesOneTimeCodesValuesCommand(d),
	)
}

// newIAPOfferCodesOneTimeCodesListCommand returns the one-time codes list subcommand.
func newIAPOfferCodesOneTimeCodesListCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:        d,
		FlagSetName: "offer-codes one-time-codes list",
		Name:        "list",
		ShortUsage:  "asc iap offer-codes one-time-codes list --offer-code-id \"OFFER_CODE_ID\" [flags]",
		ShortHelp:   "List one-time use code batches for an offer code.",
		LongHelp: `List one-time use code batches for an offer code.

Examples:
  asc iap offer-codes one-time-codes list --offer-code-id "OFFER_CODE_ID"
  asc iap offer-codes one-time-codes list --offer-code-id "OFFER_CODE_ID" --paginate`,
		ParentFlag:           "offer-code-id",
		ParentUsage:          "Offer code ID",
		ParentType:           "inAppPurchaseOfferCodes",
		RequiredDiagnostic:   true,
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		FetchPage: func(ctx context.Context, client *asc.Client, offerCodeID string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetInAppPurchaseOfferCodeOneTimeUseCodes(ctx, offerCodeID,
				asc.Limit[asc.IAPOfferCodeOneTimeUseCodesOption](limit),
				asc.NextURL[asc.IAPOfferCodeOneTimeUseCodesOption](next),
			)
		},
	})
}

// newIAPOfferCodesOneTimeCodesGetCommand returns the one-time codes get subcommand.
func newIAPOfferCodesOneTimeCodesGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:        d,
		FlagSetName: "offer-codes one-time-codes view",
		Name:        "view",
		ShortUsage:  "asc iap offer-codes one-time-codes view --one-time-code-id \"ONE_TIME_USE_CODE_ID\"",
		ShortHelp:   "View a one-time use code batch by ID.",
		LongHelp: `View a one-time use code batch by ID.

Examples:
  asc iap offer-codes one-time-codes view --one-time-code-id "ONE_TIME_USE_CODE_ID"`,
		IDFlag:             "one-time-code-id",
		IDUsage:            "One-time use code batch ID",
		IDType:             "inAppPurchaseOfferCodeOneTimeUseCodes",
		RequiredDiagnostic: true,
		NotFoundHint:       "List the offer code's batches with asc iap offer-codes one-time-codes list --offer-code-id OFFER_CODE_ID --paginate --output json and use a data[].id.",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetInAppPurchaseOfferCodeOneTimeUseCode(ctx, id)
		},
	})
}

// newIAPOfferCodesOneTimeCodesCreateCommand returns the one-time codes create subcommand.
func newIAPOfferCodesOneTimeCodesCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("offer-codes one-time-codes create", flag.ExitOnError)

	offerCodeID := shared.BindResourceIDFlag(fs, "offer-code-id", "inAppPurchaseOfferCodes", "Offer code ID (required)")
	quantity := fs.Int("quantity", 0, "Number of codes to generate (required): 500-25000, or 10-10000 for SANDBOX")
	expirationDate := fs.String("expiration-date", "", "Expiration date (YYYY-MM-DD, after today) (required)")
	environment := fs.String("environment", "", "Offer code environment: PRODUCTION or SANDBOX")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc iap offer-codes one-time-codes create --offer-code-id \"OFFER_CODE_ID\" --quantity N --expiration-date \"YYYY-MM-DD\" [--environment PRODUCTION|SANDBOX] [flags]",
		ShortHelp:  "Generate one-time use codes for an in-app purchase offer code.",
		LongHelp: `Generate one-time use codes for an in-app purchase offer code.

Examples:
  asc iap offer-codes one-time-codes create --offer-code-id "OFFER_CODE_ID" --quantity 500 --expiration-date "YYYY-MM-DD"
  asc iap offer-codes one-time-codes create --offer-code-id "OFFER_CODE_ID" --quantity 100 --expiration-date "YYYY-MM-DD" --environment SANDBOX`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*offerCodeID)
			if id == "" {
				return d.RequiredFlag("--offer-code-id")
			}

			if *quantity <= 0 {
				fmt.Fprintln(d.IO.ErrOut, "Error: --quantity must be a positive integer")
				return flag.ErrHelp
			}

			normalizedExpiration, err := shared.NormalizeDate(*expirationDate, "--expiration-date")
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return flag.ErrHelp
			}
			normalizedEnvironment, err := shared.NormalizeOfferCodeEnvironment(*environment)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return flag.ErrHelp
			}
			if err := offercodes.ValidateOneTimeUseCodeBatch(d, *quantity, normalizedEnvironment, normalizedExpiration); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap offer-codes one-time-codes create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			req := asc.InAppPurchaseOfferCodeOneTimeUseCodeCreateRequest{
				Data: asc.InAppPurchaseOfferCodeOneTimeUseCodeCreateData{
					Type: asc.ResourceTypeInAppPurchaseOfferCodeOneTimeUseCodes,
					Attributes: asc.InAppPurchaseOfferCodeOneTimeUseCodeCreateAttributes{
						NumberOfCodes:  *quantity,
						ExpirationDate: normalizedExpiration,
						Environment:    normalizedEnvironment,
					},
					Relationships: asc.InAppPurchaseOfferCodeOneTimeUseCodeCreateRelationships{
						OfferCode: asc.Relationship{
							Data: asc.ResourceData{
								Type: asc.ResourceTypeInAppPurchaseOfferCodes,
								ID:   id,
							},
						},
					},
				},
			}

			resp, err := client.CreateInAppPurchaseOfferCodeOneTimeUseCode(requestCtx, req)
			if err != nil {
				return fmt.Errorf("iap offer-codes one-time-codes create: failed to create: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newIAPOfferCodesOneTimeCodesUpdateCommand returns the one-time codes update subcommand.
func newIAPOfferCodesOneTimeCodesUpdateCommand(d *shared.Deps) *ffcli.Command {
	return offercodes.NewActiveUpdateCommand(offercodes.ActiveUpdateCommandConfig{
		Deps:        d,
		FlagSetName: "offer-codes one-time-codes update",
		Name:        "update",
		ShortUsage:  "asc iap offer-codes one-time-codes update --one-time-code-id \"ONE_TIME_USE_CODE_ID\" --active false --confirm",
		ShortHelp:   "Turn off a one-time use code batch.",
		LongHelp: `Turn off a one-time use code batch.

Turning a batch off is permanent: Apple rejects --active true on an inactive
batch, so --active false requires --confirm.

Examples:
  asc iap offer-codes one-time-codes update --one-time-code-id "ONE_TIME_USE_CODE_ID" --active false --confirm`,
		IDFlag:      "one-time-code-id",
		IDUsage:     "One-time use code batch ID (required)",
		IDType:      "inAppPurchaseOfferCodeOneTimeUseCodes",
		ErrorPrefix: "iap offer-codes one-time-codes update",
		ConfirmOff:  "a one-time use code batch",
		Update: func(ctx context.Context, client *asc.Client, id string, active *bool) (any, error) {
			return client.UpdateInAppPurchaseOfferCodeOneTimeUseCode(ctx, id, asc.InAppPurchaseOfferCodeOneTimeUseCodeUpdateAttributes{Active: active})
		},
	})
}

// newIAPOfferCodesOneTimeCodesValuesCommand returns the one-time code values subcommand.
func newIAPOfferCodesOneTimeCodesValuesCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("offer-codes one-time-codes values", flag.ExitOnError)

	oneTimeCodeID := shared.BindResourceIDFlag(fs, "one-time-code-id", "inAppPurchaseOfferCodeOneTimeUseCodes", "One-time use code batch ID")
	redeemURL := fs.Bool("redeem-url", false, "Output Apple App Store redemption URLs (requires --app or ASC_APP_ID)")
	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID); used with --redeem-url")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "values",
		ShortUsage: "asc iap offer-codes one-time-codes values --one-time-code-id \"ONE_TIME_USE_CODE_ID\"",
		ShortHelp:  "Fetch one-time use offer code values for a batch.",
		LongHelp: `Fetch one-time use offer code values for a batch.

Examples:
  asc iap offer-codes one-time-codes values --one-time-code-id "ONE_TIME_USE_CODE_ID"
  asc iap offer-codes one-time-codes values --one-time-code-id "ONE_TIME_USE_CODE_ID" --redeem-url --app "APP_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*oneTimeCodeID)
			if id == "" {
				return d.RequiredFlag("--one-time-code-id")
			}
			resolvedAppID, err := offercodes.ResolveRedeemURLAppID(d, fs, *redeemURL, *appID)
			if err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("iap offer-codes one-time-codes values: %w", err)
			}

			requestCtx, cancel := d.ReadSequenceTimeout(ctx)
			defer cancel()

			resolvedAppID, err = shared.ResolveAppIDWithLookup(requestCtx, client, resolvedAppID)
			if err != nil {
				return fmt.Errorf("iap offer-codes one-time-codes values: %w", err)
			}

			values, err := client.GetInAppPurchaseOfferCodeOneTimeUseCodeValues(requestCtx, id)
			if err != nil {
				return fmt.Errorf("iap offer-codes one-time-codes values: failed to fetch: %w", err)
			}

			result := &asc.OfferCodeValuesResult{Codes: values}
			if resolvedAppID != "" && len(values) > 0 {
				result.RedeemURLs = make([]string, len(values))
				for i, code := range values {
					result.RedeemURLs[i] = asc.OfferCodeRedeemURL(resolvedAppID, code)
				}
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}
