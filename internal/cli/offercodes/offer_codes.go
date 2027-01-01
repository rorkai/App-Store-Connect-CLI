package offercodes

import (
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
)

const offerCodesMaxLimit = 200

// NewOfferCodesGenerateCommand returns the offer codes generate subcommand built on d.
func NewOfferCodesGenerateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("generate", flag.ExitOnError)

	offerCodeID := shared.BindResourceIDFlag(fs, "offer-code-id", "subscriptionOfferCodes", "Subscription offer code ID (required)")
	quantity := fs.Int("quantity", 0, "Number of one-time use codes to generate (required)")
	expirationDate := fs.String("expiration-date", "", "Expiration date (YYYY-MM-DD) (required)")
	environment := fs.String("environment", "", "Offer code environment: PRODUCTION or SANDBOX")
	outputPath := fs.String("output", "", "Output file path for offer codes")
	redeemURL := fs.Bool("redeem-url", false, "Write Apple App Store redemption URLs to --output (requires --output and --app or ASC_APP_ID)")
	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID); used with --redeem-url")
	output := shared.BindMetadataOutputFlags(fs)

	return &ffcli.Command{
		Name:       "generate",
		ShortUsage: "asc offer-codes generate [flags]",
		ShortHelp:  "Generate one-time use offer codes for a subscription offer.",
		LongHelp: `Generate one-time use offer codes for a subscription offer.

Production batches must be 500–25,000 codes, and SANDBOX batches
10–10,000. The expiration date must be after today in US Pacific time and,
per Apple, within six months. The batch size and the future date are checked
before any request. Use --output-format json for the batch details and
--output PATH to save the codes.

Examples:
  asc offer-codes generate --offer-code-id "OFFER_CODE_ID" --quantity 500 --expiration-date "YYYY-MM-DD"
  asc offer-codes generate --offer-code-id "OFFER_CODE_ID" --quantity 500 --expiration-date "YYYY-MM-DD" --output "./offer-codes.txt"
  asc offer-codes generate --offer-code-id "OFFER_CODE_ID" --quantity 500 --expiration-date "YYYY-MM-DD" --output "./offer-urls.txt" --redeem-url --app "APP_ID"
  asc offer-codes generate --offer-code-id "OFFER_CODE_ID" --quantity 10 --expiration-date "YYYY-MM-DD" --environment SANDBOX`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RejectOutputFormatAsPath(*outputPath, "--output-format"); err != nil {
				return err
			}
			trimmedOfferCodeID := strings.TrimSpace(*offerCodeID)
			if trimmedOfferCodeID == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --offer-code-id is required\n\n")
				return shared.MissingRequiredUsageError("--offer-code-id")
			}
			if err := ValidatePositiveQuantity(d, fs, *quantity); err != nil {
				return err
			}
			normalizedExpirationDate, err := normalizeOfferCodeExpirationDate(*expirationDate)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return shared.HelpErrorFor(err)
			}
			normalizedEnvironment, err := shared.NormalizeOfferCodeEnvironment(*environment)
			if err != nil {
				return d.UsageErr(err)
			}
			if err := ValidateOneTimeUseCodeBatch(d, *quantity, normalizedEnvironment, normalizedExpirationDate); err != nil {
				return err
			}
			if *redeemURL && strings.TrimSpace(*outputPath) == "" {
				return shared.WithDiagnostic(d.UsageError("--redeem-url requires --output"), shared.DiagnosticInvalidInput, "--redeem-url")
			}
			appSelector, err := ResolveRedeemURLApp(d, fs, *redeemURL, *appID)
			if err != nil {
				return err
			}
			if name := strings.TrimSpace(*outputPath); name != "" && (os.IsPathSeparator(name[len(name)-1]) || filepath.Base(name) == "." || filepath.Base(name) == "..") {
				return shared.WithDiagnostic(d.UsageError("--output must be a file path, not a folder"), shared.DiagnosticInvalidInput, "--output")
			}
			if err := checkNewOfferCodesFile(*outputPath); err != nil {
				return fmt.Errorf("offer-codes generate: %w", err)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("offer-codes generate: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resolvedAppID, err := shared.ResolveScopedAppID(requestCtx, client, appSelector)
			if err != nil {
				return fmt.Errorf("offer-codes generate: %w", err)
			}

			req := asc.SubscriptionOfferCodeOneTimeUseCodeCreateRequest{
				Data: asc.SubscriptionOfferCodeOneTimeUseCodeCreateData{
					Type: asc.ResourceTypeSubscriptionOfferCodeOneTimeUseCodes,
					Attributes: asc.SubscriptionOfferCodeOneTimeUseCodeCreateAttributes{
						NumberOfCodes:  *quantity,
						ExpirationDate: normalizedExpirationDate,
						Environment:    normalizedEnvironment,
					},
					Relationships: asc.SubscriptionOfferCodeOneTimeUseCodeCreateRelationships{
						OfferCode: asc.Relationship{
							Data: asc.ResourceData{
								Type: asc.ResourceTypeSubscriptionOfferCodes,
								ID:   trimmedOfferCodeID,
							},
						},
					},
				},
			}

			resp, err := client.CreateSubscriptionOfferCodeOneTimeUseCode(requestCtx, req)
			if err != nil {
				return fmt.Errorf("offer-codes generate: failed to generate: %w", err)
			}

			var writeErr error
			if strings.TrimSpace(*outputPath) != "" {
				batchID := strings.TrimSpace(resp.Data.ID)
				if batchID == "" {
					writeErr = fmt.Errorf("offer-codes generate: missing one-time use code batch ID")
				} else {
					codes, err := client.GetSubscriptionOfferCodeOneTimeUseCodeValues(requestCtx, batchID)
					if err != nil {
						writeErr = fmt.Errorf("offer-codes generate: failed to fetch values: %w", err)
					} else if len(codes) == 0 {
						writeErr = fmt.Errorf("offer-codes generate: no codes returned to write")
					} else if want := cmp.Or(resp.Data.Attributes.NumberOfCodes, *quantity); len(codes) < want {
						writeErr = fmt.Errorf("offer-codes generate: App Store Connect returned %d of the batch's %d codes, so no file was written", len(codes), want)
					} else if err := writeOfferCodesFile(*outputPath, codes, "text", resolvedAppID); err != nil {
						writeErr = fmt.Errorf("offer-codes generate: %w", err)
					}
					if writeErr != nil {
						var recovery shared.JSONHint = "The batch was created, so do not generate it again. Save its codes with asc subscriptions offers offer-codes values --batch-id BATCH_ID --output NEW_FILE"
						if *redeemURL {
							recovery += " --redeem-url --app APP_ID"
						}
						writeErr = shared.WithRecoveryTemplate(
							writeErr,
							recovery+".",
							"asc subscriptions", shared.NextCommandPrefix()+" subscriptions",
							"BATCH_ID", asc.SanitizeTerminalText(batchID),
							"APP_ID", asc.SanitizeTerminalText(resolvedAppID),
						)
					}
				}
			}

			if err := d.PrintOutput(resp, *output.OutputFormat, *output.Pretty); err != nil {
				return err
			}
			if writeErr != nil {
				return writeErr
			}
			return nil
		},
	}
}

// NewOfferCodesValuesCommand returns the offer codes values subcommand built on d.
func NewOfferCodesValuesCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("values", flag.ExitOnError)

	id := shared.BindResourceIDFlag(fs, "batch-id", "subscriptionOfferCodeOneTimeUseCodes", "One-time use offer code batch ID (required)")
	outputPath := fs.String("output", "", "Output file path for offer codes")
	outputFormat := fs.String("format", "text", "Output file format: text, csv")
	redeemURL := fs.Bool("redeem-url", false, "Output Apple App Store redemption URLs (requires --app or ASC_APP_ID)")
	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID); used with --redeem-url")

	return &ffcli.Command{
		Name:       "values",
		ShortUsage: "asc offer-codes values [flags]",
		ShortHelp:  "Fetch one-time use offer code values for a batch.",
		LongHelp: `Fetch one-time use offer code values for a batch.

Examples:
  asc offer-codes values --batch-id "ONE_TIME_USE_CODE_ID"
  asc offer-codes values --batch-id "ONE_TIME_USE_CODE_ID" --redeem-url --app "APP_ID"
  asc offer-codes values --batch-id "ONE_TIME_USE_CODE_ID" --output "./offer-codes.txt"
  asc offer-codes values --batch-id "ONE_TIME_USE_CODE_ID" --output "./offer-codes.csv" --format csv --redeem-url --app "APP_ID"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RejectOutputFormatAsPath(*outputPath, ""); err != nil {
				return err
			}
			trimmedID := strings.TrimSpace(*id)
			if trimmedID == "" {
				return d.RequiredFlag("--batch-id")
			}
			format, err := normalizeOfferCodeValuesFormat(d, *outputFormat)
			if err != nil {
				return err
			}
			appSelector, err := ResolveRedeemURLApp(d, fs, *redeemURL, *appID)
			if err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("offer-codes values: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resolvedAppID, err := shared.ResolveScopedAppID(requestCtx, client, appSelector)
			if err != nil {
				return fmt.Errorf("offer-codes values: %w", err)
			}

			codes, err := client.GetSubscriptionOfferCodeOneTimeUseCodeValues(requestCtx, trimmedID)
			if err != nil {
				return fmt.Errorf("offer-codes values: failed to fetch: %w", err)
			}
			if len(codes) == 0 {
				return fmt.Errorf("offer-codes values: no codes returned")
			}

			if strings.TrimSpace(*outputPath) != "" {
				if err := writeOfferCodesFile(*outputPath, codes, format, resolvedAppID); err != nil {
					return fmt.Errorf("offer-codes values: %w", err)
				}
				return nil
			}

			return writeOfferCodes(d.IO.Out, codes, format, resolvedAppID)
		},
	}
}

// ValidatePositiveQuantity reports an omitted --quantity as missing and a
// non-positive one as invalid.
func ValidatePositiveQuantity(d *shared.Deps, fs *flag.FlagSet, quantity int) error {
	if quantity > 0 {
		return nil
	}
	if shared.FlagProvided(fs, "quantity") {
		return shared.WithDiagnostic(d.InvalidUsageError("--quantity must be a positive integer"), shared.DiagnosticInvalidInput, "--quantity")
	}
	return d.RequiredFlag("--quantity")
}

// ValidateOneTimeUseCodeBatch checks the batch sizes and future expiration
// date that Apple requires (see docs/API_NOTES.md). An omitted environment
// is a production batch. The expiration date is a bare calendar date, so
// "today" is the US Pacific day App Store Connect uses for dates.
func ValidateOneTimeUseCodeBatch(d *shared.Deps, quantity int, environment, expirationDate string) error {
	minimum, maximum, label := 500, 25000, "PRODUCTION"
	if environment == "SANDBOX" {
		minimum, maximum, label = 10, 10000, "SANDBOX"
	}
	if quantity < minimum || quantity > maximum {
		return shared.WithDiagnostic(d.InvalidUsageErrorf("--quantity must be between %d and %d for %s batches", minimum, maximum, label), shared.DiagnosticInvalidInput, "--quantity")
	}
	today := shared.PricingDate(d.Now()).Format("2006-01-02")
	if expirationDate <= today {
		return shared.WithDiagnostic(d.InvalidUsageErrorf("--expiration-date must be after today (%s in US Pacific time)", today), shared.DiagnosticInvalidInput, "--expiration-date")
	}
	return nil
}

// ResolveRedeemURLApp validates --redeem-url and --app combinations and returns the selected app when --redeem-url is enabled.
func ResolveRedeemURLApp(d *shared.Deps, fs *flag.FlagSet, redeemURL bool, appID string) (shared.AppSelector, error) {
	if shared.FlagProvided(fs, "app") && !redeemURL {
		return shared.AppSelector{}, shared.WithDiagnostic(d.UsageError("--app requires --redeem-url"), shared.DiagnosticInvalidInput, "--app")
	}
	if !redeemURL {
		return shared.AppSelector{}, nil
	}
	app := d.ResolveAppSelector(appID)
	if app.Value == "" {
		return shared.AppSelector{}, d.RequiredFlag("--app")
	}
	return app, nil
}

func normalizeOfferCodeExpirationDate(value string) (string, error) {
	return shared.NormalizeDate(value, "--expiration-date")
}

func normalizeOfferCodeValuesFormat(d *shared.Deps, value string) (string, error) {
	format := strings.ToLower(strings.TrimSpace(value))
	if format == "" {
		return "text", nil
	}
	switch format {
	case "text", "csv":
		return format, nil
	default:
		return "", d.InvalidUsageError("--format must be text or csv")
	}
}

// checkNewOfferCodesFile reports an output path that cannot take a new file, so
// a batch is not created when its codes could not be written.
func checkNewOfferCodesFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	_, err := os.Lstat(path)
	if err == nil {
		return fmt.Errorf("output file already exists: %w", &os.PathError{Op: "open", Path: path, Err: os.ErrExist})
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// Saving the codes creates missing folders, so probe the nearest existing one.
	dir := filepath.Dir(path)
	for {
		_, err := os.Stat(dir)
		if err == nil {
			break
		}
		parent := filepath.Dir(dir)
		if !errors.Is(err, os.ErrNotExist) || parent == dir {
			return err
		}
		dir = parent
	}
	probe, err := secureopen.CreateTempNoFollow(dir, ".asc-write-probe-*", 0o600)
	if err != nil {
		return fmt.Errorf("cannot write to the output folder: %w", err)
	}
	return errors.Join(probe.Close(), os.Remove(probe.Name()))
}

func writeOfferCodesFile(path string, codes []string, format, redeemAppID string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := shared.OpenNewFileNoFollow(path, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("output file already exists: %w", err)
		}
		return err
	}
	defer file.Close()

	if err := writeOfferCodes(file, codes, format, redeemAppID); err != nil {
		return err
	}
	return file.Sync()
}

func writeOfferCodes(w io.Writer, codes []string, format, redeemAppID string) error {
	if format == "csv" {
		writer := csv.NewWriter(w)
		header := []string{"code"}
		if redeemAppID != "" {
			header = []string{"code", "redeem_url"}
		}
		if err := writer.Write(header); err != nil {
			return err
		}
		for _, code := range codes {
			trimmed := strings.TrimSpace(code)
			if trimmed == "" {
				continue
			}
			row := []string{trimmed}
			if redeemAppID != "" {
				row = []string{trimmed, asc.OfferCodeRedeemURL(redeemAppID, trimmed)}
			}
			if err := writer.Write(row); err != nil {
				return err
			}
		}
		writer.Flush()
		return writer.Error()
	}

	for _, code := range codes {
		trimmed := strings.TrimSpace(code)
		if trimmed == "" {
			continue
		}
		line := trimmed
		if redeemAppID != "" {
			line = asc.OfferCodeRedeemURL(redeemAppID, trimmed)
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}
