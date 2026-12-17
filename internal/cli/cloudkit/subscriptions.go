package cloudkit

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

const subscriptionsCredentialsHelp = `Credentials: on the public database (the default), a server-to-server key
from --key-id and --private-key, or ASC_CLOUDKIT_KEY_ID and
ASC_CLOUDKIT_PRIVATE_KEY_PATH, calls CloudKit Web Services. Otherwise, and
always for the private and shared databases, asc uses the CloudKit user token
from CLOUDKIT_USER_TOKEN or asc cloudkit auth login --type user --token-stdin.
--auth server or --auth user picks one when both are configured. JSON output
is the backend's response body, and stderr names the backend: webServices or
userToken.`

func subscriptionsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		FlagSetName: "cloudkit subscriptions",
		Name:        "subscriptions",
		ShortUsage:  "asc cloudkit subscriptions <subcommand> [flags]",
		ShortHelp:   "List, view, create and delete CloudKit subscriptions.",
		LongHelp: `List, view, create and delete CloudKit subscriptions.

A subscription asks CloudKit to send a push notification when records change.
asc creates query subscriptions in the public database. asc's supported
credentials can't create subscriptions in the private or shared database;
an app on a device signed in to the Apple Account creates them.

` + subscriptionsCredentialsHelp + `

Examples:
  asc cloudkit subscriptions list --container iCloud.com.example.app --environment development
  asc cloudkit subscriptions create --container iCloud.com.example.app --environment development --type Article --fires-on create,update --alert-body "New article"`,
	},
		subscriptionsListCommand(d),
		subscriptionsViewCommand(d),
		subscriptionsCreateCommand(d),
		subscriptionsDeleteCommand(d),
	)
}

// subscriptionFlags are the scope and credential flags of subscription
// commands.
type subscriptionFlags struct {
	scope     scopeFlags
	serverKey serverKeyFlags
}

func bindSubscriptionFlags(fs *flag.FlagSet, databases ...string) subscriptionFlags {
	return subscriptionFlags{scope: bindScopeFlags(fs, databases...), serverKey: bindServerKeyFlags(fs)}
}

// client returns the scope and its subscriptions client: CloudKit Web
// Services for the public database with a server-to-server key, the user-token
// database API otherwise.
func (f subscriptionFlags) client(d *shared.Deps) (cloudkitcore.Scope, cloudkitcore.SubscriptionsClient, error) {
	scope, err := f.scope.scope(d)
	if err != nil {
		return scope, nil, err
	}
	backend, err := f.serverKey.backend(d, scope)
	if err != nil {
		return scope, nil, err
	}
	noteBackend(d, backend)
	return scope, backend.(cloudkitcore.SubscriptionsClient), nil
}

// explainSubscriptionsError adds the next step to an error from a
// subscriptions request: the list command for a missing subscription, --type
// for a record type the schema lacks, and explainRecordsError otherwise.
func explainSubscriptionsError(err error, backend string, scope cloudkitcore.Scope) error {
	if !errors.Is(err, asc.ErrNotFound) {
		return explainRecordsError(err, backend)
	}
	parameter, hint := "--id", ""
	if apiErr, ok := errors.AsType[*cloudkitcore.APIError](err); ok && apiErr.NotFoundTarget() == "container" {
		parameter, hint = "--container", containerNotFoundHint
	}
	if webErr, ok := errors.AsType[*cloudkitcore.WebServicesError](err); ok {
		parameter, hint = "--container", containerNotFoundHint
		if strings.Contains(webErr.Reason, "record_type") {
			parameter, hint = "--type", "Check that the record type exists in this environment's schema; record type names are case-sensitive."
		}
	}
	jsonHint := hint
	if hint == "" {
		hint = fmt.Sprintf("List subscription IDs with `asc cloudkit subscriptions list --container %s --environment %s --database %s`.", scope.Container, scope.Environment, scope.Database)
		jsonHint = "List subscription IDs with `asc cloudkit subscriptions list --container ID --environment ENV --database DB`."
	}
	err = shared.WithDiagnostic(err, shared.DiagnosticResourceNotFound, parameter)
	return shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: hint}, jsonHint)
}

func subscriptionRows(body json.RawMessage) ([][]string, error) {
	subscriptions, err := cloudkitcore.DecodeSubscriptions(body)
	if err != nil {
		return nil, err
	}
	rows := make([][]string, 0, len(subscriptions))
	for _, s := range subscriptions {
		rows = append(rows, []string{s.ID, s.Type, s.RecordType, s.Zone, strings.Join(s.FiresOn, ",")})
	}
	return rows, nil
}

var subscriptionHeaders = []string{"Subscription ID", "Type", "Record Type", "Zone", "Fires On"}

func subscriptionIDFlag(d *shared.Deps, value string) (string, error) {
	id := strings.TrimSpace(value)
	if id == "" {
		return "", d.RequiredFlag("--id")
	}
	if _, err := cloudkitcore.PathSegment("id", id); err != nil {
		return "", d.UsageError(err.Error())
	}
	return id, nil
}

func subscriptionsListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit subscriptions list", flag.ExitOnError)
	flags := bindSubscriptionFlags(fs, allDatabases()...)
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc cloudkit subscriptions list --container ID --environment ENV [--database DB] [flags]",
		ShortHelp:  "List the subscriptions of a CloudKit database.",
		LongHelp: `List the subscriptions of a CloudKit database.

Apple returns every subscription in one response.

` + subscriptionsCredentialsHelp + `

Examples:
  asc cloudkit subscriptions list --container iCloud.com.example.app --environment development
  asc cloudkit subscriptions list --container iCloud.com.example.app --environment production --database private --output json`,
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
			scope, client, err := flags.client(d)
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			body, err := client.ListSubscriptions(reqCtx, scope)
			if err != nil {
				return explainSubscriptionsError(err, client.Name(), scope)
			}
			rows, err := subscriptionRows(body)
			if err != nil {
				return err
			}
			return printRaw(d, body, format, *output.Pretty, subscriptionHeaders, rows)
		},
	}
}

func subscriptionsViewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit subscriptions view", flag.ExitOnError)
	flags := bindSubscriptionFlags(fs, allDatabases()...)
	id := fs.String("id", "", "Subscription ID")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "view",
		ShortUsage: "asc cloudkit subscriptions view --container ID --environment ENV [--database DB] --id ID [flags]",
		ShortHelp:  "Show one CloudKit subscription.",
		LongHelp: `Show one CloudKit subscription.

A missing subscription exits 4.

` + subscriptionsCredentialsHelp + `

Examples:
  asc cloudkit subscriptions view --container iCloud.com.example.app --environment development --id new-articles`,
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
			subscriptionID, err := subscriptionIDFlag(d, *id)
			if err != nil {
				return err
			}
			scope, client, err := flags.client(d)
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			body, err := client.ViewSubscription(reqCtx, scope, subscriptionID)
			if err != nil {
				return explainSubscriptionsError(err, client.Name(), scope)
			}
			rows, err := subscriptionRows(body)
			if err != nil {
				return err
			}
			return printRaw(d, body, format, *output.Pretty, subscriptionHeaders, rows)
		},
	}
}

func subscriptionsCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit subscriptions create", flag.ExitOnError)
	flags := bindSubscriptionFlags(fs, cloudkitcore.DatabasePublic)
	fs.Lookup("auth").Usage = "Credential to use: server (a server-to-server key, the only credential that can create subscriptions)"
	recordType := fs.String("type", "", "Record type the subscription watches")
	var filters shared.MultiStringFlag
	fs.Var(&filters, "filter", `Only records matching "field <comparator> value" (repeatable; all must match)`)
	firesOn := fs.String("fires-on", "", "Record changes that fire: comma-separated create, update, delete")
	firesOnce := fs.Bool("fires-once", false, "Delete the subscription after it fires once")
	alertBody := fs.String("alert-body", "", "Alert text of the push notification")
	sound := fs.String("sound", "", "Sound file name of the push notification, or default")
	badge := fs.Bool("badge", false, "Increment the app's badge")
	contentAvailable := fs.Bool("content-available", false, "Send a silent (content-available) notification")
	id := fs.String("id", "", "Subscription ID (default: a new UUID)")
	dryRun := fs.Bool("dry-run", false, "Check the ID is free and print the subscription without creating it")
	confirm := fs.Bool("confirm", false, "Confirm creating a subscription in production")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc cloudkit subscriptions create --container ID --environment ENV --type TYPE --fires-on EVENTS [flags]",
		ShortHelp:  "Create a query subscription in the public database.",
		LongHelp: `Create a query subscription in the public database.

CloudKit replaces a subscription that has the same ID, so asc refuses an --id
that already exists (exit 5); delete it first to change it. --dry-run checks
the ID and prints the subscription without creating it. Creating in
production needs --confirm; without it asc prints the subscription and exits
2.

Filters are "field <comparator> value". Comparators are CloudKit names, such
as EQUALS or BEGINS_WITH, or ==, !=, <, <=, >, >=. A value is a quoted string,
a JSON list, a number, true, false, or a bare string.

Credentials: a server-to-server key from --key-id and --private-key, or
ASC_CLOUDKIT_KEY_ID and ASC_CLOUDKIT_PRIVATE_KEY_PATH. The CloudKit user
token cannot create subscriptions, so --auth user, --database private or
shared, and a missing server-to-server key are usage errors (exit 2).

Examples:
  asc cloudkit subscriptions create --container iCloud.com.example.app --environment development --type Article --fires-on create,update --alert-body "New article"
  asc cloudkit subscriptions create --container iCloud.com.example.app --environment production --type Article --filter "featured == true" --fires-on create --content-available --id featured-articles --confirm`,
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
			if db := strings.TrimSpace(*flags.scope.database); db == cloudkitcore.DatabasePrivate || db == cloudkitcore.DatabaseShared {
				return d.UsageErrorf("--database %s: asc's supported credentials can't create subscriptions in the private or shared database; an app on a device signed in to the Apple Account creates them", db)
			}
			if strings.EqualFold(strings.TrimSpace(*flags.serverKey.auth), "user") {
				return d.UsageError("--auth user: the CloudKit user token cannot create subscriptions; use a server-to-server key")
			}
			scope, err := flags.scope.scope(d)
			if err != nil {
				return err
			}
			subscription := cloudkitcore.QuerySubscription{
				RecordType:       strings.TrimSpace(*recordType),
				FiresOnce:        *firesOnce,
				AlertBody:        *alertBody,
				SoundName:        strings.TrimSpace(*sound),
				ShouldBadge:      *badge,
				ContentAvailable: *contentAvailable,
			}
			if subscription.RecordType == "" {
				return d.RequiredFlag("--type")
			}
			if strings.TrimSpace(*firesOn) == "" {
				return d.RequiredFlag("--fires-on")
			}
			if subscription.FiresOn, err = cloudkitcore.ParseFiresOn(*firesOn); err != nil {
				return d.UsageError(err.Error())
			}
			for _, raw := range filters {
				filter, err := cloudkitcore.ParseFilter(raw)
				if err != nil {
					return d.UsageError("--filter: " + err.Error())
				}
				subscription.Filters = append(subscription.Filters, filter)
			}
			idSet := strings.TrimSpace(*id) != ""
			subscription.ID = uuid.NewString()
			if idSet {
				if subscription.ID, err = subscriptionIDFlag(d, *id); err != nil {
					return err
				}
			}
			plan, err := planOnly(ctx, *dryRun, *confirm, isProduction(scope), "subscription create")
			if err != nil {
				return err
			}
			backend, err := flags.serverKey.backend(d, scope)
			if err != nil && !errors.Is(err, cloudkitcore.ErrAuth) {
				return err
			}
			web, ok := backend.(*cloudkitcore.WebServicesClient)
			if !ok {
				return d.UsageErrorf("creating a subscription needs a server-to-server key, which the CloudKit user token cannot replace: pass --key-id and --private-key, or set %s and %s, with a key from CloudKit Console > Settings > Tokens & Keys", keyIDEnvVar, privateKeyPathEnvVar)
			}
			noteBackend(d, web)
			if idSet {
				reqCtx, cancel := d.Timeout(ctx)
				_, err := web.ViewSubscription(reqCtx, scope, subscription.ID)
				cancel()
				switch {
				case err == nil:
					return fmt.Errorf("%w: subscription %q already exists and CloudKit would replace it; delete it with `asc cloudkit subscriptions delete` or choose another --id", asc.ErrConflict, subscription.ID)
				case !errors.Is(err, asc.ErrNotFound):
					return explainSubscriptionsError(err, web.Name(), scope)
				}
			}
			result := &asc.CloudKitSubscriptionCreateResult{
				Backend:        web.Name(),
				Container:      scope.Container,
				Environment:    scope.Environment,
				Database:       scope.Database,
				SubscriptionID: subscription.ID,
				DryRun:         plan,
			}
			if plan {
				if result.Subscription, err = json.Marshal(subscription.WebServicesBody()); err != nil {
					return err
				}
				if err := d.PrintOutput(result, format, *output.Pretty); err != nil {
					return err
				}
				return confirmRequired(d, plan, *dryRun, "create a subscription in production")
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			body, err := web.CreateSubscription(reqCtx, scope, subscription)
			if err != nil {
				return explainSubscriptionsError(err, web.Name(), scope)
			}
			var created struct {
				Subscriptions []json.RawMessage `json:"subscriptions"`
			}
			if err := json.Unmarshal(body, &created); err != nil {
				return fmt.Errorf("decode CloudKit response: %w", err)
			}
			result.Subscription = created.Subscriptions[0]
			return d.PrintOutput(result, format, *output.Pretty)
		},
	}
}

func subscriptionsDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit subscriptions delete", flag.ExitOnError)
	flags := bindSubscriptionFlags(fs, allDatabases()...)
	id := fs.String("id", "", "Subscription ID")
	dryRun := fs.Bool("dry-run", false, "Check the subscription exists without deleting it")
	confirm := fs.Bool("confirm", false, "Confirm the deletion")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "delete",
		ShortUsage: "asc cloudkit subscriptions delete --container ID --environment ENV [--database DB] --id ID (--dry-run | --confirm) [flags]",
		ShortHelp:  "Delete a CloudKit subscription.",
		LongHelp: `Delete a CloudKit subscription.

asc checks the subscription exists first, because CloudKit reports success for
an ID it does not have; a missing subscription exits 4. --dry-run stops after
that check. Deleting needs --confirm; without it asc prints the check and
exits 2.

` + subscriptionsCredentialsHelp + `

Examples:
  asc cloudkit subscriptions delete --container iCloud.com.example.app --environment development --id new-articles --dry-run
  asc cloudkit subscriptions delete --container iCloud.com.example.app --environment development --id new-articles --confirm`,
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
			subscriptionID, err := subscriptionIDFlag(d, *id)
			if err != nil {
				return err
			}
			plan, err := planOnly(ctx, *dryRun, *confirm, true, "subscription delete")
			if err != nil {
				return err
			}
			scope, client, err := flags.client(d)
			if err != nil {
				return err
			}
			viewCtx, cancel := d.Timeout(ctx)
			_, err = client.ViewSubscription(viewCtx, scope, subscriptionID)
			cancel()
			if err != nil {
				return explainSubscriptionsError(err, client.Name(), scope)
			}
			result := &asc.CloudKitSubscriptionDeleteResult{
				Backend:        client.Name(),
				Container:      scope.Container,
				Environment:    scope.Environment,
				Database:       scope.Database,
				SubscriptionID: subscriptionID,
			}
			result.DryRun = plan
			if !plan {
				reqCtx, cancel := d.Timeout(ctx)
				defer cancel()
				if err := client.DeleteSubscription(reqCtx, scope, subscriptionID); err != nil {
					return explainSubscriptionsError(err, client.Name(), scope)
				}
				result.Deleted = true
			}
			if err := d.PrintOutput(result, format, *output.Pretty); err != nil {
				return err
			}
			return confirmRequired(d, plan, *dryRun, "delete the subscription")
		},
	}
}
