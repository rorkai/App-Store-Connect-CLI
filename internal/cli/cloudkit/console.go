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

const consoleSessionHelp = `Uses your Apple Account web session (CloudKit Console). Sign in once with
asc cloudkit console login.`

const consoleLoginHint = "Run `asc cloudkit console login`."

var (
	signInCloudKitConsoleFn = webcli.SignInCloudKitConsole
	finishConsoleSignInFn   = webcore.FinishCloudKitConsoleSignIn
)

func consoleCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit console", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "console",
		ShortUsage: "asc cloudkit console <subcommand> [flags]",
		ShortHelp:  "Sign in to CloudKit Console with your Apple Account.",
		LongHelp: `Sign in to CloudKit Console with your Apple Account.

CloudKit Console's API reaches what management tokens cannot: production
schema deploys, schema history, telemetry, logs and container settings.
asc signs in the way the Console does and keeps the session in the web
session cache, beside the account's asc web session.

Examples:
  asc cloudkit console login --apple-id "user@example.com"
  asc cloudkit console status
  asc cloudkit console logout --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			consoleLoginCommand(d),
			consoleStatusCommand(d),
			consoleLogoutCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

// consoleStatus is the result of console login and status.
type consoleStatus struct {
	AppleID       string `json:"appleId"`
	Authenticated bool   `json:"authenticated"`
	Teams         []struct {
		TeamID   string `json:"teamId"`
		TeamName string `json:"teamName"`
	} `json:"teams,omitempty"`
}

func printConsoleStatus(d *shared.Deps, status consoleStatus, format string, pretty bool) error {
	rows := [][]string{}
	for _, team := range status.Teams {
		rows = append(rows, []string{status.AppleID, team.TeamID, team.TeamName})
	}
	if len(rows) == 0 {
		rows = append(rows, []string{status.AppleID, "", ""})
	}
	return d.PrintOutputRows(status, format, pretty, []string{"Apple Account", "Team ID", "Team"}, rows)
}

func consoleLoginCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit console login", flag.ExitOnError)
	appleID := fs.String("apple-id", "", "Apple Account email (defaults to ASC_WEB_APPLE_ID, then the only cached session)")
	twoFactorCodeCommand := fs.String("two-factor-code-command", "", "Shell command that prints the 2FA code to stdout if verification is required")
	noPrompt := fs.Bool("no-prompt", false, "Disable interactive password and verification-code prompts")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "login",
		ShortUsage: "asc cloudkit console login [--apple-id EMAIL]",
		ShortHelp:  "Sign in to CloudKit Console.",
		LongHelp: `Sign in to CloudKit Console with your Apple Account.

The password comes from ASC_WEB_PASSWORD or a terminal prompt and is never
saved. Apple skips 2FA when this Mac is already trusted from an asc web
sign-in; otherwise enter the code when asked, or pass
--two-factor-code-command (or ASC_WEB_2FA_CODE_COMMAND).

The session is saved in the web session cache directory (~/.asc/web, or
ASC_WEB_SESSION_CACHE_DIR) as its own file.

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
				return d.UsageError(err.Error())
			}
			account := webcli.CloudKitConsoleAppleID(*appleID)
			if account == "" {
				return d.RequiredFlag("--apple-id")
			}
			session, err := signInCloudKitConsoleFn(ctx, d, account, *twoFactorCodeCommand, *noPrompt)
			if err != nil {
				return err
			}
			// Save the Apple sign-in before the Console handshake, so a failed
			// handshake can be retried with console status without signing in again.
			if err := webcore.PersistCloudKitConsoleSession(session); err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			if err := finishConsoleSignInFn(reqCtx, session); err != nil {
				return fmt.Errorf("signed in to Apple, but CloudKit Console did not accept the session: %w", err)
			}
			if err := webcore.PersistCloudKitConsoleSession(session); err != nil {
				return err
			}
			client := cloudkitcore.NewConsoleClient(session.Client.Jar, d.HTTPTransport())
			return printConsoleTeams(reqCtx, d, client, account, format, *output.Pretty)
		},
	}
}

func printConsoleTeams(ctx context.Context, d *shared.Deps, client *cloudkitcore.ConsoleClient, appleID, format string, pretty bool) error {
	raw, err := client.Get(ctx, "/users/current/teams", nil)
	if err != nil {
		return explainConsoleError(err, appleID, "", "")
	}
	status := consoleStatus{AppleID: appleID, Authenticated: true}
	if err := json.Unmarshal(raw, &status); err != nil {
		return fmt.Errorf("decode CloudKit teams: %w", err)
	}
	status.AppleID, status.Authenticated = appleID, true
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
		LongHelp: `Check that CloudKit Console accepts the cached session, renewing the
Console's part of it from the Apple sign-in when needed, and list the teams
it reaches. An expired session exits 3.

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
				return d.UsageError(err.Error())
			}
			console, err := openConsole(d, *appleID)
			if err != nil {
				return err
			}
			return console.run(ctx, func(ctx context.Context) error {
				return printConsoleTeams(ctx, d, console.client, console.appleID, format, *output.Pretty)
			})
		},
	}
}

func consoleLogoutCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit console logout", flag.ExitOnError)
	appleID := bindConsoleAppleIDFlag(fs)
	confirm := fs.Bool("confirm", false, "Confirm removing the cached CloudKit Console session")
	return &ffcli.Command{
		Name:       "logout",
		ShortUsage: "asc cloudkit console logout --confirm [--apple-id EMAIL]",
		ShortHelp:  "Remove the cached CloudKit Console session.",
		LongHelp: `Remove the cached CloudKit Console session. The account's asc web
session is left alone.

Examples:
  asc cloudkit console logout --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			if !*confirm {
				return d.RequiredFlag("--confirm")
			}
			account := webcli.CloudKitConsoleAppleID(*appleID)
			if account == "" {
				return d.RequiredFlag("--apple-id")
			}
			removed, err := webcore.DeleteCloudKitConsoleSession(account)
			if err != nil {
				return err
			}
			if removed {
				fmt.Fprintf(d.IO.ErrOut, "Removed the CloudKit Console session for %s.\n", account)
			} else {
				fmt.Fprintf(d.IO.ErrOut, "No CloudKit Console session was cached for %s.\n", account)
			}
			return nil
		},
	}
}

func bindConsoleAppleIDFlag(fs *flag.FlagSet) *string {
	return fs.String("apple-id", "", "Apple Account of the CloudKit Console session (defaults to ASC_WEB_APPLE_ID, then the only cached session)")
}

// console is a CloudKit Console client on a cached session.
type console struct {
	d       *shared.Deps
	appleID string
	session *webcore.AuthSession
	client  *cloudkitcore.ConsoleClient
}

// openConsole loads the cached CloudKit Console session of the Apple Account.
func openConsole(d *shared.Deps, appleIDFlag string) (*console, error) {
	appleID := webcli.CloudKitConsoleAppleID(appleIDFlag)
	if appleID == "" {
		return nil, consoleSessionError("", webcore.ErrCloudKitConsoleSessionMissing)
	}
	session, err := webcore.LoadCloudKitConsoleSession(appleID)
	if err != nil {
		if errors.Is(err, webcore.ErrCloudKitConsoleSessionMissing) {
			return nil, consoleSessionError(appleID, err)
		}
		return nil, err
	}
	return &console{
		d:       d,
		appleID: appleID,
		session: session,
		client:  cloudkitcore.NewConsoleClient(session.Client.Jar, d.HTTPTransport()),
	}, nil
}

// run calls fn with a request timeout. When the Console rejects the session,
// it renews the Console's part of it from the Apple sign-in once, saves it,
// and calls fn again; a rejected Apple sign-in is reported as expired.
func (c *console) run(ctx context.Context, fn func(context.Context) error) error {
	reqCtx, cancel := c.d.Timeout(ctx)
	defer cancel()
	err := fn(reqCtx)
	if !isConsoleSessionRejected(err) {
		return err
	}
	httpClient := &http.Client{Jar: c.session.Client.Jar, Transport: c.d.HTTPTransport()}
	if refreshErr := webcore.RefreshCloudKitConsoleSession(reqCtx, httpClient); refreshErr != nil {
		return consoleSessionError(c.appleID, webcore.ErrCloudKitConsoleSessionRejected)
	}
	_ = webcore.PersistCloudKitConsoleSession(c.session)
	err = fn(reqCtx)
	if isConsoleSessionRejected(err) {
		return consoleSessionError(c.appleID, webcore.ErrCloudKitConsoleSessionRejected)
	}
	return err
}

func isConsoleSessionRejected(err error) bool {
	if errors.Is(err, webcore.ErrCloudKitConsoleSessionRejected) {
		return true
	}
	apiErr, ok := errors.AsType[*cloudkitcore.APIError](err)
	return ok && (apiErr.StatusCode == http.StatusUnauthorized || apiErr.StatusCode == 421)
}

type consoleAuthError struct {
	appleID string
	cause   error
}

func (e *consoleAuthError) Error() string {
	if e.appleID == "" {
		return "no CloudKit Console session: pass --apple-id or sign in first"
	}
	if errors.Is(e.cause, webcore.ErrCloudKitConsoleSessionMissing) {
		return "no CloudKit Console session for " + e.appleID
	}
	return "CloudKit Console session for " + e.appleID + " expired"
}

func (e *consoleAuthError) Unwrap() []error { return []error{e.cause, cloudkitcore.ErrAuth} }

func consoleSessionError(appleID string, cause error) error {
	err := &consoleAuthError{appleID: appleID, cause: cause}
	return shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: consoleLoginHint}, consoleLoginHint)
}

// explainConsoleError names the team or container a 403 or 404 is about,
// and maps a rejected session to the sign-in hint.
func explainConsoleError(err error, appleID, teamID, containerID string) error {
	if isConsoleSessionRejected(err) {
		return consoleSessionError(appleID, webcore.ErrCloudKitConsoleSessionRejected)
	}
	apiErr, ok := errors.AsType[*cloudkitcore.APIError](err)
	if !ok || (apiErr.StatusCode != http.StatusForbidden && apiErr.StatusCode != http.StatusNotFound) {
		return err
	}
	var hint, parameter string
	switch {
	case containerID != "":
		hint = fmt.Sprintf("Apple says container %s in team %s does not exist or %s cannot reach it. Check --container with `asc cloudkit containers list --team-id %s`.", containerID, teamID, appleID, teamID)
		parameter = "--container"
	case teamID != "":
		hint = fmt.Sprintf("Apple says team %s does not exist or %s cannot reach it. Check --team-id with `asc cloudkit console status`.", teamID, appleID)
		parameter = "--team-id"
	default:
		return err
	}
	if apiErr.StatusCode == http.StatusForbidden && apiErr.Message != "authorization-failed" {
		err = fmt.Errorf("%w: %w", err, asc.ErrNotFound)
	}
	err = shared.WithDiagnostic(err, shared.DiagnosticResourceNotFound, parameter)
	return shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: hint}, hint)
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
		return d.UsageError(err.Error())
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
			return consoleTarget{}, d.UsageErrorf("--team-id is required: %s reaches %d teams (%s)", c.appleID, len(ids), strings.Join(ids, ", "))
		}
		teamID = ids[0]
	}
	containerID := strings.TrimSpace(*f.container)
	path, err := cloudkitcore.ContainerPath(teamID, containerID)
	if err != nil {
		return consoleTarget{}, d.UsageError(err.Error())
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
	env, err := cloudkitcore.ParseEnvironment(strings.ToLower(strings.TrimSpace(value)))
	if err != nil {
		return "", d.UsageError(err.Error())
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
	c, err := openConsole(d, *flags.appleID)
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
