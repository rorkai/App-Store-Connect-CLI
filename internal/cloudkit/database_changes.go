package cloudkit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

// errChangesStuck stops a paginated change feed that Apple says goes on
// without a new token to follow, instead of passing its start off as all of it.
var errChangesStuck = errors.New("CloudKit reports more changes but returned no new change token, so --paginate cannot read them all; rerun without --paginate to see one page")

// ZoneChanges runs the database-wide change feed of a private or shared
// database from changeToken (empty for the whole history): the zones created,
// changed or deleted since. With paginate it follows changeToken while Apple
// reports moreComing and returns every zone in one body holding the last
// changeToken.
func (c *DatabaseClient) ZoneChanges(ctx context.Context, scope Scope, changeToken string, limit int, paginate bool) (json.RawMessage, error) {
	path, err := databasePath(scope, "/changes")
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	if limit > 0 {
		body["resultsLimit"] = limit
	}
	var zones []json.RawMessage
	seen := map[string]bool{"": true, changeToken: true}
	for {
		if changeToken != "" {
			body["changeToken"] = changeToken
		}
		var raw json.RawMessage
		if err := c.do(readonly.WithReadIntent(ctx), http.MethodPost, path, nil, body, &raw); err != nil {
			return nil, err
		}
		if !paginate {
			return raw, nil
		}
		var page struct {
			Zones       []json.RawMessage `json:"zones"`
			MoreComing  bool              `json:"moreComing"`
			ChangeToken string            `json:"changeToken"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("decode CloudKit response: %w", err)
		}
		zones = append(zones, page.Zones...)
		if page.MoreComing {
			if seen[page.ChangeToken] {
				return nil, errChangesStuck
			}
			seen[page.ChangeToken] = true
			changeToken = page.ChangeToken
			continue
		}
		if zones == nil {
			zones = []json.RawMessage{}
		}
		if page.ChangeToken != "" {
			changeToken = page.ChangeToken
		}
		return json.Marshal(map[string]any{"zones": zones, "moreComing": false, "changeToken": changeToken})
	}
}
