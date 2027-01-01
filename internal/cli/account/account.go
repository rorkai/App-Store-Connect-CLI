package account

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	authsvc "github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

// NewAccountCommand returns the account command group built on d.
func NewAccountCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "account",
		ShortUsage: "asc account <subcommand> [flags]",
		ShortHelp:  "Inspect account-level health and access signals.",
		LongHelp: `Inspect account-level health and access signals.

Examples:
  asc account status
  asc account status --app "123456789"
  asc account status --output table`,
	},
		accountStatusCommand(d),
	)
}

func accountStatusCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("account status", flag.ExitOnError)

	appID := fs.String("app", "", "Optional app ID for access probe (or ASC_APP_ID env)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "status",
		ShortUsage: "asc account status [flags]",
		ShortHelp:  "Show account/workspace health checks.",
		LongHelp: `Show account/workspace health checks.

Checks currently include:
  - authentication health (local credential/config diagnostics)
  - API access probe (read-only)
  - account agreements availability (public API capability note)

Examples:
  asc account status
  asc account status --app "123456789"
  asc account status --output markdown`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			resolvedAppID := d.ResolveAppID(*appID)
			explicitApp := shared.FlagProvided(fs, "app") && strings.TrimSpace(*appID) != ""
			resp, err := collectAccountStatus(ctx, d, resolvedAppID, explicitApp)
			if errors.Is(err, flag.ErrHelp) {
				return err
			}
			if err != nil {
				return fmt.Errorf("account status: %w", err)
			}

			return d.PrintOutputWithRenderers(
				resp,
				*output.Output,
				*output.Pretty,
				func() error { renderAccountStatus(d, resp, false); return nil },
				func() error { renderAccountStatus(d, resp, true); return nil },
			)
		},
	}
}

type accountStatusResponse struct {
	Summary     accountSummary `json:"summary"`
	Checks      []accountCheck `json:"checks"`
	GeneratedAt string         `json:"generatedAt"`
}

type accountSummary struct {
	Health       string `json:"health"`
	NextAction   string `json:"nextAction"`
	ErrorCount   int    `json:"errorCount"`
	WarningCount int    `json:"warningCount"`
}

type accountCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

func collectAccountStatus(ctx context.Context, d *shared.Deps, appID string, explicitApp bool) (*accountStatusResponse, error) {
	checks := make([]accountCheck, 0, 3)
	checks = append(checks, authHealthCheck())

	apiCheck, err := apiAccessCheck(ctx, d, appID, explicitApp)
	if err != nil {
		return nil, err
	}
	checks = append(checks, apiCheck)

	checks = append(checks, agreementsAvailabilityCheck())

	summary := summarizeAccountChecks(checks)
	return &accountStatusResponse{
		Summary:     summary,
		Checks:      checks,
		GeneratedAt: d.Now().UTC().Format(time.RFC3339),
	}, nil
}

func authHealthCheck() accountCheck {
	report := authsvc.Doctor(authsvc.DoctorOptions{
		Profile:        shared.ResolveProfileName(),
		StrictAuth:     shared.StrictAuthEnabled(),
		SelectionError: shared.BearerTokenOfflineError(),
	})
	switch {
	case report.Summary.Errors > 0:
		return accountCheck{
			Name:    "authentication",
			Status:  "fail",
			Message: fmt.Sprintf("auth doctor found %d error(s); run `%s auth doctor`", report.Summary.Errors, shared.NextCommandPrefix()),
		}
	case report.Summary.Warnings > 0:
		return accountCheck{
			Name:    "authentication",
			Status:  "warn",
			Message: fmt.Sprintf("auth doctor found %d warning(s); run `%s auth doctor`", report.Summary.Warnings, shared.NextCommandPrefix()),
		}
	default:
		return accountCheck{
			Name:    "authentication",
			Status:  "ok",
			Message: "credentials and local auth configuration look healthy",
		}
	}
}

func apiAccessCheck(ctx context.Context, d *shared.Deps, appID string, explicitApp bool) (accountCheck, error) {
	client, err := d.Client()
	if err != nil {
		return accountCheck{
			Name:    "api_access",
			Status:  "fail",
			Message: fmt.Sprintf("failed to initialize API client: %v", err),
		}, nil
	}

	// The Enterprise Program API has no apps, so read bundle IDs instead, unless
	// --app asks about one app. An app ID from the environment or config is only
	// a default.
	enterprise := client.IsEnterpriseProgramAPI()
	if enterprise && explicitApp {
		return accountCheck{}, shared.WithDiagnostic(
			d.InvalidUsageError("--app cannot be checked with an Enterprise Program key, because the Enterprise Program API has no apps; omit --app to check the key itself"),
			shared.DiagnosticConflictingInput,
			"--app",
		)
	}

	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	if strings.TrimSpace(appID) != "" && !enterprise {
		_, err = client.GetApp(requestCtx, appID)
		if err == nil {
			return accountCheck{
				Name:    "api_access",
				Status:  "ok",
				Message: fmt.Sprintf("able to read app %s", appID),
			}, nil
		}
		if isPermissionWarning(err) {
			return accountCheck{
				Name:    "api_access",
				Status:  "warn",
				Message: fmt.Sprintf("credentials are valid but do not have access to app %s", appID),
			}, nil
		}
		if errorsIsNotFound(err) {
			return accountCheck{
				Name:    "api_access",
				Status:  "warn",
				Message: fmt.Sprintf("app %s was not found", appID),
			}, nil
		}
		return accountCheck{
			Name:    "api_access",
			Status:  "fail",
			Message: fmt.Sprintf("app access probe failed: %v", err),
		}, nil
	}

	resource := "apps"
	if enterprise {
		resource = "bundle IDs"
		_, err = client.GetBundleIDs(requestCtx, asc.Limit[asc.BundleIDsOption](1))
	} else {
		_, err = client.GetApps(requestCtx, asc.Limit[asc.AppsOption](1))
	}
	if err == nil {
		return accountCheck{
			Name:    "api_access",
			Status:  "ok",
			Message: fmt.Sprintf("able to read %s list", resource),
		}, nil
	}
	if isPermissionWarning(err) {
		return accountCheck{
			Name:    "api_access",
			Status:  "warn",
			Message: fmt.Sprintf("credentials are valid but do not have permission to list %s", resource),
		}, nil
	}
	return accountCheck{
		Name:    "api_access",
		Status:  "fail",
		Message: fmt.Sprintf("%s list probe failed: %v", resource, err),
	}, nil
}

func agreementsAvailabilityCheck() accountCheck {
	const notInAPI = "account-level agreement status is not in the public App Store Connect API"
	const agreementCommands = "`asc web agreements status` for Apple Developer Program agreements and App Store Connect agreement alerts, " +
		"and `asc web business agreements list` for Business agreements such as the Paid Applications Schedule"
	_, brokered, brokerErr := webcore.BrokerFromEnv()
	switch {
	case brokerErr != nil:
		// Every web command fails on this config before reaching a broker,
		// so fixing it comes before any broker policy.
		return accountCheck{
			Name:   "agreements",
			Status: "unavailable",
			Message: notInAPI + ", and the web session broker configuration is incomplete or invalid (" + brokerErr.Error() + "); " +
				"fix it, or unset both " + webcore.WebBrokerURLEnv + " and " + webcore.WebBrokerTokenEnv + " to use asc's own web session, then check it with " + agreementCommands,
		}
	case brokered:
		// Which requests a broker lends is the broker's policy, and asking
		// would take a network call, so give both outcomes.
		return accountCheck{
			Name:   "agreements",
			Status: "unavailable",
			Message: notInAPI + ", and the web session broker at " + webcore.WebBrokerURLEnv + " may not lend the agreement pages; " +
				"if it does not, " + webcore.BrokerAgreementsHandOff + "; if it does, check it with " + agreementCommands,
		}
	}
	return accountCheck{
		Name:    "agreements",
		Status:  "unavailable",
		Message: notInAPI + "; check it with a web session: " + agreementCommands,
	}
}

func summarizeAccountChecks(checks []accountCheck) accountSummary {
	summary := accountSummary{
		Health:     "green",
		NextAction: "No action needed.",
	}

	for _, check := range checks {
		switch check.Status {
		case "fail":
			summary.ErrorCount++
		case "warn", "unavailable":
			summary.WarningCount++
		}
	}

	if summary.ErrorCount > 0 {
		summary.Health = "red"
		summary.NextAction = firstCheckMessageByStatus(checks, "fail")
		return summary
	}
	if summary.WarningCount > 0 {
		summary.Health = "yellow"
		var messages []string
		for _, check := range checks {
			if check.Status == "warn" || check.Status == "unavailable" {
				messages = append(messages, check.Message)
			}
		}
		summary.NextAction = strings.Join(messages, "; also: ")
	}

	return summary
}

func firstCheckMessageByStatus(checks []accountCheck, status string) string {
	for _, check := range checks {
		if check.Status == status {
			return check.Message
		}
	}
	return ""
}

// isPermissionWarning reports a 403 that comes from the key's role. A missing
// or expired agreement blocks every request instead.
func isPermissionWarning(err error) bool {
	return errors.Is(err, asc.ErrForbidden) && !asc.IsRequiredAgreementError(err)
}

func errorsIsNotFound(err error) bool {
	return errors.Is(err, asc.ErrNotFound) || asc.IsNotFound(err)
}

func renderAccountStatus(d *shared.Deps, resp *accountStatusResponse, markdown bool) {
	summaryRows := [][]string{
		{"health", resp.Summary.Health},
		{"nextAction", resp.Summary.NextAction},
		{"errorCount", strconv.Itoa(resp.Summary.ErrorCount)},
		{"warningCount", strconv.Itoa(resp.Summary.WarningCount)},
		{"generatedAt", resp.GeneratedAt},
	}
	d.RenderSection("Summary", []string{"field", "value"}, summaryRows, markdown)

	checkRows := make([][]string, 0, len(resp.Checks))
	for _, check := range resp.Checks {
		checkRows = append(checkRows, []string{check.Name, check.Status, check.Message})
	}
	d.RenderSection("Checks", []string{"check", "status", "message"}, checkRows, markdown)
}
