package productpages

import (
	"context"
	"flag"
	"fmt"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/requiredflag"
)

// newExperimentsCommand returns the experiments command group.
func newExperimentsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "experiments",
		ShortUsage: "asc product-pages experiments <subcommand> [flags]",
		ShortHelp:  "Manage product page optimization experiments.",
		LongHelp: `Manage product page optimization experiments.

Examples:
  asc product-pages experiments list --version-id "VERSION_ID"
  asc product-pages experiments list --v2 --app "APP_ID"
  asc product-pages experiments create --version-id "VERSION_ID" --name "Icon Test" --traffic-proportion 25
  asc product-pages experiments create --v2 --app "APP_ID" --platform IOS --name "Icon Test" --traffic-proportion 25`,
	},
		newExperimentsListCommand(d),
		newExperimentsGetCommand(d),
		newExperimentsCreateCommand(d),
		newExperimentsUpdateCommand(d),
		newExperimentsDeleteCommand(d),
		newExperimentTreatmentsCommand(d),
	)
}

const (
	experimentsListV2Flags   = "--v2 --app APP_ID"
	experimentsCreateV2Flags = "--v2 --app APP_ID --platform IOS"
)

// experimentsAppRequiresV2 rejects --app without --v2, where v1 experiments
// are selected by --version-id and --app would be ignored. v2Flags are the
// flags the command needs for v2 experiments.
func experimentsAppRequiresV2(d *shared.Deps, fs *flag.FlagSet, command, v2Flags string) error {
	if !shared.FlagProvided(fs, "app") {
		return nil
	}
	fmt.Fprintf(d.IO.ErrOut, "Error: --app requires --v2. Run asc product-pages experiments %s %s, or omit --app and pass --version-id VERSION_ID for v1 experiments.\n", command, v2Flags)
	return shared.MissingRequiredUsageError("--v2")
}

func experimentsVersionIDRequired(d *shared.Deps, v2Flags string) error {
	fmt.Fprintln(d.IO.ErrOut, "Error: --version-id is required for v1 experiments; for v2 experiments pass "+v2Flags)
	return shared.MissingRequiredUsageError("--version-id")
}

// newExperimentsListCommand returns the experiments list subcommand.
func newExperimentsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("experiments list", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (v1 experiments)")
	appID := fs.String("app", "", "App Store Connect app ID (v2 experiments)")
	state := fs.String("state", "", "Filter by state(s), comma-separated")
	limit := fs.Int("limit", 0, shared.LimitFlagUsage(200))
	next := fs.String("next", "", shared.NextFlagUsage)
	paginate := fs.Bool("paginate", false, shared.PaginateFlagUsage)
	output := d.BindOutputFlags(fs)
	v2 := fs.Bool("v2", false, "Use v2 experiments endpoint")

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc product-pages experiments list [--version-id \"VERSION_ID\" | --v2 --app \"APP_ID\"] [flags]",
		ShortHelp:  "List product page optimization experiments.",
		LongHelp: `List product page optimization experiments.

Examples:
  asc product-pages experiments list --version-id "VERSION_ID"
  asc product-pages experiments list --v2 --app "APP_ID"
  asc product-pages experiments list --version-id "VERSION_ID" --state IN_REVIEW
  asc product-pages experiments list --v2 --app "APP_ID" --paginate`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if *v2 && shared.FlagProvided(fs, "version-id") {
				return d.UsageError("--version-id cannot be used with --v2; v2 experiments are listed by app: asc product-pages experiments list --v2 --app APP_ID")
			}
			if err := d.ValidatePaginationFlags(ctx, fs, "product-pages experiments list", productPagesMaxLimit, "state"); err != nil {
				return err
			}

			if *v2 {
				if d.ResolveAppID(*appID) == "" && strings.TrimSpace(*next) == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
					return shared.MissingRequiredUsageError("--app")
				}
			} else if err := experimentsAppRequiresV2(d, fs, "list", experimentsListV2Flags); err != nil {
				return err
			} else if strings.TrimSpace(*versionID) == "" && strings.TrimSpace(*next) == "" {
				return experimentsVersionIDRequired(d, experimentsListV2Flags)
			}

			stateValues, err := normalizeExperimentStates(shared.SplitCSVUpper(*state))
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return flag.ErrHelp
			}

			if *v2 {
				resolvedAppID := d.ResolveAppID(*appID)

				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("experiments list: %w", err)
				}

				requestCtx, cancel := d.ReadSequenceTimeout(ctx)
				defer cancel()

				opts := []asc.AppStoreVersionExperimentsV2Option{
					asc.Limit[asc.AppStoreVersionExperimentsV2Option](*limit),
					asc.NextURL[asc.AppStoreVersionExperimentsV2Option](*next),
					asc.WithAppStoreVersionExperimentsV2State(stateValues),
				}

				if *paginate {
					paginateOpts := append(opts, asc.Limit[asc.AppStoreVersionExperimentsV2Option](productPagesMaxLimit))
					firstPage, err := client.GetAppStoreVersionExperimentsV2(requestCtx, resolvedAppID, paginateOpts...)
					if err != nil {
						return fmt.Errorf("experiments list: failed to fetch: %w", err)
					}

					paginated, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
						return client.GetAppStoreVersionExperimentsV2(ctx, resolvedAppID, asc.NextURL[asc.AppStoreVersionExperimentsV2Option](nextURL))
					})
					if err != nil {
						return fmt.Errorf("experiments list: %w", err)
					}

					return d.PrintOutput(paginated, *output.Output, *output.Pretty)
				}

				resp, err := client.GetAppStoreVersionExperimentsV2(requestCtx, resolvedAppID, opts...)
				if err != nil {
					return fmt.Errorf("experiments list: failed to fetch: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			trimmedVersionID := strings.TrimSpace(*versionID)

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("experiments list: %w", err)
			}

			requestCtx, cancel := d.ReadSequenceTimeout(ctx)
			defer cancel()

			opts := []asc.AppStoreVersionExperimentsOption{
				asc.Limit[asc.AppStoreVersionExperimentsOption](*limit),
				asc.NextURL[asc.AppStoreVersionExperimentsOption](*next),
				asc.WithAppStoreVersionExperimentsState(stateValues),
			}

			if *paginate {
				paginateOpts := append(opts, asc.Limit[asc.AppStoreVersionExperimentsOption](productPagesMaxLimit))
				firstPage, err := client.GetAppStoreVersionExperiments(requestCtx, trimmedVersionID, paginateOpts...)
				if err != nil {
					return fmt.Errorf("experiments list: failed to fetch: %w", err)
				}

				paginated, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
					return client.GetAppStoreVersionExperiments(ctx, trimmedVersionID, asc.NextURL[asc.AppStoreVersionExperimentsOption](nextURL))
				})
				if err != nil {
					return fmt.Errorf("experiments list: %w", err)
				}

				return d.PrintOutput(paginated, *output.Output, *output.Pretty)
			}

			resp, err := client.GetAppStoreVersionExperiments(requestCtx, trimmedVersionID, opts...)
			if err != nil {
				return fmt.Errorf("experiments list: failed to fetch: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newExperimentsGetCommand returns the experiments view subcommand.
func newExperimentsGetCommand(d *shared.Deps) *ffcli.Command {
	var v2 *bool

	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		FlagSetName: "experiments view",
		Name:        "view",
		ShortUsage:  "asc product-pages experiments view --experiment-id \"EXPERIMENT_ID\" [--v2]",
		ShortHelp:   "View an experiment by ID.",
		LongHelp: `View an experiment by ID.

Examples:
  asc product-pages experiments view --experiment-id "EXPERIMENT_ID"
  asc product-pages experiments view --experiment-id "EXPERIMENT_ID" --v2`,
		IDFlag:             "experiment-id",
		IDUsage:            "Experiment ID",
		IDType:             "appStoreVersionExperiments",
		RequiredDiagnostic: true,
		ErrorPrefix:        "experiments view",
		Deps:               d,
		Flags: func(fs *flag.FlagSet) func() error {
			v2 = fs.Bool("v2", false, "Use v2 experiments endpoint")
			return nil
		},
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			if *v2 {
				return client.GetAppStoreVersionExperimentV2(ctx, id)
			}
			return client.GetAppStoreVersionExperiment(ctx, id)
		},
	})
}

// newExperimentsCreateCommand returns the experiments create subcommand.
func newExperimentsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("experiments create", flag.ExitOnError)

	versionID := shared.BindResourceIDFlag(fs, "version-id", "appStoreVersions", "App Store version ID (v1 experiments)")
	appID := fs.String("app", "", "App Store Connect app ID (v2 experiments)")
	platform := fs.String("platform", "", "Platform: IOS, MAC_OS, TV_OS, VISION_OS (v2 experiments)")
	name := fs.String("name", "", "Experiment name")
	trafficProportion := fs.String("traffic-proportion", "", "Traffic proportion (integer)")
	output := d.BindOutputFlags(fs)
	v2 := fs.Bool("v2", false, "Use v2 experiments endpoint")

	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc product-pages experiments create --name \"NAME\" --traffic-proportion 25 [--version-id \"VERSION_ID\" | --v2 --app \"APP_ID\" --platform IOS]",
		ShortHelp:  "Create an experiment.",
		LongHelp: `Create an experiment.

Examples:
  asc product-pages experiments create --version-id "VERSION_ID" --name "Icon Test" --traffic-proportion 25
  asc product-pages experiments create --v2 --app "APP_ID" --platform IOS --name "Icon Test" --traffic-proportion 25`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if *v2 && shared.FlagProvided(fs, "version-id") {
				return d.UsageError("--version-id cannot be used with --v2; v2 experiments are created by app: asc product-pages experiments create --v2 --app APP_ID --platform IOS")
			}
			if !*v2 && shared.FlagProvided(fs, "platform") {
				return d.UsageError("--platform requires --v2; run asc product-pages experiments create --v2 --app APP_ID --platform IOS, or omit --platform for v1 experiments")
			}
			nameValue := strings.TrimSpace(*name)
			if nameValue == "" {
				return d.RequiredFlag("--name")
			}

			trafficValue, err := parseTrafficProportion(*trafficProportion)
			if err != nil {
				fmt.Fprintln(d.IO.ErrOut, "Error:", err)
				return shared.HelpErrorFor(err)
			}

			if *v2 {
				resolvedAppID := d.ResolveAppID(*appID)
				if resolvedAppID == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
					return shared.MissingRequiredUsageError("--app")
				}

				platformValue, err := shared.NormalizePlatform(*platform)
				if err != nil {
					fmt.Fprintln(d.IO.ErrOut, "Error:", err)
					return shared.HelpErrorFor(err)
				}

				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("experiments create: %w", err)
				}

				requestCtx, cancel := d.Timeout(ctx)
				defer cancel()

				resp, err := client.CreateAppStoreVersionExperimentV2(requestCtx, resolvedAppID, platformValue, nameValue, trafficValue)
				if err != nil {
					return fmt.Errorf("experiments create: failed to create: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			if err := experimentsAppRequiresV2(d, fs, "create", experimentsCreateV2Flags); err != nil {
				return err
			}
			trimmedVersionID := strings.TrimSpace(*versionID)
			if trimmedVersionID == "" {
				return experimentsVersionIDRequired(d, experimentsCreateV2Flags)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("experiments create: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.CreateAppStoreVersionExperiment(requestCtx, trimmedVersionID, nameValue, trafficValue)
			if err != nil {
				return fmt.Errorf("experiments create: failed to create: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newExperimentsUpdateCommand returns the experiments update subcommand.
func newExperimentsUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("experiments update", flag.ExitOnError)

	experimentID := shared.BindResourceIDFlag(fs, "experiment-id", "appStoreVersionExperiments", "Experiment ID")
	name := fs.String("name", "", "Update experiment name")
	trafficProportion := fs.String("traffic-proportion", "", "Update traffic proportion (integer)")
	var started shared.OptionalBool
	fs.Var(&started, "started", "Start or stop the experiment: true or false")
	output := d.BindOutputFlags(fs)
	v2 := fs.Bool("v2", false, "Use v2 experiments endpoint")

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc product-pages experiments update --experiment-id \"EXPERIMENT_ID\" [--name \"NAME\"] [--traffic-proportion 25] [--started true|false] [--v2]",
		ShortHelp:  "Update an experiment.",
		LongHelp: `Update an experiment.

Examples:
  asc product-pages experiments update --experiment-id "EXPERIMENT_ID" --name "Updated"
  asc product-pages experiments update --experiment-id "EXPERIMENT_ID" --traffic-proportion 50
  asc product-pages experiments update --experiment-id "EXPERIMENT_ID" --started true
  asc product-pages experiments update --experiment-id "EXPERIMENT_ID" --v2 --name "Updated"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedID := strings.TrimSpace(*experimentID)
			if trimmedID == "" {
				return d.RequiredFlag("--experiment-id")
			}

			attrsName := strings.TrimSpace(*name)
			var trafficPtr *int
			if strings.TrimSpace(*trafficProportion) != "" {
				value, err := parseTrafficProportion(*trafficProportion)
				if err != nil {
					fmt.Fprintln(d.IO.ErrOut, "Error:", err)
					return shared.HelpErrorFor(err)
				}
				trafficPtr = &value
			}

			if attrsName == "" && trafficPtr == nil && !started.IsSet() {
				return d.UpdateFlagRequired(fs, name, trafficProportion, &started)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("experiments update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if *v2 {
				attrs := asc.AppStoreVersionExperimentV2UpdateAttributes{}
				if attrsName != "" {
					attrs.Name = &attrsName
				}
				if trafficPtr != nil {
					attrs.TrafficProportion = trafficPtr
				}
				if started.IsSet() {
					value := started.Value()
					attrs.Started = &value
				}

				resp, err := client.UpdateAppStoreVersionExperimentV2(requestCtx, trimmedID, attrs)
				if err != nil {
					return fmt.Errorf("experiments update: failed to update: %w", err)
				}

				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			attrs := asc.AppStoreVersionExperimentUpdateAttributes{}
			if attrsName != "" {
				attrs.Name = &attrsName
			}
			if trafficPtr != nil {
				attrs.TrafficProportion = trafficPtr
			}
			if started.IsSet() {
				value := started.Value()
				attrs.Started = &value
			}

			resp, err := client.UpdateAppStoreVersionExperiment(requestCtx, trimmedID, attrs)
			if err != nil {
				return fmt.Errorf("experiments update: failed to update: %w", err)
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// newExperimentsDeleteCommand returns the experiments delete subcommand.
func newExperimentsDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("experiments delete", flag.ExitOnError)

	experimentID := shared.BindResourceIDFlag(fs, "experiment-id", "appStoreVersionExperiments", "Experiment ID")
	confirm := fs.Bool("confirm", false, "Confirm deletion")
	output := d.BindOutputFlags(fs)
	v2 := fs.Bool("v2", false, "Use v2 experiments endpoint")

	return &ffcli.Command{
		Name:       "delete",
		ShortUsage: "asc product-pages experiments delete --experiment-id \"EXPERIMENT_ID\" --confirm [--v2]",
		ShortHelp:  "Delete an experiment.",
		LongHelp: `Delete an experiment.

Examples:
  asc product-pages experiments delete --experiment-id "EXPERIMENT_ID" --confirm
  asc product-pages experiments delete --experiment-id "EXPERIMENT_ID" --confirm --v2`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			trimmedID := strings.TrimSpace(*experimentID)
			if trimmedID == "" {
				return d.RequiredFlag("--experiment-id")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("experiments delete: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if *v2 {
				if err := client.DeleteAppStoreVersionExperimentV2(requestCtx, trimmedID); err != nil {
					return fmt.Errorf("experiments delete: failed to delete: %w", err)
				}
			} else {
				if err := client.DeleteAppStoreVersionExperiment(requestCtx, trimmedID); err != nil {
					return fmt.Errorf("experiments delete: failed to delete: %w", err)
				}
			}

			result := &asc.DeleteResult{ID: trimmedID, Deleted: true}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

var experimentStateValues = map[string]struct{}{
	"PREPARE_FOR_SUBMISSION": {},
	"READY_FOR_REVIEW":       {},
	"WAITING_FOR_REVIEW":     {},
	"IN_REVIEW":              {},
	"ACCEPTED":               {},
	"APPROVED":               {},
	"REJECTED":               {},
	"COMPLETED":              {},
	"STOPPED":                {},
}

func normalizeExperimentStates(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	for _, value := range values {
		if _, ok := experimentStateValues[value]; !ok {
			return nil, fmt.Errorf("--state must be one of: %s", strings.Join(experimentStateList(), ", "))
		}
	}
	return values, nil
}

func experimentStateList() []string {
	return []string{
		"PREPARE_FOR_SUBMISSION",
		"READY_FOR_REVIEW",
		"WAITING_FOR_REVIEW",
		"IN_REVIEW",
		"ACCEPTED",
		"APPROVED",
		"REJECTED",
		"COMPLETED",
		"STOPPED",
	}
}

func parseTrafficProportion(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, requiredflag.New("--traffic-proportion")
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("--traffic-proportion must be an integer")
	}
	if value < 0 {
		return 0, fmt.Errorf("--traffic-proportion must be 0 or greater")
	}
	return value, nil
}
