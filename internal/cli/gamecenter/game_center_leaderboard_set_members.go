package gamecenter

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newGameCenterLeaderboardSetMembersCommand returns the leaderboard set members command group.
func newGameCenterLeaderboardSetMembersCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "members",
		ShortUsage: "asc game-center leaderboard-sets members <subcommand> [flags]",
		ShortHelp:  "Manage leaderboard set members.",
		LongHelp: `Manage leaderboard set members. Members are the leaderboards that belong to a leaderboard set.

Examples:
  asc game-center leaderboard-sets members list --set-id "SET_ID"
  asc game-center leaderboard-sets members set --set-id "SET_ID" --leaderboard-ids "id1,id2,id3" --confirm`,
	},
		newGameCenterLeaderboardSetMembersListCommand(d),
		newGameCenterLeaderboardSetMembersSetCommand(d),
	)
}

// newGameCenterLeaderboardSetMembersListCommand returns the members list subcommand.
func newGameCenterLeaderboardSetMembersListCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Name:       "list",
		ShortUsage: "asc game-center leaderboard-sets members list --set-id \"SET_ID\"",
		ShortHelp:  "List leaderboards in a leaderboard set.",
		LongHelp: `List leaderboards in a leaderboard set.

Examples:
  asc game-center leaderboard-sets members list --set-id "SET_ID"
  asc game-center leaderboard-sets members list --set-id "SET_ID" --limit 50
  asc game-center leaderboard-sets members list --set-id "SET_ID" --paginate`,
		ParentFlag:           "set-id",
		ParentUsage:          "Game Center leaderboard set ID",
		ParentType:           "gameCenterLeaderboardSets",
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		FetchPage: func(ctx context.Context, client *asc.Client, setId string, limit int, next string) (asc.PaginatedResponse, error) {
			return client.GetGameCenterLeaderboardSetMembers(ctx, setId, asc.Limit[asc.GCLeaderboardSetMembersOption](limit), asc.NextURL[asc.GCLeaderboardSetMembersOption](next))
		},
		Deps: d,
	})
}

// newGameCenterLeaderboardSetMembersSetCommand returns the members set subcommand.
func newGameCenterLeaderboardSetMembersSetCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("set", flag.ExitOnError)

	setID := shared.BindResourceIDFlag(fs, "set-id", "gameCenterLeaderboardSets", "Game Center leaderboard set ID")
	leaderboardIDs := shared.BindOnceCSVFlag(fs, "leaderboard-ids", "Comma-separated list of leaderboard IDs to set as members")
	shared.ReplacingListFlags(fs, "leaderboard-ids")
	confirm := fs.Bool("confirm", false, "Confirm replacing all members (required)")
	shared.AllowBlankFlags(fs, "leaderboard-ids")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "set",
		ShortUsage: "asc game-center leaderboard-sets members set --set-id \"SET_ID\" --leaderboard-ids \"id1,id2,id3\" --confirm",
		ShortHelp:  "Replace all leaderboard members in a leaderboard set.",
		LongHelp: `Replace all leaderboard members in a leaderboard set.

This command replaces ALL members of a leaderboard set with the specified leaderboard IDs.
Because replacement can remove existing members, --confirm is required.
To remove all members, pass an empty string for --leaderboard-ids with --confirm.

Examples:
  asc game-center leaderboard-sets members set --set-id "SET_ID" --leaderboard-ids "id1,id2,id3" --confirm
  asc game-center leaderboard-sets members set --set-id "SET_ID" --leaderboard-ids "" --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			id := strings.TrimSpace(*setID)
			if id == "" {
				return d.RequiredFlag("--set-id")
			}

			if !shared.FlagProvided(fs, "leaderboard-ids") {
				return d.RequiredFlag("--leaderboard-ids")
			}

			if err := validateGameCenterReplacementConfirm(d, fs, *confirm); err != nil {
				return err
			}

			ids, err := replacementLeaderboardIDs(d, leaderboardIDs.String())
			if err != nil {
				return err
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("game-center leaderboard-sets members set: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			if err := client.SetGameCenterLeaderboardSetMembers(requestCtx, id, ids); err != nil {
				return fmt.Errorf("game-center leaderboard-sets members set: failed to update: %w", err)
			}

			result := &asc.GameCenterLeaderboardSetMembersUpdateResult{
				SetID:       id,
				MemberCount: len(ids),
				MemberIDs:   ids,
				Updated:     true,
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

// replacementLeaderboardIDs splits --leaderboard-ids. Only a blank value means
// no members: a list of separators comes from unset variables and must not
// remove every member.
func replacementLeaderboardIDs(d *shared.Deps, value string) ([]string, error) {
	ids := shared.SplitUniqueCSV(value)
	if len(ids) == 0 && strings.TrimSpace(value) != "" {
		return nil, d.InvalidUsageError(`--leaderboard-ids names no leaderboard; pass "" to remove all members`)
	}
	return ids, nil
}
