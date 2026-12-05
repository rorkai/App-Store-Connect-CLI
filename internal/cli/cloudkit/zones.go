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
		ShortHelp:  "List, create and delete CloudKit record zones.",
		LongHelp: `List, create and delete record zones in a CloudKit private or shared
database.

` + zonesTokenHelp + `

Examples:
  asc cloudkit zones list --container iCloud.com.example.app --environment development
  asc cloudkit zones create --container iCloud.com.example.app --environment development --name Notes`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			zonesListCommand(d),
			zonesCreateCommand(d),
			zonesDeleteCommand(d),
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
		rows = append(rows, []string{z.ZoneName, z.ZoneType, fmt.Sprint(z.Atomic)})
	}
	return rows, nil
}

// cloudkitZone is the part of Apple's CKDBZone the tables show.
type cloudkitZone struct {
	ZoneName string `json:"zoneName"`
	ZoneType string `json:"zoneType"`
	Atomic   bool   `json:"atomic"`
}

var zoneHeaders = []string{"Zone", "Type", "Atomic"}

func zonesListCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit zones list", flag.ExitOnError)
	scopeFlags := bindScopeFlags(fs, cloudkitcore.DatabasePrivate, false)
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
			scope, err := scopeFlags.scope(d, cloudkitcore.DatabasePrivate, cloudkitcore.DatabaseShared)
			if err != nil {
				return err
			}
			client, err := userTokenClient(d)
			if err != nil {
				return err
			}
			raw, err := client.ListZones(ctx, scope, *paginate)
			if err != nil {
				return explainRecordsError(err, client.Name(), scope.Container)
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

func zoneScope(d *shared.Deps, scopeFlags scopeFlags, name string, databases ...string) (cloudkitcore.Scope, error) {
	scope, err := scopeFlags.scope(d, databases...)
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

func zonesCreateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit zones create", flag.ExitOnError)
	scopeFlags := bindScopeFlags(fs, cloudkitcore.DatabasePrivate, false)
	name := bindZoneNameFlag(fs)
	confirm := fs.Bool("confirm", false, "Confirm creating a zone in the production environment")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "create",
		ShortUsage: "asc cloudkit zones create --container ID --environment ENV [--database private] --name ZONE [--confirm]",
		ShortHelp:  "Create a custom record zone in the private database.",
		LongHelp: `Create a custom record zone in a CloudKit private database. Creating a
zone in production needs --confirm.

` + zonesTokenHelp + `

JSON output is Apple's response body unchanged.

Examples:
  asc cloudkit zones create --container iCloud.com.example.app --environment development --name Notes`,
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
			scope, err := zoneScope(d, scopeFlags, *name, cloudkitcore.DatabasePrivate)
			if err != nil {
				return err
			}
			if err := requireWriteAllowed(ctx, d, scope, false, *confirm, "zones create"); err != nil {
				return err
			}
			client, err := userTokenClient(d)
			if err != nil {
				return err
			}
			raw, err := client.CreateZone(ctx, scope)
			if err != nil {
				return explainRecordsError(err, client.Name(), scope.Container)
			}
			rows, err := zoneRows(raw)
			if err != nil {
				return err
			}
			return printRaw(d, raw, format, *output.Pretty, zoneHeaders, rows)
		},
	}
}

func zonesDeleteCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit zones delete", flag.ExitOnError)
	scopeFlags := bindScopeFlags(fs, cloudkitcore.DatabasePrivate, false)
	name := bindZoneNameFlag(fs)
	confirm := fs.Bool("confirm", false, "Confirm deleting the zone and every record in it")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name:       "delete",
		ShortUsage: "asc cloudkit zones delete --container ID --environment ENV [--database private|shared] --name ZONE --confirm",
		ShortHelp:  "Delete a record zone and every record in it.",
		LongHelp: `Delete a record zone and every record in it from a CloudKit private or
shared database. Needs --confirm.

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
			scope, err := zoneScope(d, scopeFlags, *name, cloudkitcore.DatabasePrivate, cloudkitcore.DatabaseShared)
			if err != nil {
				return err
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}
			if err := requireWriteAllowed(ctx, d, scope, false, true, "zones delete"); err != nil {
				return err
			}
			client, err := userTokenClient(d)
			if err != nil {
				return err
			}
			if err := client.DeleteZone(ctx, scope); err != nil {
				return explainRecordsError(err, client.Name(), scope.Container)
			}
			return d.PrintOutput(&asc.CloudKitZoneDeleteResult{
				Container:   scope.Container,
				Environment: scope.Environment,
				Database:    scope.Database,
				Zone:        scope.Zone,
				Deleted:     true,
			}, format, *output.Pretty)
		},
	}
}
