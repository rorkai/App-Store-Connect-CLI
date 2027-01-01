package feedback

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

type listCommandFlags struct {
	appID              *string
	output             shared.OutputFlags
	includeScreenshots *bool
	deviceModel        *string
	osVersion          *string
	appPlatform        *string
	devicePlatform     *string
	buildID            *string
	buildPreRelease    *string
	tester             *string
	include            *string
	includedFields     *shared.IncludedFieldFlags
	sort               *string
	limit              *int
	next               *string
	paginate           *bool
}

func bindListCommandFlags(d *shared.Deps, fs *flag.FlagSet) listCommandFlags {
	flags := listCommandFlags{
		appID:              shared.BindResourceIDFlag(fs, "app", "apps", "App Store Connect app ID or bundle ID (or ASC_APP_ID env)"),
		output:             d.BindOutputFlags(fs),
		includeScreenshots: fs.Bool("include-screenshots", false, "Include screenshot URLs in feedback output"),
		deviceModel:        fs.String("device-model", "", "Filter by device model(s), comma-separated"),
		osVersion:          fs.String("os-version", "", "Filter by OS version(s), comma-separated"),
		appPlatform:        fs.String("app-platform", "", "Filter by one app platform (IOS, MAC_OS, TV_OS, VISION_OS)"),
		devicePlatform:     fs.String("device-platform", "", "Filter by one device platform (IOS, MAC_OS, TV_OS, VISION_OS)"),
		buildID:            shared.BindResourceIDFlag(fs, "build-id", "builds", "Filter by one build ID"),
		buildPreRelease:    fs.String("build-pre-release-version", "", "Filter by pre-release version ID(s), comma-separated"),
		tester:             fs.String("tester", "", "Filter by tester ID(s), comma-separated"),
		include:            fs.String("include", "", "Include related resources, comma-separated (build, tester)"),
		includedFields:     shared.BindIncludedFieldFlagsExcept(fs, map[string]string{"build": "builds", "tester": "betaTesters"}, map[string][]string{"betaTesters": {"appDevices"}}), // Apple rejects spec value appDevices here: 400 "is not a valid field name".
		sort:               fs.String("sort", "", "Sort by createdDate or -createdDate"),
		limit:              fs.Int("limit", 0, shared.LimitFlagUsage(200)),
		next:               fs.String("next", "", shared.NextFlagUsage),
		paginate:           fs.Bool("paginate", false, shared.PaginateFlagUsage),
	}
	shared.BindFlagAlias(fs, "build", "build-id")
	return flags
}

// NewListCommand builds a feedback list command with configurable help and
// warnings on d.
func NewListCommand(d *shared.Deps, config shared.ListCommandConfig) *ffcli.Command {
	name := strings.TrimSpace(config.Name)
	if name == "" {
		name = "feedback"
	}
	usageFunc := config.UsageFunc
	if usageFunc == nil {
		usageFunc = d.DefaultUsageFunc
	}

	fs := d.NewFlagSet(name, flag.ExitOnError)
	flags := bindListCommandFlags(d, fs)

	return &ffcli.Command{
		Name:       name,
		ShortUsage: config.ShortUsage,
		ShortHelp:  config.ShortHelp,
		LongHelp:   config.LongHelp,
		FlagSet:    fs,
		UsageFunc:  usageFunc,
		Exec: func(ctx context.Context, args []string) error {
			return runListCommand(ctx, d, config, fs, flags)
		},
	}
}

func runListCommand(ctx context.Context, d *shared.Deps, config shared.ListCommandConfig, fs *flag.FlagSet, flags listCommandFlags) error {
	prefix := strings.TrimSpace(config.ErrorPrefix)
	if prefix == "" {
		prefix = "feedback"
	}

	if err := d.ValidatePaginationFlags(ctx, fs, prefix, 200, "include-screenshots", "device-model", "os-version", "app-platform", "device-platform", "build-id", "build-pre-release-version", "tester", "include", "sort"); err != nil {
		return err
	}

	appSelector := d.ResolveAppSelector(*flags.appID)
	resolvedAppID := appSelector.Value
	if resolvedAppID == "" && strings.TrimSpace(*flags.next) == "" {
		fmt.Fprintf(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)\n\n")
		return shared.MissingRequiredUsageError("--app")
	}

	if err := shared.ValidateSort(*flags.sort, "createdDate", "-createdDate"); err != nil {
		return d.UsageErr(fmt.Errorf("%s: %w", prefix, err))
	}
	if err := shared.ValidateBetaFeedbackPlatformFilters(*flags.appPlatform, *flags.devicePlatform); err != nil {
		return d.UsageErr(fmt.Errorf("%s: %w", prefix, err))
	}
	if *flags.buildID != "" && len(shared.SplitCSV(*flags.buildID)) != 1 {
		return d.InvalidUsageErrorf("%s: --build-id accepts one build; run a separate request for each build", prefix)
	}
	if err := shared.ValidateInclude(flags.include, "build", "tester"); err != nil {
		fmt.Fprintf(d.IO.ErrOut, "Error: %s\n\n", err)
		return shared.HelpErrorFor(err)
	}
	included, err := flags.includedFields.ResolveWith(d, prefix, *flags.next, shared.SplitCSV(*flags.include))
	if err != nil {
		return err
	}

	client, err := d.Client()
	if err != nil {
		return fmt.Errorf("%s: %w", prefix, err)
	}

	requestCtx, cancel := d.Timeout(ctx)
	defer cancel()

	if strings.TrimSpace(*flags.next) == "" {
		appSelector, err = shared.ResolveBuildReadApp(requestCtx, client, appSelector, *flags.buildID)
		if err != nil {
			return fmt.Errorf("%s: %w", prefix, err)
		}
		resolvedAppID, err = shared.ResolveAppBundleIDSelector(requestCtx, client, appSelector.Value)
		if err != nil {
			return fmt.Errorf("%s: %w", prefix, err)
		}
	}

	opts := []asc.FeedbackOption{
		asc.WithFeedbackDeviceModels(shared.SplitCSV(*flags.deviceModel)),
		asc.WithFeedbackOSVersions(shared.SplitCSV(*flags.osVersion)),
		asc.WithFeedbackAppPlatforms(shared.SplitCSVUpper(*flags.appPlatform)),
		asc.WithFeedbackDevicePlatforms(shared.SplitCSVUpper(*flags.devicePlatform)),
		asc.WithFeedbackBuildIDs(shared.SplitCSV(*flags.buildID)),
		asc.WithFeedbackBuildPreReleaseVersionIDs(shared.SplitCSV(*flags.buildPreRelease)),
		asc.WithFeedbackTesterIDs(shared.SplitCSV(*flags.tester)),
		asc.WithFeedbackInclude(shared.SplitCSV(*flags.include)),
		asc.WithIncludedFields[asc.FeedbackOption](included),
		asc.Limit[asc.FeedbackOption](*flags.limit),
		asc.NextURL[asc.FeedbackOption](*flags.next),
	}
	if strings.TrimSpace(*flags.sort) != "" {
		opts = append(opts, asc.WithFeedbackSort(*flags.sort))
	}
	if *flags.includeScreenshots {
		opts = append(opts, asc.WithFeedbackIncludeScreenshots())
	}

	if *flags.paginate {
		paginateOpts := append(opts, asc.Limit[asc.FeedbackOption](200))
		firstPage, err := client.GetFeedback(requestCtx, resolvedAppID, paginateOpts...)
		if err != nil {
			return fmt.Errorf("%s: failed to fetch: %w", prefix, err)
		}

		feedback, err := asc.PaginateAll(requestCtx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
			return client.GetFeedback(ctx, resolvedAppID, asc.NextURL[asc.FeedbackOption](nextURL))
		})
		if err != nil {
			return fmt.Errorf("%s: %w", prefix, err)
		}

		return d.PrintOutput(feedback, *flags.output.Output, *flags.output.Pretty)
	}

	feedback, err := client.GetFeedback(requestCtx, resolvedAppID, opts...)
	if err != nil {
		return fmt.Errorf("%s: failed to fetch: %w", prefix, err)
	}

	return d.PrintOutput(feedback, *flags.output.Output, *flags.output.Pretty)
}
