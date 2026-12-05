package cloudkit

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

func zonesChangesCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit zones changes", flag.ExitOnError)
	scopeFlags := bindScopeFlags(fs, cloudkitcore.DatabasePrivate, false)
	syncToken := fs.String("sync-token", "", "Change token from an earlier run; omit to start at the database's first change")
	limit := fs.Int("limit", 0, "Zones per page (1-200; Apple's default when unset)")
	paginate := fs.Bool("paginate", false, "Fetch every page of changes")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "changes",
		ShortUsage: "asc cloudkit zones changes --container ID --environment ENV [--database private|shared] [--sync-token TOKEN] [flags]",
		ShortHelp:  "List zones changed in a database since a sync token.",
		LongHelp: `List the record zones created, changed or deleted in a private or shared
database since a sync token: the database-wide change feed a sync engine
reads before asc cloudkit records changes on each changed zone.

` + zonesTokenHelp + `

JSON output is Apple's response: zones (type existing or deleted), moreComing,
and changeToken. Pass changeToken to --sync-token next time to see only newer
changes. With --paginate, asc follows changeToken until moreComing is false
and returns every zone with the last token.

Examples:
  asc cloudkit zones changes --container iCloud.com.example.app --environment development
  asc cloudkit zones changes --container iCloud.com.example.app --environment development --sync-token TOKEN --paginate --output json`,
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
			if wasFlagSet(fs, "limit") && (*limit < 1 || *limit > cloudkitcore.MaxBatchSize) {
				return d.UsageErrorf("--limit must be between 1 and %d", cloudkitcore.MaxBatchSize)
			}
			client, err := userTokenClient(d)
			if err != nil {
				return err
			}
			raw, err := client.ZoneChanges(ctx, scope, strings.TrimSpace(*syncToken), *limit, *paginate)
			if err != nil {
				return explainRecordsError(err, client.Name())
			}
			var page struct {
				Zones []struct {
					Type     string       `json:"type"`
					ZoneName string       `json:"zoneName"`
					Zone     cloudkitZone `json:"zone"`
				} `json:"zones"`
				MoreComing  bool   `json:"moreComing"`
				ChangeToken string `json:"changeToken"`
			}
			if err := json.Unmarshal(raw, &page); err != nil {
				return fmt.Errorf("decode CloudKit response: %w", err)
			}
			rows := make([][]string, 0, len(page.Zones))
			for _, z := range page.Zones {
				rows = append(rows, []string{z.ZoneName, z.Type, z.Zone.ZoneType})
			}
			if err := printRaw(d, raw, format, *output.Pretty, []string{"Zone", "Change", "Type"}, rows); err != nil {
				return err
			}
			if format != "json" {
				fmt.Fprintf(d.IO.ErrOut, "Sync token: %s\n", page.ChangeToken)
				if page.MoreComing {
					fmt.Fprintln(d.IO.ErrOut, "More changes are available; use --paginate or pass the sync token again.")
				}
			}
			return nil
		},
	}
}
