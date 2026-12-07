package alternativedistribution

import (
	"context"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newAlternativeDistributionPackagesCommand returns the packages command group.
func newAlternativeDistributionPackagesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "packages",
		ShortUsage: "asc alternative-distribution packages <subcommand> [flags]",
		ShortHelp:  "Manage alternative distribution packages.",
		LongHelp: `Manage alternative distribution packages.

Examples:
  asc alternative-distribution packages view --package-id "PACKAGE_ID"
  asc alternative-distribution packages create --app-store-version-id "APP_STORE_VERSION_ID"
  asc alternative-distribution packages app-store-version --app-store-version-id "APP_STORE_VERSION_ID"
  asc alternative-distribution packages versions list --package-id "PACKAGE_ID"
  asc alternative-distribution packages versions view --version-id "VERSION_ID"
  asc alternative-distribution packages versions deltas --version-id "VERSION_ID"
  asc alternative-distribution packages versions variants --version-id "VERSION_ID"
  asc alternative-distribution packages variants --variant-id "VARIANT_ID"
  asc alternative-distribution packages deltas --delta-id "DELTA_ID"`,
	},
		newAlternativeDistributionPackagesGetCommand(d),
		newAlternativeDistributionPackagesCreateCommand(d),
		newAlternativeDistributionPackagesAppStoreVersionCommand(d),
		newAlternativeDistributionPackageVersionsCommand(d),
		newAlternativeDistributionPackageVariantsCommand(d),
		newAlternativeDistributionPackageDeltasCommand(d),
	)
}

// newAlternativeDistributionPackagesGetCommand returns the packages get subcommand.
func newAlternativeDistributionPackagesGetCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:       d,
		Name:       "view",
		ShortUsage: "asc alternative-distribution packages view --package-id \"PACKAGE_ID\"",
		ShortHelp:  "View an alternative distribution package.",
		LongHelp: `View an alternative distribution package.

Examples:
  asc alternative-distribution packages view --package-id "PACKAGE_ID"`,
		IDFlag:             "package-id",
		IDUsage:            "Alternative distribution package ID",
		IDType:             "alternativeDistributionPackages",
		RequiredDiagnostic: true,
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAlternativeDistributionPackage(ctx, id)
		},
	})
}

// newAlternativeDistributionPackagesCreateCommand returns the packages create subcommand.
func newAlternativeDistributionPackagesCreateCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildCreateCommand(shared.WriteCommandConfig{
		Name:       "create",
		ShortUsage: "asc alternative-distribution packages create --app-store-version-id \"APP_STORE_VERSION_ID\"",
		ShortHelp:  "Create an alternative distribution package.",
		LongHelp: `Create an alternative distribution package.

Examples:
  asc alternative-distribution packages create --app-store-version-id "APP_STORE_VERSION_ID"`,
		IDFlag:  "app-store-version-id",
		IDUsage: "App Store version ID for the package",
		IDType:  "appStoreVersions",
		Deps:    d,
		Send: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.CreateAlternativeDistributionPackage(ctx, id)
		},
	})
}

// newAlternativeDistributionPackagesAppStoreVersionCommand returns the app-store-version package subcommand.
func newAlternativeDistributionPackagesAppStoreVersionCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "app-store-version",
		ShortUsage: "asc alternative-distribution packages app-store-version --app-store-version-id \"APP_STORE_VERSION_ID\"",
		ShortHelp:  "Get the package for an app store version.",
		LongHelp: `Get the package for an app store version.

Examples:
  asc alternative-distribution packages app-store-version --app-store-version-id "APP_STORE_VERSION_ID"`,
		IDFlag:             "app-store-version-id",
		IDUsage:            "App Store version ID",
		IDType:             "appStoreVersions",
		RequiredDiagnostic: true,
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAppStoreVersionAlternativeDistributionPackage(ctx, id)
		},
		Deps: d,
	})
}

// newAlternativeDistributionPackageVariantsCommand returns the package variant get subcommand.
func newAlternativeDistributionPackageVariantsCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "variants",
		ShortUsage: "asc alternative-distribution packages variants --variant-id \"VARIANT_ID\"",
		ShortHelp:  "Get an alternative distribution package variant.",
		LongHelp: `Get an alternative distribution package variant.

Examples:
  asc alternative-distribution packages variants --variant-id "VARIANT_ID"`,
		IDFlag:             "variant-id",
		IDUsage:            "Alternative distribution package variant ID",
		IDType:             "alternativeDistributionPackageVariants",
		RequiredDiagnostic: true,
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAlternativeDistributionPackageVariant(ctx, id)
		},
		Deps: d,
	})
}

// newAlternativeDistributionPackageDeltasCommand returns the package delta get subcommand.
func newAlternativeDistributionPackageDeltasCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "deltas",
		ShortUsage: "asc alternative-distribution packages deltas --delta-id \"DELTA_ID\"",
		ShortHelp:  "Get an alternative distribution package delta.",
		LongHelp: `Get an alternative distribution package delta.

Examples:
  asc alternative-distribution packages deltas --delta-id "DELTA_ID"`,
		IDFlag:             "delta-id",
		IDUsage:            "Alternative distribution package delta ID",
		IDType:             "alternativeDistributionPackageDeltas",
		RequiredDiagnostic: true,
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetAlternativeDistributionPackageDelta(ctx, id)
		},
		Deps: d,
	})
}
