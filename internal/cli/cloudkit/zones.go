package cloudkit

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

const zonesTokenHelp = `Zones use the CloudKit user token from CLOUDKIT_USER_TOKEN or
asc cloudkit auth login --type user --token-stdin.`

func zonesCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit zones", flag.ExitOnError)
	return &ffcli.Command{
		Name:       "zones",
		ShortUsage: "asc cloudkit zones <subcommand> [flags]",
		ShortHelp:  "List, delete and follow changes to CloudKit record zones.",
		LongHelp: `List and delete record zones in a CloudKit private or shared database,
and list the zones changed since a sync token.
asc's supported credentials can't create zones; an app on a device signed in
to the Apple Account creates them.

` + zonesTokenHelp + `

Examples:
  asc cloudkit zones list --container iCloud.com.example.app --environment development
  asc cloudkit zones delete --container iCloud.com.example.app --environment development --name Notes --dry-run
  asc cloudkit zones delete --container iCloud.com.example.app --environment development --name Notes --confirm
  asc cloudkit zones changes --container iCloud.com.example.app --environment development`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			zonesListCommand(d),
			zonesDeleteCommand(d),
			zonesChangesCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

func zoneRows(raw json.RawMessage) ([][]string, error) {
	var body struct {
		Zones []cloudkitZone `json:"zones"`
		Zone  *cloudkitZone  `json:"zone"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, fmt.Errorf("decode CloudKit zones: %w", err)
	}
	if body.Zone != nil {
		body.Zones = append(body.Zones, *body.Zone)
	}
	rows := make([][]string, 0, len(body.Zones))
	for _, z := range body.Zones {
		rows = append(rows, []string{z.ZoneName, z.ZoneType, fmt.Sprint(z.Atomic), z.OwnerRecordName})
	}
	return rows, nil
}

// cloudkitZone is the part of Apple's CKDBZone the tables show.
type cloudkitZone struct {
	ZoneName        string `json:"zoneName"`
	ZoneType        string `json:"zoneType"`
	Atomic          bool   `json:"atomic"`
	OwnerRecordName string `json:"ownerRecordName"`
}

var zoneHeaders = []string{"Zone", "Type", "Atomic", "Owner"}

func zonesListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit zones list", flag.ExitOnError)
	scopeFlags := bindScopeFlags(fs, cloudkitcore.DatabasePrivate, cloudkitcore.DatabaseShared)
	paginate := fs.Bool("paginate", false, "Fetch every page")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc cloudkit zones list --container ID --environment ENV [--database private|shared] [flags]",
		ShortHelp:  "List the record zones of a database.",
		LongHelp: `List the record zones of a CloudKit private or shared database.

` + zonesTokenHelp + `

JSON output is Apple's response body unchanged. With --paginate, the zones of
every page are returned in one body without continuationToken.

Examples:
  asc cloudkit zones list --container iCloud.com.example.app --environment development
  asc cloudkit zones list --container iCloud.com.example.app --environment production --database shared --paginate --output json`,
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
			scope, err := scopeFlags.scope(d)
			if err != nil {
				return err
			}
			client, err := userTokenClient(d)
			if err != nil {
				return err
			}
			raw, err := client.ListZones(ctx, scope, *paginate)
			if err != nil {
				return explainRecordsError(err, client.Name())
			}
			rows, err := zoneRows(raw)
			if err != nil {
				return err
			}
			return printRaw(d, raw, format, *output.Pretty, zoneHeaders, rows)
		},
	}
}

func bindZoneNameFlag(fs *flag.FlagSet) *string {
	return fs.String("name", "", "Zone name")
}

func zoneScope(d *shared.Deps, scopeFlags scopeFlags, name string) (cloudkitcore.Scope, error) {
	scope, err := scopeFlags.scope(d)
	if err != nil {
		return scope, err
	}
	if strings.TrimSpace(name) == "" {
		return scope, d.RequiredFlag("--name")
	}
	if _, err := cloudkitcore.PathSegment("name", name); err != nil {
		return scope, d.UsageError(err.Error())
	}
	scope.Zone = strings.TrimSpace(name)
	if scope.Zone == cloudkitcore.DefaultZone {
		return scope, d.UsageErrorf("--name must name a custom zone, not %s", cloudkitcore.DefaultZone)
	}
	return scope, nil
}

func zonesDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit zones delete", flag.ExitOnError)
	scopeFlags := bindScopeFlags(fs, cloudkitcore.DatabasePrivate, cloudkitcore.DatabaseShared).withZoneOwner()
	name := bindZoneNameFlag(fs)
	dryRun := fs.Bool("dry-run", false, "Check the zone exists without deleting it")
	confirm := fs.Bool("confirm", false, "Confirm deleting the zone and every record in it")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "delete",
		ShortUsage: "asc cloudkit zones delete --container ID --environment ENV [--database private|shared [--zone-owner OWNER]] --name ZONE (--dry-run | --confirm)",
		ShortHelp:  "Delete a record zone and every record in it.",
		LongHelp: `Delete a record zone and every record in it from a CloudKit private or
shared database. --dry-run checks the zone exists and deletes nothing.
Deleting needs --confirm; without it asc runs the same check and exits 2. A
missing zone exits 4.

` + zonesTokenHelp + `

Examples:
  asc cloudkit zones delete --container iCloud.com.example.app --environment development --name Notes --confirm`,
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
			scope, err := zoneScope(d, scopeFlags, *name)
			if err != nil {
				return err
			}
			plan, err := planOnly(ctx, *dryRun, *confirm, true, "zones delete")
			if err != nil {
				return err
			}
			client, err := userTokenClient(d)
			if err != nil {
				return err
			}
			result := &asc.CloudKitZoneDeleteResult{
				Container:   scope.Container,
				Environment: scope.Environment,
				Database:    scope.Database,
				Zone:        scope.Zone,
			}
			if plan {
				if err := requireZone(ctx, client, scope); err != nil {
					return err
				}
			} else {
				if err := client.DeleteZone(ctx, scope); err != nil {
					return explainRecordsError(err, client.Name())
				}
				result.Deleted = true
			}
			if err := d.PrintOutput(result, format, *output.Pretty); err != nil {
				return err
			}
			return confirmRequired(d, plan, *dryRun, "delete the zone and every record in it")
		},
	}
}

// requireZone fails with a not-found error unless scope's zone exists.
func requireZone(ctx context.Context, client *cloudkitcore.DatabaseClient, scope cloudkitcore.Scope) error {
	raw, err := client.ListZones(ctx, scope, true)
	if err != nil {
		return explainRecordsError(err, client.Name())
	}
	var body struct {
		Zones []cloudkitZone `json:"zones"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return fmt.Errorf("decode CloudKit zones: %w", err)
	}
	for _, z := range body.Zones {
		if z.ZoneName == scope.Zone && (scope.ZoneOwner == "" || z.OwnerRecordName == scope.ZoneOwner) {
			return nil
		}
	}
	hint := fmt.Sprintf("List zones with `asc cloudkit zones list --container %s --environment %s --database %s`.", scope.Container, scope.Environment, scope.Database)
	err = shared.WithDiagnostic(fmt.Errorf("zone %q does not exist: %w", scope.Zone, asc.ErrNotFound), shared.DiagnosticResourceNotFound, "--name")
	return shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: hint}, hint)
}
