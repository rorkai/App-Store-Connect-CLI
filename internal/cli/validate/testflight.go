package validate

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

type validateTestFlightOptions struct {
	App     shared.AppSelector
	BuildID string
	Strict  bool
	Output  string
	Pretty  bool
}

func newValidateTestFlightCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("testflight", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID)")
	buildID := shared.BindResourceIDFlag(fs, "build-id", "builds", "Build ID (required)")
	shared.BindFlagAlias(fs, "build", "build-id")
	strict := fs.Bool("strict", false, "Treat warnings as errors (exit non-zero)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "testflight",
		ShortUsage: "asc validate testflight --app \"APP_ID\" --build-id \"BUILD_ID\" [flags]",
		ShortHelp:  "Validate TestFlight build readiness before distribution.",
		LongHelp: `Validate TestFlight readiness for a build.

Checks:
  - Build exists, has finished processing, and TestFlight offers it to testers
    (for example, its export compliance is answered)
  - Beta app review details completeness
  - Beta app description and feedback email, and a beta app localization in the
    app's primary locale, which external testing needs
  - "What to Test" notes present for at least one localization (a
    warning when missing)

Examples:
  asc validate testflight --app "APP_ID" --build-id "BUILD_ID"
  asc validate testflight --app "APP_ID" --build-id "BUILD_ID" --output table
  asc validate testflight --app "APP_ID" --build-id "BUILD_ID" --strict`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			buildValue := strings.TrimSpace(*buildID)
			if buildValue == "" {
				return d.RequiredFlag("--build-id")
			}

			app := d.ResolveAppSelector(*appID)
			if app.Value == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			return runValidateTestFlight(ctx, d, validateTestFlightOptions{
				App:     app,
				BuildID: buildValue,
				Strict:  *strict,
				Output:  *output.Output,
				Pretty:  *output.Pretty,
			})
		},
	}
}

func runValidateTestFlight(ctx context.Context, d *shared.Deps, opts validateTestFlightOptions) error {
	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("validate testflight: %w", err)
	}

	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	app, err := shared.ResolveBuildReadApp(requestCtx, client, opts.App, opts.BuildID)
	if err != nil && !asc.IsNotFound(err) {
		return fmt.Errorf("validate testflight: %w", err)
	}
	if err != nil {
		app = opts.App
	}
	appID := app.Value
	appResp, err := client.GetApp(requestCtx, appID)
	if err != nil {
		return fmt.Errorf("validate testflight: failed to fetch app: %w", err)
	}

	var build *validation.Build
	buildResp, err := client.GetBuild(requestCtx, opts.BuildID)
	if err != nil {
		if !asc.IsNotFound(err) {
			return fmt.Errorf("validate testflight: failed to fetch build: %w", err)
		}
	} else {
		attrs := buildResp.Data.Attributes
		build = &validation.Build{
			ID:              buildResp.Data.ID,
			Version:         attrs.Version,
			ProcessingState: attrs.ProcessingState,
			Expired:         attrs.Expired,

			UsesNonExemptEncryption: attrs.UsesNonExemptEncryption,
		}
	}

	buildAppID := ""
	if build != nil {
		buildAppResp, err := client.GetBuildApp(requestCtx, build.ID)
		if err != nil {
			return fmt.Errorf("validate testflight: failed to fetch build app: %w", err)
		}
		buildAppID = buildAppResp.Data.ID
	}

	var betaReviewDetails *validation.BetaReviewDetails
	betaReviewResp, err := client.GetAppBetaAppReviewDetail(requestCtx, appID)
	if err != nil {
		if !asc.IsNotFound(err) {
			return fmt.Errorf("validate testflight: failed to fetch beta app review details: %w", err)
		}
	} else {
		attrs := betaReviewResp.Data.Attributes
		betaReviewDetails = &validation.BetaReviewDetails{
			ID:                  betaReviewResp.Data.ID,
			ContactFirstName:    attrs.ContactFirstName,
			ContactLastName:     attrs.ContactLastName,
			ContactEmail:        attrs.ContactEmail,
			ContactPhone:        attrs.ContactPhone,
			DemoAccountName:     attrs.DemoAccountName,
			DemoAccountPassword: attrs.DemoAccountPassword,
			DemoAccountRequired: attrs.DemoAccountRequired,
			Notes:               attrs.Notes,
		}
	}

	missingBetaAppInfo, betaAppInfoCommands, err := shared.MissingBetaAppInformation(requestCtx, client, appID, appResp.Data.Attributes.PrimaryLocale)
	if err != nil {
		return fmt.Errorf("validate testflight: %w", err)
	}

	var internalBuildState *string
	if build != nil && !build.Expired && strings.EqualFold(strings.TrimSpace(build.ProcessingState), "VALID") && (buildAppID == "" || strings.EqualFold(buildAppID, appID)) {
		state := ""
		detail, err := client.GetBuildBuildBetaDetail(requestCtx, build.ID)
		if err != nil && !asc.IsNotFound(err) {
			return fmt.Errorf("validate testflight: failed to fetch build beta detail: %w", err)
		}
		if err == nil {
			state = detail.Data.Attributes.InternalBuildState
		}
		internalBuildState = &state
		if strings.EqualFold(strings.TrimSpace(state), "MISSING_EXPORT_COMPLIANCE") {
			if err := populateBuildEncryptionDeclaration(requestCtx, client, build); err != nil {
				return fmt.Errorf("validate testflight: %w", err)
			}
		}
	}

	var betaBuildLocalizations []validation.BetaBuildLocalization
	if build != nil && (buildAppID == "" || strings.EqualFold(buildAppID, appID)) {
		locsResp, err := client.GetBetaBuildLocalizations(requestCtx, build.ID, asc.Limit[asc.BetaBuildLocalizationsOption](200))
		if err != nil {
			return fmt.Errorf("validate testflight: failed to fetch beta build localizations: %w", err)
		}
		if err := asc.PaginateEach(requestCtx, locsResp, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			scopedURL, err := asc.ScopedContinuationURL(nextURL, fmt.Sprintf("/v1/builds/%s/betaBuildLocalizations", build.ID))
			if err != nil {
				return nil, err
			}
			return client.GetBetaBuildLocalizations(ctx, build.ID, asc.NextURL[asc.BetaBuildLocalizationsOption](scopedURL))
		}, func(page asc.PaginatedResponse) error {
			typed, ok := page.(*asc.BetaBuildLocalizationsResponse)
			if !ok {
				return fmt.Errorf("unexpected beta build localizations response type %T", page)
			}
			for _, loc := range typed.Data {
				betaBuildLocalizations = append(betaBuildLocalizations, validation.BetaBuildLocalization{
					ID:       loc.ID,
					Locale:   loc.Attributes.Locale,
					WhatsNew: loc.Attributes.WhatsNew,
				})
			}
			return nil
		}); err != nil {
			return fmt.Errorf("validate testflight: failed to fetch beta build localizations: %w", err)
		}
	}

	report := validation.ValidateTestFlight(validation.TestFlightInput{
		AppID:                  appID,
		AppPrimaryLocale:       appResp.Data.Attributes.PrimaryLocale,
		BuildID:                opts.BuildID,
		Build:                  build,
		BuildAppID:             buildAppID,
		InternalBuildState:     internalBuildState,
		BetaReviewDetails:      betaReviewDetails,
		MissingBetaAppInfo:     missingBetaAppInfo,
		BetaAppInfoCommands:    betaAppInfoCommands,
		BetaBuildLocalizations: betaBuildLocalizations,
	}, opts.Strict)

	if err := d.PrintOutput(&report, opts.Output, opts.Pretty); err != nil {
		return err
	}

	if report.Summary.Blocking > 0 {
		return blockingIssuesError("validate testflight", report.Summary.Blocking)
	}

	return nil
}
