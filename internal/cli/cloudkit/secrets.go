package cloudkit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

// secretsSession opens the Console session and runs fn with the secrets path
// of the target environment.
func secretsSession(ctx context.Context, d *shared.Deps, flags consoleTargetFlags, env string, fn func(context.Context, *console, string) error) error {
	c, _, err := openConsole(ctx, d, *flags.appleID)
	if err != nil {
		return err
	}
	var target consoleTarget
	err = c.run(ctx, func(ctx context.Context) error {
		var err error
		if target, err = flags.resolve(ctx, d, c); err != nil {
			return err
		}
		return fn(ctx, c, target.path+"/environments/"+env+"/secrets")
	})
	if err != nil {
		return explainConsoleError(err, c.appleID, target.teamID, target.containerID)
	}
	return nil
}

func listSecrets(ctx context.Context, c *console, path string) (cloudkitcore.Secrets, error) {
	var body cloudkitcore.Secrets
	raw, err := c.client.Get(ctx, path, nil)
	if err != nil {
		return body, err
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return body, fmt.Errorf("decode CloudKit secrets: %w", err)
	}
	return body, nil
}

// unconfirmedWrite records a create or delete Apple redirected, failed with
// a 5xx or did not answer: it may have been applied, so it is never sent
// again. A 401 or 421 proves it was not, and console.run retries it.
func unconfirmedWrite(err error, unknown *error) error {
	if promoteOutcomeUnknown(err) {
		*unknown = err
		return nil
	}
	return err
}

// revokeSecret looks up the secret id of secretType and, unless plan,
// deletes it. It returns the secret's name; an unknown id is not found.
func revokeSecret(ctx context.Context, d *shared.Deps, target consoleTargetFlags, env, secretType, label, listCommand, id string, plan bool) (string, error) {
	var name string
	var unknown error
	err := secretsSession(ctx, d, target, env, func(ctx context.Context, c *console, path string) error {
		secrets, err := listSecrets(ctx, c, path)
		if err != nil {
			return err
		}
		found := false
		for _, s := range secrets.OfType(secretType) {
			if s.SecretID == id {
				found, name = true, s.Name
			}
		}
		if !found {
			return fmt.Errorf("no %s %s in %s: %w", label, id, strings.ToLower(env), asc.ErrNotFound)
		}
		if plan {
			return nil
		}
		return unconfirmedWrite(c.client.DeleteSecret(ctx, path, id), &unknown)
	})
	if err == nil && unknown != nil {
		err = fmt.Errorf("CloudKit did not confirm the %s was revoked; check with `asc cloudkit %s` before revoking again (%s)", label, listCommand, unknown.Error())
	}
	return name, err
}
