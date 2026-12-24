package cloudkit

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

const (
	teamNotFoundHint      = "Check the team ID with `asc cloudkit teams list`."
	containerNotFoundHint = "Check the container ID with `asc cloudkit containers list`."
)

// managementClient returns a management API client for the resolved
// management token.
func managementClient(d *shared.Deps) (*cloudkitcore.ManagementClient, error) {
	resolved, err := cloudkitcore.ResolveToken(cloudkitcore.ManagementToken)
	if err != nil {
		return nil, explainError(err)
	}
	return cloudkitcore.NewManagementClient(resolved.Token, d.HTTPTransport(), d.After), nil
}

// explainError adds the next step to CloudKit errors: which token to supply
// for an authentication failure, and which list command shows valid IDs for
// a team or container Apple says does not exist or is out of reach.
func explainError(err error) error {
	var hint shared.JSONHint
	parameter := ""
	switch {
	case errors.Is(err, asc.ErrNotFound):
		hint = teamNotFoundHint + " " + containerNotFoundHint
		if apiErr, ok := errors.AsType[*cloudkitcore.APIError](err); ok {
			switch apiErr.NotFoundTarget() {
			case "team":
				hint, parameter = teamNotFoundHint, "--team-id"
			case "container":
				hint, parameter = containerNotFoundHint, "--container"
			}
		}
		err = shared.WithDiagnostic(err, shared.DiagnosticResourceNotFound, parameter)
	case errors.Is(err, cloudkitcore.ErrAuth):
		hint = shared.JSONHint(cloudkitcore.ManagementToken.LoginHint())
	default:
		return err
	}
	return shared.WithRecoveryHints(err, string(hint), hint)
}

// bindTeamIDFlag binds the optional --team-id flag of team-scoped commands.
func bindTeamIDFlag(fs *flag.FlagSet) *string {
	return fs.String("team-id", "", "Apple Developer team ID (default: the only team the management token reaches)")
}

// checkTeamIDFlag rejects a --team-id value that would change the request
// path. Commands call it before resolving credentials.
func checkTeamIDFlag(d *shared.Deps, value string) error {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	if _, err := cloudkitcore.PathSegment("team-id", value); err != nil {
		return d.UsageErr(err)
	}
	return nil
}

// resolveTeamID returns the --team-id value, checked by checkTeamIDFlag, or,
// when it is empty, the only team the management token reaches. Several or no
// teams are a usage error that lists the team IDs to choose from.
func resolveTeamID(ctx context.Context, d *shared.Deps, client *cloudkitcore.ManagementClient, flagValue string) (string, error) {
	if teamID := strings.TrimSpace(flagValue); teamID != "" {
		return teamID, nil
	}
	reqCtx, cancel := d.Timeout(ctx)
	defer cancel()
	raw, err := client.ListTeams(reqCtx)
	if err != nil {
		return "", explainError(err)
	}
	var teams cloudkitcore.TeamsResponse
	if err := json.Unmarshal(raw, &teams); err != nil {
		return "", fmt.Errorf("decode CloudKit teams: %w", err)
	}
	ids := make([]string, 0, len(teams.Teams))
	for _, team := range teams.Teams {
		ids = append(ids, team.TeamID)
	}
	switch len(ids) {
	case 1:
		return ids[0], nil
	case 0:
		return "", d.MissingUsageError("--team-id is required: the CloudKit management token reaches no teams")
	}
	return "", d.MissingUsageErrorf("--team-id is required: the CloudKit management token reaches %d teams (%s)", len(ids), strings.Join(ids, ", "))
}

// printedFlag renders a flag for a command asc suggests: the value as typed,
// or resolved when the flag was not passed, as one shell argument. A value no
// quoting makes safe in every shell becomes placeholder.
func printedFlag(d *shared.Deps, fs *flag.FlagSet, name, resolved, placeholder string) string {
	value := d.TypedFlagValue(fs.Lookup(name))
	if strings.TrimSpace(value) == "" {
		value = shared.EscapeFlagValue(resolved)
	}
	quoted, ok := shared.ShellQuote(value)
	if !ok {
		quoted = placeholder
	}
	return "--" + name + " " + quoted
}

func rejectUnexpectedArgs(d *shared.Deps, args []string) error {
	if len(args) > 0 {
		return d.UsageErrorf("unexpected argument %q", args[0])
	}
	return nil
}

func printRaw(d *shared.Deps, raw json.RawMessage, format string, pretty bool, headers []string, rows [][]string) error {
	return d.PrintOutputWithRenderers(raw, format, pretty,
		func() error { asc.RenderTableTo(d.IO.Out, headers, rows); return nil },
		func() error { asc.RenderMarkdownTo(d.IO.Out, headers, rows); return nil },
	)
}
