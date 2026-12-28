package cloudkit

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcli "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/web"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

const consoleSessionHelp = `Uses the Apple Account's asc web session, checked with CloudKit Console.
Sign in once with asc cloudkit console login (or asc web auth login).`

const consoleLoginHint = "Run `asc cloudkit console login --apple-id EMAIL`."

func consoleCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "cloudkit console",
		Name:        "console",
		ShortUsage:  "asc cloudkit console <subcommand> [flags]",
		ShortHelp:   "Sign in to CloudKit Console with your Apple Account.",
		LongHelp: `Sign in to CloudKit Console with your Apple Account.

CloudKit Console's API reaches what management tokens cannot: production
schema deploys, schema history, telemetry, logs and container settings.
It accepts the Apple sign-in of the account's asc web session, so Console
commands use that session and sign in again the way asc web commands do
when it expires.

Examples:
  asc cloudkit console login --apple-id "user@example.com"
  asc cloudkit console status`,
	},
		consoleLoginCommand(d),
		consoleStatusCommand(d),
	)
}

// consoleStatus is the result of console login and status.
type consoleStatus struct {
	AppleID       string `json:"appleId"`
	Authenticated bool   `json:"authenticated"`
	Expired       bool   `json:"expired,omitempty"`
	Source        string `json:"source,omitempty"`
	Teams         []struct {
		TeamID   string `json:"teamId"`
		TeamName string `json:"teamName"`
	} `json:"teams,omitempty"`
}

func printConsoleStatus(d *shared.Deps, status consoleStatus, format string, pretty bool) error {
	state := consoleSessionState(status)
	rows := [][]string{}
	for _, team := range status.Teams {
		rows = append(rows, []string{status.AppleID, state, team.TeamID, team.TeamName})
	}
	if len(rows) == 0 {
		rows = append(rows, []string{status.AppleID, state, "", ""})
	}
	return d.PrintOutputRows(status, format, pretty, []string{"Apple Account", "Status", "Team ID", "Team"}, rows)
}

func consoleSessionState(status consoleStatus) string {
	switch {
	case status.Authenticated:
		if status.Source != "" {
			return fmt.Sprintf("authenticated (%s)", status.Source)
		}
		return "authenticated"
	case status.Expired:
		return "expired"
	default:
		return "not authenticated"
	}
}

func consoleLoginCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit console login", flag.ExitOnError)
	signIn := webcli.BindSignInFlags(fs)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "login",
		ShortUsage: "asc cloudkit console login [--apple-id EMAIL]",
		ShortHelp:  "Sign in to CloudKit Console.",
		LongHelp: `Sign in to CloudKit Console with your Apple Account.

Signs in exactly like asc web auth login, with the same password, 2FA and
session cache, and saves the account's web session. CloudKit Console, not
App Store Connect, decides whether the sign-in works, so an Apple Account
without App Store Connect access signs in too. A cached session the Console
still accepts is reused. Such an account should stick to asc cloudkit
commands: asc web commands check the session with App Store Connect, which
rejects it, and then discard it.

See asc web auth login --help for the password, 2FA and automation options.

Examples:
  asc cloudkit console login --apple-id "user@example.com"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
			if err != nil {
				return d.UsageErr(err)
			}
			session, source, err := signIn.SignInCloudKitConsole(ctx, d)
			if err != nil {
				return err
			}
			c := newConsole(d, session)
			c.source = source
			return c.run(ctx, func(ctx context.Context) error {
				return printConsoleTeams(ctx, d, c, format, *output.Pretty)
			})
		},
	}
}

func printConsoleTeams(ctx context.Context, d *shared.Deps, c *console, format string, pretty bool) error {
	raw, err := c.client.Get(ctx, "/users/current/teams", nil)
	if err != nil {
		return err
	}
	status := consoleStatus{}
	if err := json.Unmarshal(raw, &status); err != nil {
		return fmt.Errorf("decode CloudKit teams: %w", err)
	}
	status.AppleID, status.Authenticated, status.Source = c.appleID, true, c.source
	return printConsoleStatus(d, status, format, pretty)
}

func consoleStatusCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit console status", flag.ExitOnError)
	appleID := bindConsoleAppleIDFlag(fs)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "status",
		ShortUsage: "asc cloudkit console status [--apple-id EMAIL]",
		ShortHelp:  "Check the CloudKit Console session.",
		LongHelp: `Check that CloudKit Console accepts the account's web session and list
the teams it reaches. source says whether the cached session was used
(cache) or asc signed in again (auto-reauth). Without a session the Console
accepts, it prints authenticated false and exits 3; expired is true when a
cached session exists but the Console no longer accepts it.

` + consoleSessionHelp + `

Examples:
  asc cloudkit console status
  asc cloudkit console status --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
			if err != nil {
				return d.UsageErr(err)
			}
			c, _, err := openConsole(ctx, d, *appleID)
			if err == nil {
				err = c.run(ctx, func(ctx context.Context) error {
					return printConsoleTeams(ctx, d, c, format, *output.Pretty)
				})
			}
			if authErr, ok := errors.AsType[*consoleAuthError](err); ok {
				if printErr := printConsoleStatus(d, consoleStatus{AppleID: authErr.appleID, Expired: authErr.expired}, format, *output.Pretty); printErr != nil {
					return printErr
				}
			}
			return err
		},
	}
}

func bindConsoleAppleIDFlag(fs *flag.FlagSet) *string {
	return fs.String("apple-id", "", "Apple Account of the web session (defaults to ASC_WEB_APPLE_ID, then the last or only cached session)")
}

// console is a CloudKit Console client on an asc web session.
type console struct {
	d       *shared.Deps
	appleID string
	source  string
	client  *cloudkitcore.ConsoleClient
}

func newConsole(d *shared.Deps, session *webcore.AuthSession) *console {
	return &console{
		d:       d,
		appleID: session.UserEmail,
		client:  cloudkitcore.NewConsoleClient(webcore.CloudKitConsoleJar(session.Client.Jar), d.HTTPTransport()),
	}
}

// openConsole resolves the account's web session, signing in again when
// CloudKit Console no longer accepts it and the web session can.
func openConsole(ctx context.Context, d *shared.Deps, appleIDFlag string) (*console, string, error) {
	session, source, err := webcli.ResolveCloudKitConsoleSession(ctx, d, appleIDFlag)
	if errors.Is(err, shared.ErrMissingWebSession) {
		appleID, appleIDErr := webcli.CloudKitConsoleAppleID(appleIDFlag)
		if appleIDErr != nil {
			return nil, "", appleIDErr
		}
		_, cached, _ := webcore.LoadCachedSession(appleID)
		return nil, "", consoleSessionError(appleID, cached)
	}
	if err != nil {
		return nil, "", err
	}
	if appleID := strings.TrimSpace(appleIDFlag); appleID != "" && !strings.EqualFold(session.UserEmail, appleID) {
		return nil, "", fmt.Errorf("the web session belongs to %s, not %s", session.UserEmail, appleID)
	}
	c := newConsole(d, session)
	c.source = source
	return c, source, nil
}

// run calls fn with a request timeout. When the Console rejects the session,
// it resolves the web session again, which signs in again the way asc web
// commands do, and calls fn once more; a second rejection is reported as
// expired.
func (c *console) run(ctx context.Context, fn func(context.Context) error) error {
	err := c.call(ctx, fn)
	if !isConsoleSessionRejected(err) {
		return err
	}
	renewed, source, err := openConsole(ctx, c.d, c.appleID)
	if err != nil {
		return err
	}
	c.client = renewed.client
	c.source = source
	err = c.call(ctx, fn)
	if isConsoleSessionRejected(err) {
		return consoleSessionError(c.appleID, true)
	}
	return err
}

func (c *console) call(ctx context.Context, fn func(context.Context) error) error {
	reqCtx, cancel := c.d.Timeout(shared.ContextWithoutTimeout(ctx))
	defer cancel()
	return fn(reqCtx)
}

func isConsoleSessionRejected(err error) bool {
	apiErr, ok := errors.AsType[*cloudkitcore.APIError](err)
	return ok && (apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == 421)
}

type consoleAuthError struct {
	appleID string
	expired bool
}

func (e *consoleAuthError) Error() string {
	switch {
	case e.appleID == "":
		return "no CloudKit Console session: pass --apple-id or sign in first"
	case e.expired:
		return "CloudKit Console session for " + e.appleID + " expired"
	}
	return "no CloudKit Console session for " + e.appleID
}

func (e *consoleAuthError) Unwrap() error { return cloudkitcore.ErrAuth }

func consoleSessionError(appleID string, expired bool) error {
	err := &consoleAuthError{appleID: appleID, expired: expired}
	return shared.WithRecoveryHints(err, consoleLoginHint, consoleLoginHint)
}

// explainConsoleError names the team or container a 403 or 404 is about.
func explainConsoleError(err error, appleID, teamID, containerID string) error {
	apiErr, ok := errors.AsType[*cloudkitcore.APIError](err)
	if !ok || (apiErr.StatusCode != http.StatusForbidden && apiErr.StatusCode != http.StatusNotFound) {
		return err
	}
	var hint, parameter string
	var jsonHint shared.JSONHint
	switch {
	case containerID != "":
		hint = fmt.Sprintf("Apple says container %s in team %s does not exist or %s cannot reach it. Check --container with `asc cloudkit containers list --team-id %s`.", containerID, teamID, appleID, teamID)
		jsonHint = "Apple says the --container container in the --team-id team does not exist or the --apple-id account cannot reach it. Check --container with `asc cloudkit containers list --team-id TEAM_ID`."
		parameter = "--container"
	case teamID != "":
		hint = fmt.Sprintf("Apple says team %s does not exist or %s cannot reach it. Check --team-id with `asc cloudkit console status`.", teamID, appleID)
		jsonHint = "Apple says the --team-id team does not exist or the --apple-id account cannot reach it. Check --team-id with `asc cloudkit console status`."
		parameter = "--team-id"
	default:
		return err
	}
	if apiErr.StatusCode == http.StatusForbidden && apiErr.Message != "authorization-failed" {
		err = fmt.Errorf("%w: %w", err, asc.ErrNotFound)
	}
	err = shared.WithDiagnostic(err, shared.DiagnosticResourceNotFound, parameter)
	return shared.WithRecoveryHints(err, hint, jsonHint)
}

// consoleTarget is the team and container a Console command acts on.
type consoleTarget struct {
	teamID      string
	containerID string
	path        string
}

type consoleTargetFlags struct {
	appleID   *string
	teamID    *string
	container *string
}

func bindConsoleTargetFlags(fs *flag.FlagSet) consoleTargetFlags {
	return consoleTargetFlags{
		appleID:   bindConsoleAppleIDFlag(fs),
		teamID:    fs.String("team-id", "", "Apple Developer team ID (default: the only team the session reaches)"),
		container: fs.String("container", "", "iCloud container ID, such as iCloud.com.example.app (required)"),
	}
}

// check validates the flags before any request.
func (f consoleTargetFlags) check(d *shared.Deps) error {
	if strings.TrimSpace(*f.container) == "" {
		return d.RequiredFlag("--container")
	}
	if _, err := cloudkitcore.PathSegment("container", *f.container); err != nil {
		return d.UsageErr(err)
	}
	return checkTeamIDFlag(d, *f.teamID)
}

// resolve returns the target, asking the Console for the session's teams
// when --team-id is empty.
func (f consoleTargetFlags) resolve(ctx context.Context, d *shared.Deps, c *console) (consoleTarget, error) {
	teamID := strings.TrimSpace(*f.teamID)
	if teamID == "" {
		raw, err := c.client.Get(ctx, "/users/current/teams", nil)
		if err != nil {
			return consoleTarget{}, err
		}
		var teams cloudkitcore.TeamsResponse
		if err := json.Unmarshal(raw, &teams); err != nil {
			return consoleTarget{}, fmt.Errorf("decode CloudKit teams: %w", err)
		}
		ids := make([]string, 0, len(teams.Teams))
		for _, team := range teams.Teams {
			ids = append(ids, team.TeamID)
		}
		if len(ids) != 1 {
			return consoleTarget{}, d.MissingUsageErrorf("--team-id is required: %s reaches %d teams (%s)", c.appleID, len(ids), strings.Join(ids, ", "))
		}
		teamID = ids[0]
	}
	containerID := strings.TrimSpace(*f.container)
	path, err := cloudkitcore.ContainerPath(teamID, containerID)
	if err != nil {
		return consoleTarget{}, d.UsageErr(err)
	}
	return consoleTarget{teamID: teamID, containerID: containerID, path: path}, nil
}

func bindEnvironmentFlag(fs *flag.FlagSet) *string {
	return fs.String("environment", "", "CloudKit environment: development or production (required)")
}

func parseEnvironmentFlag(d *shared.Deps, value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", d.RequiredFlag("--environment")
	}
	env, err := cloudkitcore.ParseEnvironment(value)
	if err != nil {
		return "", d.UsageErr(err)
	}
	return env, nil
}

// runConsoleRead opens the session, resolves the target and prints the
// body of GET target.path+suffix with the given table.
func runConsoleRead(ctx context.Context, d *shared.Deps, flags consoleTargetFlags, format string, pretty bool, suffix string, headers []string, rows func(json.RawMessage) ([][]string, error)) error {
	return runConsoleReadFiltered(ctx, d, flags, format, pretty, suffix, headers, rows, nil)
}

// runConsoleReadFiltered is runConsoleRead with the body passed through
// filter, when non-nil, before it is printed.
func runConsoleReadFiltered(ctx context.Context, d *shared.Deps, flags consoleTargetFlags, format string, pretty bool, suffix string, headers []string, rows func(json.RawMessage) ([][]string, error), filter func(json.RawMessage) (json.RawMessage, error)) error {
	c, _, err := openConsole(ctx, d, *flags.appleID)
	if err != nil {
		return err
	}
	var target consoleTarget
	var raw json.RawMessage
	err = c.run(ctx, func(ctx context.Context) error {
		var err error
		if target, err = flags.resolve(ctx, d, c); err != nil {
			return err
		}
		raw, err = c.client.Get(ctx, target.path+suffix, nil)
		return err
	})
	if err != nil {
		return explainConsoleError(err, c.appleID, target.teamID, target.containerID)
	}
	if filter != nil {
		if raw, err = filter(raw); err != nil {
			return err
		}
	}
	table, err := rows(raw)
	if err != nil {
		return err
	}
	return printRaw(d, raw, format, pretty, headers, table)
}
