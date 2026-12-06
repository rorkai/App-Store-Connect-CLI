package cloudkit

import (
	"context"
	"flag"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

// API tokens get their own command rather than keys --type: Apple generates
// their value, which is a secret, and they take origins and a sign-in
// callback instead of a public key.
func tokensCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit tokens", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "tokens",
		ShortUsage: "asc cloudkit tokens <subcommand> [flags]",
		ShortHelp:  "Manage CloudKit JS API tokens.",
		LongHelp: `List, create and revoke the CloudKit JS API tokens of a container
environment, as CloudKit Console's Tokens & Keys page does. A web app
passes the token to CloudKit JS.

` + consoleSessionHelp + `

Examples:
  asc cloudkit tokens list --container iCloud.com.example.app --environment development
  asc cloudkit tokens create --container iCloud.com.example.app --environment development --name Web --allowed-origin https://example.com
  asc cloudkit tokens revoke --container iCloud.com.example.app --environment development --token-id TOKEN_ID --confirm`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			tokensListCommand(d),
			tokensCreateCommand(d),
			tokensRevokeCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

type tokensListResult struct {
	Tokens []cloudkitcore.APIToken `json:"tokens"`
}

func tokensListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit tokens list", flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	environment := bindEnvironmentFlag(fs)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc cloudkit tokens list --container ID --environment ENV [flags]",
		ShortHelp:  "List an environment's CloudKit JS API tokens.",
		LongHelp: `List the CloudKit JS API tokens of a container environment. Token values
are never printed; CloudKit Console shows them.

` + consoleSessionHelp + `

Examples:
  asc cloudkit tokens list --container iCloud.com.example.app --environment development`,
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
			if err := target.check(d); err != nil {
				return err
			}
			env, err := parseEnvironmentFlag(d, *environment)
			if err != nil {
				return err
			}
			result := tokensListResult{}
			err = secretsSession(ctx, d, target, env, func(ctx context.Context, c *console, path string) error {
				secrets, err := listSecrets(ctx, c, path)
				result.Tokens = secrets.APITokens()
				return err
			})
			if err != nil {
				return err
			}
			rows := make([][]string, 0, len(result.Tokens))
			for _, t := range result.Tokens {
				rows = append(rows, []string{t.ID, t.Name, t.CreatedAt, t.Type})
			}
			return d.PrintOutputRows(result, format, *output.Pretty, []string{"Token ID", "Name", "Created", "Type"}, rows)
		},
	}
}

type tokenCreateResult struct {
	Container   string                `json:"container"`
	Environment string                `json:"environment"`
	Token       cloudkitcore.APIToken `json:"token"`
	Value       string                `json:"value"`
}

// tokenCreatePlan is what asc cloudkit tokens create prints instead of
// creating. An empty AllowedOrigins means any origin.
type tokenCreatePlan struct {
	Container      string   `json:"container"`
	Environment    string   `json:"environment"`
	Name           string   `json:"name"`
	AllowedOrigins []string `json:"allowedOrigins"`
	CallbackURL    string   `json:"callbackUrl,omitempty"`
	DryRun         bool     `json:"dryRun"`
}

func tokensCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit tokens create", flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	environment := bindEnvironmentFlag(fs)
	name := fs.String("name", "", "Token name shown in CloudKit Console (required)")
	callbackURL := fs.String("callback-url", "", "URL CloudKit JS returns to after Apple sign-in")
	var origins shared.MultiStringFlag
	fs.Var(&origins, "allowed-origin", "Web origin allowed to use the token, such as https://example.com (repeatable; default: any)")
	dryRun := fs.Bool("dry-run", false, "Print the token to create without creating it")
	confirm := fs.Bool("confirm", false, "Confirm creating a token in production")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc cloudkit tokens create --container ID --environment ENV --name NAME [--allowed-origin URL]... [--callback-url URL] [flags]",
		ShortHelp:  "Create a CloudKit JS API token.",
		LongHelp: `Create a CloudKit JS API token. Apple generates the token; asc prints its
value once, in the receipt on stdout, and in no other output. Creating in
production needs --confirm; without it, or with --dry-run, asc prints the
token it would create and writes nothing.

` + consoleSessionHelp + `

Examples:
  asc cloudkit tokens create --container iCloud.com.example.app --environment development --name Web --allowed-origin https://example.com
  asc cloudkit tokens create --container iCloud.com.example.app --environment production --name Web --allowed-origin https://example.com --confirm`,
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
			if err := target.check(d); err != nil {
				return err
			}
			env, err := parseEnvironmentFlag(d, *environment)
			if err != nil {
				return err
			}
			req := cloudkitcore.APITokenRequest{Name: strings.TrimSpace(*name), CallbackURL: strings.TrimSpace(*callbackURL)}
			if req.Name == "" {
				return d.RequiredFlag("--name")
			}
			for _, flagURL := range append([]string{req.CallbackURL}, origins...) {
				if flagURL == "" {
					continue
				}
				if u, err := url.Parse(strings.TrimSpace(flagURL)); err != nil || u.Scheme == "" || u.Host == "" {
					return d.UsageErrorf("%q is not an absolute URL", flagURL)
				}
			}
			for _, origin := range origins {
				req.DomainRestrictions = append(req.DomainRestrictions, strings.TrimSpace(origin))
			}
			plan, err := planOnly(ctx, *dryRun, *confirm, env == "PRODUCTION", "tokens create")
			if err != nil {
				return err
			}
			if plan {
				result := tokenCreatePlan{Container: strings.TrimSpace(*target.container), Environment: strings.ToLower(env), Name: req.Name, AllowedOrigins: append([]string{}, req.DomainRestrictions...), CallbackURL: req.CallbackURL, DryRun: true}
				origins := "any"
				if len(result.AllowedOrigins) > 0 {
					origins = strings.Join(result.AllowedOrigins, ", ")
				}
				if err := d.PrintOutputRows(result, format, *output.Pretty,
					[]string{"Container", "Environment", "Name", "Allowed Origins", "Callback URL", "Dry Run"},
					[][]string{{result.Container, result.Environment, result.Name, origins, result.CallbackURL, "true"}}); err != nil {
					return err
				}
				return confirmRequired(d, plan, *dryRun, "create a token in production")
			}
			result := tokenCreateResult{Container: strings.TrimSpace(*target.container), Environment: strings.ToLower(env)}
			var unknown error
			err = secretsSession(ctx, d, target, env, func(ctx context.Context, c *console, path string) error {
				var err error
				result.Token, result.Value, err = c.client.CreateAPIToken(ctx, path, req)
				return unconfirmedWrite(err, &unknown)
			})
			if err == nil && unknown != nil {
				err = fmt.Errorf("CloudKit did not confirm the token was created; check with `asc cloudkit tokens list` before creating again (%s)", unknown.Error())
			}
			if err != nil {
				return err
			}
			return d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Container", "Environment", "Token ID", "Name", "Value"},
				[][]string{{result.Container, result.Environment, result.Token.ID, result.Token.Name, result.Value}})
		},
	}
}

type tokenRevokeResult struct {
	Container   string `json:"container"`
	Environment string `json:"environment"`
	TokenID     string `json:"tokenId"`
	Name        string `json:"name"`
	DryRun      bool   `json:"dryRun"`
	Revoked     bool   `json:"revoked"`
}

func tokensRevokeCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit tokens revoke", flag.ExitOnError)
	target := bindConsoleTargetFlags(fs)
	environment := bindEnvironmentFlag(fs)
	tokenID := fs.String("token-id", "", "ID of the API token to revoke (required)")
	confirm := fs.Bool("confirm", false, "Confirm revoking the token")
	dryRun := fs.Bool("dry-run", false, "Look the token up and print it without revoking it")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "revoke",
		ShortUsage: "asc cloudkit tokens revoke --container ID --environment ENV --token-id ID (--confirm | --dry-run) [flags]",
		ShortHelp:  "Revoke a CloudKit JS API token.",
		LongHelp: `Revoke a CloudKit JS API token. Without --confirm, or with --dry-run, it
only looks the token up and prints it.

` + consoleSessionHelp + `

Examples:
  asc cloudkit tokens revoke --container iCloud.com.example.app --environment development --token-id TOKEN_ID --dry-run
  asc cloudkit tokens revoke --container iCloud.com.example.app --environment development --token-id TOKEN_ID --confirm`,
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
			if err := target.check(d); err != nil {
				return err
			}
			env, err := parseEnvironmentFlag(d, *environment)
			if err != nil {
				return err
			}
			id := strings.TrimSpace(*tokenID)
			if id == "" {
				return d.RequiredFlag("--token-id")
			}
			if _, err := cloudkitcore.PathSegment("token-id", id); err != nil {
				return d.UsageError(err.Error())
			}
			plan, err := planOnly(ctx, *dryRun, *confirm, true, "tokens revoke")
			if err != nil {
				return err
			}
			result := tokenRevokeResult{Container: strings.TrimSpace(*target.container), Environment: strings.ToLower(env), TokenID: id, DryRun: plan}
			result.Name, err = revokeSecret(ctx, d, target, env, cloudkitcore.APITokenType, "API token", "tokens list", id, plan)
			if err != nil {
				return err
			}
			result.Revoked = !plan
			if err := d.PrintOutputRows(result, format, *output.Pretty,
				[]string{"Container", "Environment", "Token ID", "Name", "Dry Run", "Revoked"},
				[][]string{{result.Container, result.Environment, result.TokenID, result.Name, strconv.FormatBool(result.DryRun), strconv.FormatBool(result.Revoked)}}); err != nil {
				return err
			}
			return confirmRequired(d, plan, *dryRun, "revoke the token")
		},
	}
}
