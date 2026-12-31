package testflight

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/peterbourgon/ff/v3/ffcli"
	"gopkg.in/yaml.v3"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

// TestFlightConfig is the YAML export schema for TestFlight config.
type TestFlightConfig struct {
	App     TestFlightAppConfig      `yaml:"app"`
	Groups  []TestFlightGroupConfig  `yaml:"groups"`
	Builds  []TestFlightBuildConfig  `yaml:"builds,omitempty"`
	Testers []TestFlightTesterConfig `yaml:"testers,omitempty"`
}

// TestFlightAppConfig describes the app metadata.
type TestFlightAppConfig struct {
	ID       string `yaml:"id"`
	Name     string `yaml:"name"`
	BundleID string `yaml:"bundleId"`
}

// TestFlightGroupConfig describes TestFlight beta groups.
type TestFlightGroupConfig struct {
	ID                string                       `yaml:"id"`
	Name              string                       `yaml:"name"`
	IsInternalGroup   bool                         `yaml:"isInternalGroup"`
	PublicLinkEnabled bool                         `yaml:"publicLinkEnabled,omitempty"`
	PublicLinkLimit   *int                         `yaml:"publicLinkLimit,omitempty"`
	FeedbackEnabled   bool                         `yaml:"feedbackEnabled"`
	Builds            []string                     `yaml:"builds,omitempty"`
	BuildDetails      []TestFlightGroupBuildDetail `yaml:"buildDetails,omitempty"`
}

// TestFlightGroupBuildDetail describes build identifiers with human-readable metadata.
type TestFlightGroupBuildDetail struct {
	ID              string `yaml:"id"`
	BuildNumber     string `yaml:"buildNumber"`
	ProcessingState string `yaml:"processingState,omitempty"`
	UploadedDate    string `yaml:"uploadedDate,omitempty"`
}

// TestFlightBuildConfig describes build metadata and group assignments.
type TestFlightBuildConfig struct {
	ID              string   `yaml:"id"`
	Version         string   `yaml:"version"`
	UploadedDate    string   `yaml:"uploadedDate"`
	ProcessingState string   `yaml:"processingState"`
	Groups          []string `yaml:"groups,omitempty"`
}

// TestFlightTesterConfig describes tester metadata and group memberships.
type TestFlightTesterConfig struct {
	ID     string   `yaml:"id"`
	Email  string   `yaml:"email,omitempty"`
	Name   string   `yaml:"name,omitempty"`
	State  string   `yaml:"state"`
	Groups []string `yaml:"groups,omitempty"`
}

type testFlightPullOptions struct {
	includeBuilds  bool
	includeTesters bool
	groupFilter    string
	buildFilters   []string
	testerFilters  []string
}

type testFlightSyncClient interface {
	GetApp(ctx context.Context, appID string) (*asc.AppResponse, error)
	GetBetaGroups(ctx context.Context, appID string, opts ...asc.BetaGroupsOption) (*asc.BetaGroupsResponse, error)
	GetBetaGroupBuilds(ctx context.Context, groupID string, opts ...asc.BetaGroupBuildsOption) (*asc.BuildsResponse, error)
	GetBetaGroupTesters(ctx context.Context, groupID string, opts ...asc.BetaGroupTestersOption) (*asc.BetaTestersResponse, error)
}

// newTestFlightSyncCommand returns the testflight sync command group.
func newTestFlightSyncCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "sync",
		ShortUsage: "asc testflight sync <subcommand> [flags]",
		ShortHelp:  "Sync TestFlight configuration.",
		LongHelp: `Sync TestFlight configuration.

Examples:
  asc testflight sync pull --app "APP_ID" --output "./testflight.yaml"`,
	},
		newTestFlightSyncPullCommand(d),
	)
}

// newTestFlightSyncPullCommand exports TestFlight config to YAML.
func newTestFlightSyncPullCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("pull", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID, bundle ID, or exact app name (or ASC_APP_ID env)")
	output := fs.String("output", "", "Output file path for YAML (required)")
	includeBuilds := fs.Bool("include-builds", false, "Include builds and group assignments")
	includeTesters := fs.Bool("include-testers", false, "Include testers and group memberships")
	groupFilter := shared.BindResourceIDFlag(fs, "group", "betaGroups", "Filter to a specific beta group (name or ID)")
	buildFilter := fs.String("build-id", "", "Filter to build ID(s), comma-separated")
	shared.BindFlagAlias(fs, "build", "build-id")
	testerFilter := fs.String("tester", "", "Filter to tester ID(s) or emails, comma-separated")
	pretty := shared.BindPrettyJSONFlag(fs)

	return &ffcli.Command{
		Name:       "pull",
		ShortUsage: "asc testflight sync pull [flags]",
		ShortHelp:  "Export TestFlight configuration to YAML.",
		LongHelp: `Export TestFlight configuration to YAML.

Examples:
  asc testflight sync pull --app "APP_ID" --output "./testflight.yaml"
  asc testflight sync pull --app "APP_ID" --output "./testflight.yaml" --include-builds
  asc testflight sync pull --app "APP_ID" --output "./testflight.yaml" --include-builds --include-testers`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := d.RejectOutputFormatAsPath(*output, ""); err != nil {
				return err
			}
			appSelector := d.ResolveAppSelector(*appID)
			resolvedAppID := appSelector.Value
			if resolvedAppID == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)\n\n")
				return shared.MissingRequiredUsageError("--app")
			}

			outputValue := strings.TrimSpace(*output)
			if outputValue == "" {
				fmt.Fprintf(d.IO.ErrOut, "Error: --output is required\n\n")
				return shared.MissingRequiredUsageError("--output")
			}

			if err := d.RejectBlankFlags(fs, "group", "build-id", "tester"); err != nil {
				return err
			}
			buildFilters := shared.SplitCSV(*buildFilter)
			testerFilters := shared.SplitCSV(*testerFilter)
			if len(buildFilters) > 0 && !*includeBuilds {
				fmt.Fprintf(d.IO.ErrOut, "Error: --build-id requires --include-builds\n\n")
				return shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticConflictingInput, "--build-id")
			}
			if len(testerFilters) > 0 && !*includeTesters {
				fmt.Fprintf(d.IO.ErrOut, "Error: --tester requires --include-testers\n\n")
				return shared.WithDiagnostic(flag.ErrHelp, shared.DiagnosticConflictingInput, "--tester")
			}

			outputRoot, outputName, err := openTestFlightOutput(d, outputValue)
			if err != nil {
				return fmt.Errorf("testflight sync pull: %w", err)
			}
			defer func() { _ = outputRoot.Close() }()

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("testflight sync pull: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resolvedAppID, err = shared.ResolveScopedAppID(requestCtx, client, appSelector)
			if err != nil {
				return fmt.Errorf("testflight sync pull: %w", err)
			}

			options := testFlightPullOptions{
				includeBuilds:  *includeBuilds,
				includeTesters: *includeTesters,
				groupFilter:    strings.TrimSpace(*groupFilter),
				buildFilters:   buildFilters,
				testerFilters:  testerFilters,
			}

			config, err := pullTestFlightConfig(requestCtx, client, resolvedAppID, options)
			if err != nil {
				return fmt.Errorf("testflight sync pull: %w", err)
			}

			if err := writeTestFlightConfigYAML(outputRoot, outputName, config); err != nil {
				return fmt.Errorf("testflight sync pull: %w", err)
			}

			summary := asc.TestFlightSyncSummary{
				File:    filepath.Clean(outputValue),
				App:     config.App.Name,
				Groups:  len(config.Groups),
				Builds:  len(config.Builds),
				Testers: len(config.Testers),
			}

			return d.PrintOutput(summary, "json", *pretty)
		},
	}
}

func pullTestFlightConfig(ctx context.Context, client testFlightSyncClient, appID string, opts testFlightPullOptions) (*TestFlightConfig, error) {
	if client == nil {
		return nil, fmt.Errorf("client is %w", inputerror.ErrRequired)
	}
	ctx = asc.WithNoRedirectReads(ctx)

	type appResult struct {
		resp *asc.AppResponse
		err  error
	}
	appDone := make(chan appResult, 1)
	go func() {
		resp, err := client.GetApp(ctx, appID)
		appDone <- appResult{resp, err}
	}()

	groupFirstPage, groupErr := client.GetBetaGroups(ctx, appID, asc.Limit[asc.BetaGroupsOption](200))
	var groupResp *asc.BetaGroupsResponse
	if groupErr == nil {
		groupResp, groupErr = paginateBetaGroups(ctx, client, appID, groupFirstPage)
	}
	app := <-appDone
	if app.err != nil {
		return nil, fmt.Errorf("fetch app: %w", app.err)
	}
	appConfig := TestFlightAppConfig{
		ID:       app.resp.Data.ID,
		Name:     app.resp.Data.Attributes.Name,
		BundleID: app.resp.Data.Attributes.BundleID,
	}
	if groupErr != nil {
		return nil, fmt.Errorf("fetch beta groups: %w", groupErr)
	}
	filteredGroups, err := filterBetaGroups(groupResp.Data, opts.groupFilter)
	if err != nil {
		return nil, err
	}

	// Builds tasks come before testers tasks so the lowest failing index keeps
	// the serial error precedence while both phases share one bounded pool.
	var tasks []func(context.Context) error
	buildResponses := make([]*asc.BuildsResponse, len(filteredGroups))
	testerResponses := make([]*asc.BetaTestersResponse, len(filteredGroups))
	if opts.includeBuilds {
		for i, group := range filteredGroups {
			tasks = append(tasks, func(ctx context.Context) error {
				firstPage, err := client.GetBetaGroupBuilds(ctx, group.ID, asc.Limit[asc.BetaGroupBuildsOption](200))
				if err != nil {
					return err
				}
				buildResponses[i], err = paginateBetaGroupBuilds(ctx, client, group.ID, firstPage)
				return err
			})
		}
	}
	buildTaskCount := len(tasks)
	if opts.includeTesters {
		for i, group := range filteredGroups {
			tasks = append(tasks, func(ctx context.Context) error {
				firstPage, err := client.GetBetaGroupTesters(ctx, group.ID, asc.Limit[asc.BetaGroupTestersOption](200))
				if err != nil {
					return err
				}
				testerResponses[i], err = paginateBetaGroupTesters(ctx, client, group.ID, firstPage)
				return err
			})
		}
	}
	failedTask, fetchErr := runTestFlightGroupFetches(ctx, tasks)
	if fetchErr != nil && failedTask < buildTaskCount {
		return nil, fmt.Errorf("fetch beta group builds: %w", fetchErr)
	}

	buildConfigs := make(map[string]*TestFlightBuildConfig)
	groupBuilds := make(map[string][]string)
	if opts.includeBuilds {
		for i, group := range filteredGroups {
			buildResp := buildResponses[i]
			for _, build := range buildResp.Data {
				groupBuilds[group.ID] = append(groupBuilds[group.ID], build.ID)
				cfg := buildConfigs[build.ID]
				if cfg == nil {
					cfg = &TestFlightBuildConfig{
						ID:              build.ID,
						Version:         build.Attributes.Version,
						UploadedDate:    build.Attributes.UploadedDate,
						ProcessingState: build.Attributes.ProcessingState,
					}
					buildConfigs[build.ID] = cfg
				}
				cfg.Groups = append(cfg.Groups, group.ID)
			}
		}

		if err := applyBuildFilter(buildConfigs, groupBuilds, opts.buildFilters); err != nil {
			return nil, err
		}
	}
	if fetchErr != nil {
		return nil, fmt.Errorf("fetch beta group testers: %w", fetchErr)
	}

	testerConfigs := make(map[string]*TestFlightTesterConfig)
	if opts.includeTesters {
		for i, group := range filteredGroups {
			testerResp := testerResponses[i]
			for _, tester := range testerResp.Data {
				cfg := testerConfigs[tester.ID]
				if cfg == nil {
					cfg = &TestFlightTesterConfig{
						ID:    tester.ID,
						Email: tester.Attributes.Email,
						Name:  formatTesterName(tester.Attributes.FirstName, tester.Attributes.LastName),
						State: string(tester.Attributes.State),
					}
					testerConfigs[tester.ID] = cfg
				}
				cfg.Groups = append(cfg.Groups, group.ID)
			}
		}

		if err := applyTesterFilter(testerConfigs, opts.testerFilters); err != nil {
			return nil, err
		}
	}

	groupConfigs := make([]TestFlightGroupConfig, 0, len(filteredGroups))
	for _, group := range filteredGroups {
		attrs := group.Attributes
		cfg := TestFlightGroupConfig{
			ID:                group.ID,
			Name:              attrs.Name,
			IsInternalGroup:   attrs.IsInternalGroup,
			PublicLinkEnabled: attrs.PublicLinkEnabled,
			FeedbackEnabled:   attrs.FeedbackEnabled,
		}
		if attrs.PublicLinkLimitEnabled && attrs.PublicLinkLimit > 0 {
			limit := attrs.PublicLinkLimit
			cfg.PublicLinkLimit = &limit
		}
		if opts.includeBuilds {
			cfg.Builds = uniqueSortedStrings(groupBuilds[group.ID])
			cfg.BuildDetails = buildDetailsForIDs(cfg.Builds, buildConfigs)
		}
		groupConfigs = append(groupConfigs, cfg)
	}
	sort.Slice(groupConfigs, func(i, j int) bool {
		if groupConfigs[i].Name == groupConfigs[j].Name {
			return groupConfigs[i].ID < groupConfigs[j].ID
		}
		return groupConfigs[i].Name < groupConfigs[j].Name
	})

	config := &TestFlightConfig{
		App:    appConfig,
		Groups: groupConfigs,
	}

	if opts.includeBuilds {
		config.Builds = buildConfigsFromMap(buildConfigs)
	}
	if opts.includeTesters {
		config.Testers = testerConfigsFromMap(testerConfigs)
	}

	return config, nil
}

const testFlightGroupFetchConcurrency = 4

// runTestFlightGroupFetches runs tasks on a bounded worker pool and returns the
// lowest-index error, so completion timing cannot change error precedence.
func runTestFlightGroupFetches(ctx context.Context, tasks []func(context.Context) error) (int, error) {
	workCtx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	results := make([]chan error, len(tasks))
	jobs := make(chan int, len(tasks))
	for i := range tasks {
		results[i] = make(chan error, 1)
		jobs <- i
	}
	close(jobs)
	for range min(testFlightGroupFetchConcurrency, len(tasks)) {
		workers.Go(func() {
			for i := range jobs {
				if err := workCtx.Err(); err != nil {
					results[i] <- err
					continue
				}
				results[i] <- tasks[i](workCtx)
			}
		})
	}
	for i, done := range results {
		if err := <-done; err != nil {
			return i, err
		}
	}
	return -1, nil
}

func paginateBetaGroups(ctx context.Context, client testFlightSyncClient, appID string, firstPage *asc.BetaGroupsResponse) (*asc.BetaGroupsResponse, error) {
	if firstPage == nil {
		return &asc.BetaGroupsResponse{}, nil
	}
	allPages, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		scopedURL, err := asc.ScopedContinuationURL(nextURL, fmt.Sprintf("/v1/apps/%s/betaGroups", strings.TrimSpace(appID)))
		if err != nil {
			return nil, err
		}
		return client.GetBetaGroups(ctx, appID, asc.NextURL[asc.BetaGroupsOption](scopedURL))
	})
	if err != nil {
		return nil, err
	}
	if allPages == nil {
		return &asc.BetaGroupsResponse{}, nil
	}
	resp, ok := allPages.(*asc.BetaGroupsResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected beta groups response type")
	}
	return resp, nil
}

func paginateBetaGroupBuilds(ctx context.Context, client testFlightSyncClient, groupID string, firstPage *asc.BuildsResponse) (*asc.BuildsResponse, error) {
	if firstPage == nil {
		return &asc.BuildsResponse{}, nil
	}
	allPages, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		scopedURL, err := asc.ScopedContinuationURL(nextURL, fmt.Sprintf("/v1/betaGroups/%s/builds", strings.TrimSpace(groupID)))
		if err != nil {
			return nil, err
		}
		return client.GetBetaGroupBuilds(ctx, groupID, asc.NextURL[asc.BetaGroupBuildsOption](scopedURL))
	})
	if err != nil {
		return nil, err
	}
	if allPages == nil {
		return &asc.BuildsResponse{}, nil
	}
	resp, ok := allPages.(*asc.BuildsResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected beta group builds response type")
	}
	return resp, nil
}

func paginateBetaGroupTesters(ctx context.Context, client testFlightSyncClient, groupID string, firstPage *asc.BetaTestersResponse) (*asc.BetaTestersResponse, error) {
	if firstPage == nil {
		return &asc.BetaTestersResponse{}, nil
	}
	allPages, err := asc.PaginateAll(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		scopedURL, err := asc.ScopedContinuationURL(nextURL, fmt.Sprintf("/v1/betaGroups/%s/betaTesters", strings.TrimSpace(groupID)))
		if err != nil {
			return nil, err
		}
		return client.GetBetaGroupTesters(ctx, groupID, asc.NextURL[asc.BetaGroupTestersOption](scopedURL))
	})
	if err != nil {
		return nil, err
	}
	if allPages == nil {
		return &asc.BetaTestersResponse{}, nil
	}
	resp, ok := allPages.(*asc.BetaTestersResponse)
	if !ok {
		return nil, fmt.Errorf("unexpected beta group testers response type")
	}
	return resp, nil
}

func filterBetaGroups(groups []asc.Resource[asc.BetaGroupAttributes], filter string) ([]asc.Resource[asc.BetaGroupAttributes], error) {
	trimmed := strings.TrimSpace(filter)
	if trimmed == "" {
		return groups, nil
	}

	for _, group := range groups {
		if group.ID == trimmed {
			return []asc.Resource[asc.BetaGroupAttributes]{group}, nil
		}
	}

	matches := make([]asc.Resource[asc.BetaGroupAttributes], 0, 1)
	for _, normalize := range []func(string) string{strings.TrimSpace, shared.NormalizeBetaGroupName} {
		for _, group := range groups {
			if strings.EqualFold(normalize(group.Attributes.Name), normalize(trimmed)) {
				matches = append(matches, group)
			}
		}
		if len(matches) > 0 {
			break
		}
	}

	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("beta group %q not found", trimmed)
	case 1:
		return matches, nil
	default:
		candidates := make([]shared.AmbiguousCandidate, 0, len(matches))
		for _, group := range matches {
			kind := "external"
			if group.Attributes.IsInternalGroup {
				kind = "internal"
			}
			candidates = append(candidates, shared.AmbiguousCandidate{
				ID:    strings.TrimSpace(group.ID),
				Label: strings.TrimSpace(group.Attributes.Name),
				Extra: kind,
			})
		}
		return nil, shared.AmbiguousError("beta group", "--group", trimmed, candidates)
	}
}

func applyBuildFilter(builds map[string]*TestFlightBuildConfig, groupBuilds map[string][]string, filters []string) error {
	filters = normalizeFilters(filters)
	if len(filters) == 0 {
		return nil
	}

	filterSet := make(map[string]struct{}, len(filters))
	for _, value := range filters {
		filterSet[value] = struct{}{}
	}

	missing := make([]string, 0)
	for value := range filterSet {
		if _, ok := builds[value]; !ok {
			missing = append(missing, value)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("build filter not found: %s", strings.Join(missing, ", "))
	}

	for id := range builds {
		if _, ok := filterSet[id]; !ok {
			delete(builds, id)
		}
	}

	for groupID, ids := range groupBuilds {
		groupBuilds[groupID] = filterStringsBySet(ids, filterSet)
	}

	return nil
}

func applyTesterFilter(testers map[string]*TestFlightTesterConfig, filters []string) error {
	filters = normalizeFilters(filters)
	if len(filters) == 0 {
		return nil
	}

	filterSet := make(map[string]struct{}, len(filters))
	for _, value := range filters {
		filterSet[strings.ToLower(value)] = struct{}{}
	}

	matched := make(map[string]struct{})
	for _, tester := range testers {
		if testerMatchesFilter(tester, filterSet) {
			matched[strings.ToLower(tester.ID)] = struct{}{}
			if tester.Email != "" {
				matched[strings.ToLower(tester.Email)] = struct{}{}
			}
		}
	}

	for id, tester := range testers {
		if testerMatchesFilter(tester, filterSet) {
			continue
		}
		delete(testers, id)
	}

	missing := make([]string, 0)
	for value := range filterSet {
		if _, ok := matched[value]; !ok {
			missing = append(missing, value)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("tester filter not found: %s", strings.Join(missing, ", "))
	}

	return nil
}

func testerMatchesFilter(tester *TestFlightTesterConfig, filterSet map[string]struct{}) bool {
	if tester == nil {
		return false
	}
	if _, ok := filterSet[strings.ToLower(tester.ID)]; ok {
		return true
	}
	if tester.Email != "" {
		if _, ok := filterSet[strings.ToLower(tester.Email)]; ok {
			return true
		}
	}
	return false
}

func buildConfigsFromMap(builds map[string]*TestFlightBuildConfig) []TestFlightBuildConfig {
	if len(builds) == 0 {
		return nil
	}
	ids := make([]string, 0, len(builds))
	for id := range builds {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	result := make([]TestFlightBuildConfig, 0, len(ids))
	for _, id := range ids {
		cfg := builds[id]
		cfg.Groups = uniqueSortedStrings(cfg.Groups)
		result = append(result, *cfg)
	}
	return result
}

func buildDetailsForIDs(buildIDs []string, builds map[string]*TestFlightBuildConfig) []TestFlightGroupBuildDetail {
	if len(buildIDs) == 0 || len(builds) == 0 {
		return nil
	}
	details := make([]TestFlightGroupBuildDetail, 0, len(buildIDs))
	for _, buildID := range buildIDs {
		cfg, ok := builds[buildID]
		if !ok || cfg == nil {
			details = append(details, TestFlightGroupBuildDetail{ID: buildID})
			continue
		}
		details = append(details, TestFlightGroupBuildDetail{
			ID:              buildID,
			BuildNumber:     cfg.Version,
			ProcessingState: cfg.ProcessingState,
			UploadedDate:    cfg.UploadedDate,
		})
	}
	return details
}

func testerConfigsFromMap(testers map[string]*TestFlightTesterConfig) []TestFlightTesterConfig {
	if len(testers) == 0 {
		return nil
	}
	ids := make([]string, 0, len(testers))
	for id := range testers {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	result := make([]TestFlightTesterConfig, 0, len(ids))
	for _, id := range ids {
		cfg := testers[id]
		cfg.Groups = uniqueSortedStrings(cfg.Groups)
		result = append(result, *cfg)
	}
	return result
}

func uniqueSortedStrings(values []string) []string {
	seen := make(map[string]struct{})
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		seen[trimmed] = struct{}{}
	}
	if len(seen) == 0 {
		return nil
	}
	result := make([]string, 0, len(seen))
	for value := range seen {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func filterStringsBySet(values []string, allowed map[string]struct{}) []string {
	if len(values) == 0 || len(allowed) == 0 {
		return nil
	}
	filtered := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := allowed[value]; ok {
			filtered = append(filtered, value)
		}
	}
	return filtered
}

func normalizeFilters(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	normalized := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		normalized = append(normalized, trimmed)
	}
	return normalized
}

func formatTesterName(firstName, lastName string) string {
	first := strings.TrimSpace(firstName)
	last := strings.TrimSpace(lastName)
	switch {
	case first != "" && last != "":
		return first + " " + last
	case first != "":
		return first
	case last != "":
		return last
	default:
		return ""
	}
}

func resolveTestFlightOutputPath(d *shared.Deps, outputPath string) (string, error) {
	trimmed := strings.TrimSpace(outputPath)
	if trimmed == "" {
		return "", fmt.Errorf("output path is %w", inputerror.ErrRequired)
	}
	if strings.HasSuffix(trimmed, string(filepath.Separator)) {
		return "", fmt.Errorf("output path must be a file")
	}

	cwd, err := d.Getwd()
	if err != nil {
		return "", fmt.Errorf("resolve output path: %w", err)
	}

	if !filepath.IsAbs(trimmed) {
		resolved := filepath.Clean(filepath.Join(cwd, trimmed))
		rel, err := filepath.Rel(cwd, resolved)
		if err != nil {
			return "", fmt.Errorf("resolve output path: %w", err)
		}
		if rel == "." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." {
			return "", fmt.Errorf("output path must be within the current directory")
		}
		return resolved, nil
	}

	return filepath.Clean(trimmed), nil
}

// openTestFlightOutput anchors a relative path to the working directory and an
// absolute path to its own folder, and refuses a file it could not replace there.
func openTestFlightOutput(d *shared.Deps, outputPath string) (rootfs.Root, string, error) {
	resolved, err := resolveTestFlightOutputPath(d, outputPath)
	if err != nil {
		return rootfs.Root{}, "", err
	}
	dir := filepath.Dir(resolved)
	if !filepath.IsAbs(strings.TrimSpace(outputPath)) {
		if dir, err = d.Getwd(); err != nil {
			return rootfs.Root{}, "", fmt.Errorf("resolve output path: %w", err)
		}
	}
	name, err := filepath.Rel(dir, resolved)
	if err != nil {
		return rootfs.Root{}, "", fmt.Errorf("resolve output path: %w", err)
	}
	root, err := rootfs.New(dir)
	if err != nil {
		return rootfs.Root{}, "", err
	}
	root = root.AllowingInternalSymlinks()
	if err := root.CheckWriteFile(name); err != nil {
		return rootfs.Root{}, "", errors.Join(err, root.Close())
	}
	return root, name, nil
}

func marshalTestFlightConfigYAML(config *TestFlightConfig) ([]byte, error) {
	if config == nil {
		return nil, fmt.Errorf("config is %w", inputerror.ErrRequired)
	}
	return yaml.Marshal(config)
}

func writeTestFlightConfigYAML(root rootfs.Root, name string, config *TestFlightConfig) error {
	data, err := marshalTestFlightConfigYAML(config)
	if err != nil {
		return err
	}
	return root.WriteFile(name, data, 0o600)
}
