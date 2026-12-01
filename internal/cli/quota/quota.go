package quota

import (
	"context"
	"flag"
	"fmt"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/ratebudget"
)

// NewCommand returns the quota command built on d.
func NewCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("quota", flag.ExitOnError)
	refresh := fs.Bool("refresh", false, "Make one small App Store Connect request to read the current budget first")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "quota",
		ShortUsage: "asc quota [flags]",
		ShortHelp:  "Show the App Store Connect hourly request budget per API key.",
		LongHelp: `Show the App Store Connect hourly request budget per API key.

App Store Connect allows each API key a fixed number of requests per rolling
hour, shared by every asc process that uses the key. asc records the limit and
remaining count from each response in ~/.asc/rate-limit.json; this command
prints that record without contacting Apple. Use --refresh to make one small
request first. "Resets By" is one hour after the observation, when every
request counted then has expired.

Examples:
  asc quota
  asc quota --refresh
  asc quota --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				return d.UsageError(fmt.Sprintf("unexpected argument %q", args[0]))
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageError(err.Error())
			}
			if *refresh {
				client, err := d.Client()
				if err != nil {
					return fmt.Errorf("quota: %w", err)
				}
				requestCtx, cancel := d.Timeout(ctx)
				_, err = client.GetApps(requestCtx, asc.Limit[asc.AppsOption](1))
				cancel()
				if err != nil {
					return fmt.Errorf("quota: refresh: %w", err)
				}
			}
			_ = ratebudget.Flush()
			entries, err := ratebudget.Load()
			if err != nil {
				return fmt.Errorf("quota: read rate limit state: %w", err)
			}
			result := &asc.RateLimitQuotaResult{Keys: make([]asc.RateLimitQuota, 0, len(entries))}
			for _, entry := range entries {
				result.Keys = append(result.Keys, asc.RateLimitQuota{
					KeyID:      entry.KeyID,
					Limit:      entry.Limit,
					Remaining:  entry.Remaining,
					ObservedAt: entry.ObservedAt.UTC().Format(time.RFC3339),
					ResetsBy:   entry.ObservedAt.Add(ratebudget.Window).UTC().Format(time.RFC3339),
				})
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}
