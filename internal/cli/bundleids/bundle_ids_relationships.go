package bundleids

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newBundleIDsAppCommand returns the bundle ID app command group.
func newBundleIDsAppCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "app",
		ShortUsage: "asc bundle-ids app <subcommand> [flags]",
		ShortHelp:  "View the app linked to a bundle ID.",
		LongHelp: `View the app linked to a bundle ID.

Examples:
  asc bundle-ids app view --id "BUNDLE_ID"`,
	},
		newBundleIDsAppGetCommand(d),
	)
}

// newBundleIDsAppGetCommand returns the bundle ID app get subcommand.
func newBundleIDsAppGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:       d,
		Name:       "view",
		ShortUsage: "asc bundle-ids app view --id \"BUNDLE_ID\"",
		ShortHelp:  "View the app linked to a bundle ID.",
		LongHelp: `View the app linked to a bundle ID.

Examples:
  asc bundle-ids app view --id "BUNDLE_ID"`,
		IDUsage: "Bundle ID resource ID or identifier",
		IDType:  "bundleIds",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			id, err := shared.ResolveDottedBundleID(ctx, client, id, "--id")
			if err != nil {
				return nil, err
			}
			// Apple's /v1/bundleIds/{id}/app answers that the relationship does
			// not exist, so find the app by its identifier.
			bundle, err := client.GetBundleID(ctx, id)
			if err != nil {
				return nil, err
			}
			appID, err := shared.ResolveAppIDByExactBundleID(ctx, client, bundle.Data.Attributes.Identifier)
			if errors.Is(err, asc.ErrNotFound) {
				return nil, shared.WithDiagnostic(err, shared.DiagnosticResourceNotFound, "--id")
			}
			if err != nil {
				return nil, err
			}
			return client.GetApp(ctx, appID)
		},
	})
}

// newBundleIDsProfilesCommand returns the bundle ID profiles command group.
func newBundleIDsProfilesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "profiles",
		ShortUsage: "asc bundle-ids profiles <subcommand> [flags]",
		ShortHelp:  "List profiles linked to a bundle ID.",
		LongHelp: `List profiles linked to a bundle ID.

Examples:
  asc bundle-ids profiles list --id "BUNDLE_ID"`,
	},
		newBundleIDsProfilesListCommand(d),
	)
}

// newBundleIDsProfilesListCommand returns the bundle ID profiles list subcommand.
func newBundleIDsProfilesListCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Name:       "list",
		ShortUsage: "asc bundle-ids profiles list --id \"BUNDLE_ID\" [flags]",
		ShortHelp:  "List profiles linked to a bundle ID.",
		LongHelp: `List profiles linked to a bundle ID.

Examples:
  asc bundle-ids profiles list --id "BUNDLE_ID"
  asc bundle-ids profiles list --id "com.example.app" --paginate`,
		ParentFlag:           "id",
		ParentUsage:          "Bundle ID resource ID or identifier",
		ParentType:           "bundleIds",
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		Deps:                 d,
		Flags: func(fs *flag.FlagSet) func() error {
			id, next := fs.Lookup("id").Value, fs.Lookup("next").Value
			return func() error {
				if strings.TrimSpace(id.String()) != "" || strings.TrimSpace(next.String()) == "" {
					return nil
				}
				if _, err := extractBundleIDFromNextURL(next.String()); err != nil {
					return d.UsageErr(fmt.Errorf("bundle-ids profiles list: %w", err))
				}
				return nil
			}
		},
		FetchPage: func(ctx context.Context, client *asc.Client, id string, limit int, next string) (asc.PaginatedResponse, error) {
			if next == "" {
				var err error
				if id, err = shared.ResolveDottedBundleID(ctx, client, id, "--id"); err != nil {
					return nil, err
				}
			}
			return client.GetBundleIDProfiles(ctx, id,
				asc.Limit[asc.BundleIDProfilesOption](limit),
				asc.NextURL[asc.BundleIDProfilesOption](next),
			)
		},
	})
}

func extractBundleIDFromNextURL(nextURL string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(nextURL))
	if err != nil {
		return "", fmt.Errorf("invalid --next URL")
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) < 4 || parts[0] != "v1" || parts[1] != "bundleIds" {
		return "", fmt.Errorf("invalid --next URL")
	}
	if strings.TrimSpace(parts[2]) == "" {
		return "", fmt.Errorf("invalid --next URL")
	}
	if parts[3] == "profiles" {
		return parts[2], nil
	}
	if len(parts) >= 5 && parts[3] == "relationships" && parts[4] == "profiles" {
		return parts[2], nil
	}
	return "", fmt.Errorf("invalid --next URL")
}
