package gamecenter

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const noGameCenterDetailWarning = `Warning: no Game Center detail exists for this app. Run "asc game-center details create --app <APP_ID>" to create one.`

// NewGameCenterCommand returns the game-center command group.
func NewGameCenterCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "game-center",
		ShortUsage: "asc game-center <subcommand> [flags]",
		ShortHelp:  "Manage Game Center resources in App Store Connect.",
		LongHelp: `Manage Game Center resources in App Store Connect.

Examples:
  asc game-center achievements list --app "APP_ID"
  asc game-center achievements create --app "APP_ID" --reference-name "First Win" --vendor-id "com.example.firstwin" --points 10
  asc game-center leaderboards list --app "APP_ID"
  asc game-center leaderboards create --app "APP_ID" --reference-name "High Score" --vendor-id "com.example.highscore" --formatter INTEGER --sort DESC --submission-type BEST_SCORE
  asc game-center leaderboard-sets list --app "APP_ID"
  asc game-center leaderboard-sets create --app "APP_ID" --reference-name "Season 1" --vendor-id "com.example.season1"
  asc game-center challenges list --app "APP_ID"
  asc game-center activities list --app "APP_ID"
  asc game-center groups list --app "APP_ID"
  asc game-center app-versions list --app "APP_ID"
  asc game-center enabled-versions list --app "APP_ID"
  asc game-center enabled-versions compatible-versions --id "ENABLED_VERSION_ID"
  asc game-center details list --app "APP_ID"
  asc game-center details achievements-v2 list --id "DETAILS_ID"
  asc game-center matchmaking queues list`,
	},
		newGameCenterAchievementsCommand(d),
		newGameCenterLeaderboardsCommand(d),
		newGameCenterLeaderboardSetsCommand(d),
		newGameCenterChallengesCommand(d),
		newGameCenterActivitiesCommand(d),
		newGameCenterGroupsCommand(d),
		newGameCenterAppVersionsCommand(d),
		newGameCenterEnabledVersionsCommand(d),
		newGameCenterDetailsCommand(d),
		newGameCenterMatchmakingCommand(d),
	)
}

// isValidLeaderboardFormatter checks if the value is a valid leaderboard formatter.
func isValidLeaderboardFormatter(value string) bool {
	return slices.Contains(asc.ValidLeaderboardFormatters, value)
}

// isValidScoreSortType checks if the value is a valid score sort type.
func isValidScoreSortType(value string) bool {
	return slices.Contains(asc.ValidScoreSortTypes, value)
}

// isValidSubmissionType checks if the value is a valid submission type.
func isValidSubmissionType(value string) bool {
	return slices.Contains(asc.ValidSubmissionTypes, value)
}

// parseStringMapFlag decodes a flag holding a JSON object of string values. It
// returns nil when the flag was not passed and a non-nil map otherwise, so an
// empty object still reaches Apple.
func parseStringMapFlag(d *shared.Deps, fs *flag.FlagSet, name string) (map[string]string, error) {
	if !shared.FlagProvided(fs, name) {
		return nil, nil
	}
	shapeError := func() error {
		return d.InvalidUsageErrorf("--%s must be a JSON object of string values", name)
	}
	// Pointer values keep a JSON null from decoding to an empty string.
	var decoded map[string]*string
	if err := json.Unmarshal([]byte(fs.Lookup(name).Value.String()), &decoded); err != nil || decoded == nil {
		return nil, shapeError()
	}
	values := make(map[string]string, len(decoded))
	for key, value := range decoded {
		if value == nil {
			return nil, shapeError()
		}
		values[key] = *value
	}
	return values, nil
}

// parseLeaderboardVisibilityFlag returns the normalized --visibility value, or
// an empty string when the flag was not passed.
func parseLeaderboardVisibilityFlag(d *shared.Deps, fs *flag.FlagSet) (string, error) {
	if !shared.FlagProvided(fs, "visibility") {
		return "", nil
	}
	value := strings.TrimSpace(strings.ToUpper(fs.Lookup("visibility").Value.String()))
	if !slices.Contains(asc.ValidLeaderboardVisibilities, value) {
		return "", d.InvalidUsageErrorf("--visibility must be one of: %s", strings.Join(asc.ValidLeaderboardVisibilities, ", "))
	}
	return value, nil
}

// gameCenterDetailParent looks up the app's Game Center detail ID for a list
// built on the app. An app without a detail lists nothing.
func gameCenterDetailParent[T any](errorPrefix string) func(context.Context, *asc.Client, string) (string, error) {
	return func(ctx context.Context, client *asc.Client, appID string) (string, error) {
		detailID, err := client.GetGameCenterDetailID(ctx, appID)
		if err != nil {
			return "", fmt.Errorf("%s: failed to get Game Center detail: %w", errorPrefix, err)
		}
		if strings.TrimSpace(detailID) == "" {
			return "", &shared.EmptyListError{
				Warning:  noGameCenterDetailWarning,
				Response: &asc.Response[T]{Data: []asc.Resource[T]{}},
			}
		}
		return detailID, nil
	}
}

// requireGameCenterDetailID looks up the app's Game Center detail ID for a
// command that writes to it. Without one, App Store Connect refuses the write
// with an error that names only a relationship.
func requireGameCenterDetailID(ctx context.Context, client *asc.Client, appID, errorPrefix string) (string, error) {
	detailID, err := client.GetGameCenterDetailID(ctx, appID)
	if err != nil {
		return "", fmt.Errorf("%s: failed to get Game Center detail: %w", errorPrefix, err)
	}
	if detailID = strings.TrimSpace(detailID); detailID != "" {
		return detailID, nil
	}
	err = shared.NewErrorWithCause(fmt.Errorf("%s: app %s has no Game Center detail", errorPrefix, appID), asc.ErrNotFound)
	hint := "Create one with `asc game-center details create --app " + appID + "`, then retry."
	const recovery = "Create one with `asc game-center details create --app APP_ID`, then retry."
	return "", shared.WithDiagnostic(shared.WithRecoveryHints(err, hint, recovery), shared.DiagnosticResourceNotFound, "--app")
}

// newGameCenterVersionReleasesCreateCommand builds the releases create of
// activities and challenges, whose releases tie a version to the app's Game
// Center detail.
func newGameCenterVersionReleasesCreateCommand(d *shared.Deps, resource, noun, versionType string, send func(ctx context.Context, client *asc.Client, gcDetailID, versionID string) (any, error)) *ffcli.Command {
	fs := d.NewFlagSet("create", flag.ExitOnError)

	appID := fs.String("app", "", "App Store Connect app ID (or ASC_APP_ID env)")
	versionID := shared.BindResourceIDFlag(fs, "version-id", versionType, "Game Center "+noun+" version ID")
	output := d.BindOutputFlags(fs)
	shared.SetCommandConstraints(fs, shared.CommandConstraints{
		Rules:        []shared.ConstraintRule{{Kind: "required", Flags: []string{"--version-id"}}},
		DynamicRules: []string{"appIdFallback"},
	})

	name := "game-center " + resource + " releases create"
	usage := "asc " + name + ` --app "APP_ID" --version-id "VERSION_ID"`
	return &ffcli.Command{
		Name:       "create",
		ShortUsage: usage,
		ShortHelp:  "Create a Game Center " + noun + " release.",
		LongHelp: "Create a Game Center " + noun + ` release. This publishes the version to live in the app.

Examples:
  ` + usage,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			version := strings.TrimSpace(*versionID)
			if version == "" {
				return d.RequiredFlag("--version-id")
			}
			resolvedAppID := d.ResolveAppID(*appID)
			if resolvedAppID == "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --app is required (or set ASC_APP_ID)")
				return shared.MissingRequiredUsageError("--app")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			gcDetailID, err := requireGameCenterDetailID(requestCtx, client, resolvedAppID, name)
			if err != nil {
				return err
			}
			resp, err := send(requestCtx, client, gcDetailID, version)
			if err != nil {
				return fmt.Errorf("%s: failed to create: %w", name, err)
			}
			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}
