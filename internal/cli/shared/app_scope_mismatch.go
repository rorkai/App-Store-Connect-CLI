package shared

import (
	"fmt"
	"strings"
)

// AppScopeMismatchError reports a resource that belongs to OwnerAppID rather
// than the selected app.
type AppScopeMismatchError struct {
	Err           error
	OwnerAppID    string
	SelectedAppID string
}

func (e *AppScopeMismatchError) Error() string { return e.Err.Error() }

func (e *AppScopeMismatchError) Unwrap() error { return e.Err }

// ConfiguredAppScopeHint explains a mismatch whose selected app came from
// ASC_APP_ID or the config default app rather than --app, and names the fix:
// --app when the command has one (appFlag), otherwise ASC_APP_ID. A command
// without --app takes its app only from that configuration, so its hint reads
// no setting again. It returns "" when the selected app is not the configured
// one.
func (d *Deps) ConfiguredAppScopeHint(mismatch *AppScopeMismatchError, appFlag bool) string {
	selected := strings.TrimSpace(mismatch.SelectedAppID)
	owner := strings.TrimSpace(mismatch.OwnerAppID)
	if selected == "" {
		return ""
	}
	if !appFlag {
		return fmt.Sprintf("App %s was selected from ASC_APP_ID or the default app in your asc config; set ASC_APP_ID=%s to use the app that owns it, or set ASC_APP_ID= (empty) to use the ID alone.", selected, owner)
	}
	return d.configuredAppHint(selected, "pass --app "+owner+" to use the app that owns it")
}

// ConfiguredAppSelectorHint explains a selector that matched nothing in an
// app that came from ASC_APP_ID or the config default app rather than --app.
// It returns "" when the app is not the configured one.
func (d *Deps) ConfiguredAppSelectorHint(selectedAppID string) string {
	return d.configuredAppHint(selectedAppID, "pass --app with the ID of the app that owns it")
}

func (d *Deps) configuredAppHint(selectedAppID, fix string) string {
	selected := strings.TrimSpace(selectedAppID)
	if selected == "" || !strings.EqualFold(selected, strings.TrimSpace(d.ResolveAppID(""))) {
		return ""
	}
	source := "the default app in your asc config"
	if env, ok := d.lookupEnv("ASC_APP_ID"); ok && strings.TrimSpace(env) != "" {
		source = "ASC_APP_ID"
	}
	return fmt.Sprintf("App %s was selected from %s because --app was not passed; %s.", selected, source, fix)
}

// OwnerAppHint names the fix for a mismatch whose selected app did not come
// from ASC_APP_ID or the config default app.
func (e *AppScopeMismatchError) OwnerAppHint() string {
	return fmt.Sprintf("Pass --app %s to use the app that owns it, or pass a resource ID from app %s.", strings.TrimSpace(e.OwnerAppID), strings.TrimSpace(e.SelectedAppID))
}
