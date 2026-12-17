package shared

import (
	"fmt"
	"strings"
)

// AppScopeMismatchError reports a resource that is not part of the selected
// app. OwnerAppID is empty when the owning app is unknown.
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
		fix := "set ASC_APP_ID to the ID of the app that owns it"
		if owner != "" {
			fix = "set ASC_APP_ID=" + owner + " to use the app that owns it"
		}
		return fmt.Sprintf("App %s was selected from ASC_APP_ID or the default app in your asc config; %s, or set ASC_APP_ID= (empty) to use the ID alone.", selected, fix)
	}
	if !strings.EqualFold(selected, strings.TrimSpace(d.ResolveAppID(""))) {
		return ""
	}
	source := "the default app in your asc config"
	if env, ok := d.lookupEnv("ASC_APP_ID"); ok && strings.TrimSpace(env) != "" {
		source = "ASC_APP_ID"
	}
	fix := "pass --app with the ID of the app that owns it"
	if owner != "" {
		fix = "pass --app " + owner + " to use the app that owns it"
	}
	return fmt.Sprintf("App %s was selected from %s because --app was not passed; %s.", selected, source, fix)
}

// OwnerAppHint names the fix for a mismatch whose selected app did not come
// from ASC_APP_ID or the config default app.
func (e *AppScopeMismatchError) OwnerAppHint() string {
	selected := strings.TrimSpace(e.SelectedAppID)
	if owner := strings.TrimSpace(e.OwnerAppID); owner != "" {
		return fmt.Sprintf("Pass --app %s to use the app that owns it, or pass a resource ID from app %s.", owner, selected)
	}
	return fmt.Sprintf("Pass --app with the ID of the app that owns it, or pass a resource ID from app %s.", selected)
}
