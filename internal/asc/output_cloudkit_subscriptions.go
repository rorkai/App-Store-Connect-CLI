package asc

import (
	"encoding/json"
	"strconv"
)

// CloudKitSubscriptionCreateResult is the receipt of asc cloudkit
// subscriptions create. Subscription is Apple's created subscription, or with
// --dry-run the subscription asc would send.
type CloudKitSubscriptionCreateResult struct {
	Backend        string          `json:"backend"`
	Container      string          `json:"container"`
	Environment    string          `json:"environment"`
	Database       string          `json:"database"`
	SubscriptionID string          `json:"subscriptionId"`
	DryRun         bool            `json:"dryRun"`
	Subscription   json.RawMessage `json:"subscription"`
}

// CloudKitSubscriptionDeleteResult is the receipt of asc cloudkit
// subscriptions delete. Deleted is false on a dry run.
type CloudKitSubscriptionDeleteResult struct {
	Backend        string `json:"backend"`
	Container      string `json:"container"`
	Environment    string `json:"environment"`
	Database       string `json:"database"`
	SubscriptionID string `json:"subscriptionId"`
	DryRun         bool   `json:"dryRun"`
	Deleted        bool   `json:"deleted"`
}

func cloudKitSubscriptionCreateRows(r *CloudKitSubscriptionCreateResult) ([]string, [][]string) {
	return []string{"Subscription ID", "Container", "Environment", "Database", "Backend", "Dry Run"},
		[][]string{{r.SubscriptionID, r.Container, r.Environment, r.Database, r.Backend, strconv.FormatBool(r.DryRun)}}
}

func cloudKitSubscriptionDeleteRows(r *CloudKitSubscriptionDeleteResult) ([]string, [][]string) {
	return []string{"Subscription ID", "Container", "Environment", "Database", "Backend", "Dry Run", "Deleted"},
		[][]string{{r.SubscriptionID, r.Container, r.Environment, r.Database, r.Backend, strconv.FormatBool(r.DryRun), strconv.FormatBool(r.Deleted)}}
}
