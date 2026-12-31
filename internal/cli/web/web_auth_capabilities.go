package web

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
	webref "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web/reference"
)

var (
	resolveWebAuthCredentialsFn = shared.ResolveAuthCredentialsMetadata
	newWebAuthClientFn          = webcore.NewClient
	lookupWebAuthKeyFn          = func(ctx context.Context, client *webcore.Client, keyID string) (*webcore.APIKeyRoleLookup, error) {
		return client.LookupAPIKeyRoles(ctx, keyID)
	}
	resolveWebAuthRefFn = webref.Resolve
)

type webAuthCapabilitiesResult struct {
	KeyID                 string                          `json:"keyId"`
	Name                  string                          `json:"name,omitempty"`
	Kind                  string                          `json:"kind"`
	Roles                 []string                        `json:"roles"`
	RoleSource            string                          `json:"roleSource"`
	Active                bool                            `json:"active"`
	KeyType               string                          `json:"keyType,omitempty"`
	LastUsed              string                          `json:"lastUsed,omitempty"`
	Lookup                string                          `json:"lookup"`
	ResolvedFrom          string                          `json:"resolvedFrom"`
	Profile               string                          `json:"profile,omitempty"`
	GeneratedBy           *webcoreKeyActorResult          `json:"generatedBy,omitempty"`
	RevokedBy             *webcoreKeyActorResult          `json:"revokedBy,omitempty"`
	RoleDetails           []webAuthRoleDetailResult       `json:"roleDetails,omitempty"`
	Capabilities          []webAuthCapabilityResult       `json:"capabilities"`
	DocumentedAccess      []webAuthDocumentedAccessResult `json:"documentedAccess,omitempty"`
	Sources               []webAuthSourceResult           `json:"sources,omitempty"`
	Scope                 *webAuthScopeResult             `json:"scope,omitempty"`
	KeyNotes              *webAuthKeyNotesResult          `json:"keyNotes,omitempty"`
	UnknownRoles          []string                        `json:"unknownRoles,omitempty"`
	Limitations           []string                        `json:"limitations,omitempty"`
	ReferencePurpose      string                          `json:"referencePurpose,omitempty"`
	ReferenceLastVerified string                          `json:"referenceLastVerified,omitempty"`
}

type webcoreKeyActorResult struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type webAuthRoleDetailResult struct {
	Code                  string   `json:"code"`
	Label                 string   `json:"label"`
	UIAliases             []string `json:"uiAliases,omitempty"`
	TeamKeySelectable     bool     `json:"teamKeySelectable"`
	IndividualKeyEligible bool     `json:"individualKeyEligible"`
	Summary               string   `json:"summary,omitempty"`
	Capabilities          []string `json:"capabilities,omitempty"`
	Notes                 []string `json:"notes,omitempty"`
	ExampleTasks          []string `json:"exampleTasks,omitempty"`
	NotableActions        []string `json:"notableExclusiveActions,omitempty"`
}

type webAuthCapabilityResult struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Summary string `json:"summary,omitempty"`
}

type webAuthDocumentedAccessResult struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Summary    string   `json:"summary,omitempty"`
	Roles      []string `json:"roles,omitempty"`
	RoleLabels []string `json:"roleLabels,omitempty"`
}

type webAuthSourceResult struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

type webAuthScopeResult struct {
	AppliesToAllApps bool   `json:"appliesToAllApps,omitempty"`
	Summary          string `json:"summary,omitempty"`
}

type webAuthKeyNotesResult struct {
	Kind                        string   `json:"kind"`
	RequiredCreatorRoles        []string `json:"requiredCreatorRoles,omitempty"`
	SelectableRoles             []string `json:"selectableRoles,omitempty"`
	EditableAfterCreation       *bool    `json:"editableAfterCreation,omitempty"`
	EligibleUserRoles           []string `json:"eligibleUserRoles,omitempty"`
	OneActiveKeyPerUser         *bool    `json:"oneActiveKeyPerUser,omitempty"`
	DefaultGenerationPermission string   `json:"defaultGenerationPermission,omitempty"`
	ManageableBy                []string `json:"manageableBy,omitempty"`
}

// newWebAuthCapabilitiesCommand returns exact key-role lookup via App Store Connect web-session endpoints.
func newWebAuthCapabilitiesCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("web auth capabilities", flag.ExitOnError)

	authFlags := bindWebSessionFlags(fs)
	keyID := fs.String("key-id", "", "API key ID to inspect (optional; defaults to the currently selected CLI API key)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "capabilities",
		ShortUsage: "asc web auth capabilities [--key-id ID] [flags]",
		ShortHelp:  "Show exact web-visible API key roles and full documented capability metadata.",
		LongHelp: `WEB SESSION WORKFLOWS

Return exact role metadata for an App Store Connect API key using Apple web-session endpoints, then map those roles to the bundled Apple capability reference.
Use "asc account status" to check whether the API credential can list apps.
Add --app APP_ID to asc account status to check access to a specific app. This
read probe confirms access to that resource. The web command reports the
documented role capabilities.

JSON output includes:
  - exact role codes and role details
  - aggregated capability groups
  - flattened documented access with role provenance
  - bundled reference sources
  - key-specific notes and scope metadata
  - reference limitations and verification date

If --key-id is omitted, the command resolves the current API key ID from the selected asc auth metadata and uses the active web session only for the exact web lookup.
That metadata-only resolution avoids loading private key material just to pick the key ID.
For deterministic cache selection, prefer passing --apple-id like other "asc web" commands.



Examples:
  asc web auth capabilities --apple-id "user@example.com"
  asc web auth capabilities --apple-id "user@example.com" --output json
  asc web auth capabilities --apple-id "user@example.com" --key-id "39MX87M9Y4" --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}

			resolvedKeyID := strings.TrimSpace(*keyID)
			resolvedFrom := "flag"
			profile := ""
			if resolvedKeyID == "" {
				resolved, err := resolveWebAuthCredentialsFn("")
				if errors.Is(err, context.Canceled) {
					return err
				}
				if token, command := shared.BearerTokenEnv(); err != nil && (token != "" || command != "") {
					err = fmt.Errorf("web auth capabilities: unable to resolve current API key ID from the bearer token; provide --key-id: %w", err)
					if errors.Is(err, shared.ErrBearerTokenWithoutKeyID) {
						return d.UsageErr(err)
					}
					return err
				}
				if err != nil {
					return d.UsageErr(fmt.Errorf("unable to resolve current API key ID; run 'asc auth login' or provide --key-id (%w)", err))
				}
				resolvedKeyID = strings.TrimSpace(resolved.KeyID)
				profile = strings.TrimSpace(resolved.Profile)
				resolvedFrom = "auth"
			}
			if resolvedKeyID == "" {
				return d.UsageError("unable to resolve current API key ID; run 'asc auth login' or provide --key-id")
			}

			session, requestCtx, cancel, err := resolveWebSessionForCommandWith(ctx, d, authFlags)
			defer cancel()
			if err != nil {
				return wrapWebAuthCapabilitiesSessionError(err)
			}

			client := newWebAuthClientFn(session)
			var lookup *webcore.APIKeyRoleLookup
			err = withWebSpinnerWith(d, "Loading exact API key roles", func() error {
				var innerErr error
				lookup, innerErr = lookupWebAuthKeyFn(requestCtx, client, resolvedKeyID)
				return innerErr
			})
			if err != nil {
				return wrapWebAuthCapabilitiesError(resolvedKeyID, err)
			}

			ref, err := resolveWebAuthRefFn(lookup.Kind, lookup.Roles)
			if err != nil {
				return fmt.Errorf("web auth capabilities failed: unable to load bundled role reference: %w", err)
			}

			result := webAuthCapabilitiesResult{
				KeyID:                 lookup.KeyID,
				Name:                  lookup.Name,
				Kind:                  lookup.Kind,
				Roles:                 append([]string(nil), lookup.Roles...),
				RoleSource:            lookup.RoleSource,
				Active:                lookup.Active,
				KeyType:               lookup.KeyType,
				LastUsed:              lookup.LastUsed,
				Lookup:                lookup.Lookup,
				ResolvedFrom:          resolvedFrom,
				Profile:               profile,
				GeneratedBy:           convertKeyActor(lookup.GeneratedBy),
				RevokedBy:             convertKeyActor(lookup.RevokedBy),
				RoleDetails:           convertWebAuthRoleDetails(ref.RoleDetails),
				Capabilities:          convertWebAuthCapabilities(ref.Capabilities),
				DocumentedAccess:      convertWebAuthDocumentedAccess(ref.DocumentedAccess),
				Sources:               convertWebAuthSources(ref.Sources),
				Scope:                 convertWebAuthScope(ref.Scope),
				KeyNotes:              convertWebAuthKeyNotes(ref.KeyNotes),
				UnknownRoles:          append([]string(nil), ref.UnknownRoles...),
				Limitations:           append([]string(nil), ref.Limitations...),
				ReferencePurpose:      ref.Purpose,
				ReferenceLastVerified: ref.LastVerified,
			}

			return d.PrintOutputWithRenderers(
				result,
				*output.Output,
				*output.Pretty,
				func() error { return renderWebAuthCapabilitiesTable(d, result) },
				func() error { return renderWebAuthCapabilitiesMarkdown(d, result) },
			)
		},
	}
}

func convertKeyActor(actor *webcore.KeyActor) *webcoreKeyActorResult {
	if actor == nil {
		return nil
	}
	return &webcoreKeyActorResult{
		ID:   actor.ID,
		Name: actor.Name,
	}
}

func wrapWebAuthCapabilitiesError(keyID string, err error) error {
	if errors.Is(err, webcore.ErrAPIKeyNotFound) {
		return webAuthCapabilitiesError(
			fmt.Sprintf("web auth capabilities failed: key %q not found in App Store Connect web key lists", keyID),
			err,
		)
	}
	if errors.Is(err, webcore.ErrAPIKeyNotVisible) {
		return webAuthCapabilitiesError(
			fmt.Sprintf("web auth capabilities failed: key %q is not visible in the accessible App Store Connect web key lists (team key list may be unavailable to this account)", keyID),
			err,
		)
	}
	if errors.Is(err, webcore.ErrAPIKeyRolesUnresolved) {
		return webAuthCapabilitiesError(
			fmt.Sprintf("web auth capabilities failed: exact roles could not be resolved for key %q", keyID),
			err,
		)
	}
	var apiErr *webcore.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case 401:
			return webAuthCapabilitiesError("web auth capabilities failed: web session expired ("+webSignInAdvice()+")", err)
		case 403:
			return webAuthCapabilitiesError("web auth capabilities failed: capability discovery is not permitted for this account or provider; verify the selected provider and account role", err)
		}
		return webAuthCapabilitiesError(
			fmt.Sprintf("web auth capabilities failed: capability discovery is unavailable; retry or %s: %s", webSignInAdvice(), apiErr.Error()),
			err,
		)
	}
	return webAuthCapabilitiesError("web auth capabilities failed: capability discovery is unavailable; retry or "+webSignInAdvice(), err)
}

func wrapWebAuthCapabilitiesSessionError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, webcore.ErrCachedSessionExpired) {
		return webAuthCapabilitiesError("web auth capabilities failed: cached web session expired; "+webSignInAdvice()+" and retry", err)
	}
	if errors.Is(err, shared.ErrMissingWebSession) || errors.Is(err, errNoCachedWebSession) || errors.Is(err, flag.ErrHelp) {
		// The session resolver already explains these: a missing session carries
		// its own sign-in hint and usage exit code, and the usage errors
		// for an ambiguous cache have written their --apple-id guidance. Preserve
		// them unchanged so the root renderer prints that guidance once and the
		// command keeps the resolver's exit code.
		return err
	}
	var apiErr *webcore.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Status {
		case 401:
			return webAuthCapabilitiesError("web auth capabilities failed: web session expired ("+webSignInAdvice()+")", err)
		case 403:
			return webAuthCapabilitiesError("web auth capabilities failed: capability discovery is not permitted for this account or provider; verify the selected provider and account role", err)
		}
	}
	return webAuthCapabilitiesError("web auth capabilities failed: unable to establish a web session; "+webSignInAdvice()+" and retry", err)
}

func webAuthCapabilitiesError(message string, cause error) error {
	// A broker's refusal carries its own code and next step, which the summary
	// message would hide.
	if _, refused := errors.AsType[*webcore.BrokerError](cause); refused {
		return fmt.Errorf("web auth capabilities failed: %w", cause)
	}
	return shared.NewErrorWithCause(errors.New(message), cause)
}

func renderWebAuthCapabilitiesTable(d *shared.Deps, result webAuthCapabilitiesResult) error {
	asc.RenderTableTo(d.IO.Out, webAuthCapabilitiesHeaders(), webAuthCapabilitiesRows(result))
	return nil
}

func renderWebAuthCapabilitiesMarkdown(d *shared.Deps, result webAuthCapabilitiesResult) error {
	asc.RenderMarkdownTo(d.IO.Out, webAuthCapabilitiesHeaders(), webAuthCapabilitiesRows(result))
	return nil
}

func webAuthCapabilitiesHeaders() []string {
	return []string{"KEY ID", "KIND", "ACTIVE", "ROLES", "CAPABILITIES", "NAME", "LOOKUP", "RESOLVED FROM", "PROFILE"}
}

func webAuthCapabilitiesRows(result webAuthCapabilitiesResult) [][]string {
	return [][]string{{
		result.KeyID,
		result.Kind,
		fmt.Sprintf("%t", result.Active),
		strings.Join(webAuthCapabilityRoleLabels(result), ", "),
		strings.Join(webAuthCapabilityLabels(result), ", "),
		result.Name,
		result.Lookup,
		result.ResolvedFrom,
		result.Profile,
	}}
}

func webAuthCapabilityRoleLabels(result webAuthCapabilitiesResult) []string {
	if len(result.RoleDetails) == 0 {
		return append([]string(nil), result.Roles...)
	}
	labels := make([]string, 0, len(result.RoleDetails)+len(result.UnknownRoles))
	for _, role := range result.RoleDetails {
		label := strings.TrimSpace(role.Label)
		if label == "" {
			label = role.Code
		}
		labels = append(labels, label)
	}
	return append(labels, result.UnknownRoles...)
}

func webAuthCapabilityLabels(result webAuthCapabilitiesResult) []string {
	if len(result.Capabilities) == 0 {
		return nil
	}
	labels := make([]string, 0, len(result.Capabilities))
	for _, capability := range result.Capabilities {
		label := strings.TrimSpace(capability.Label)
		if label == "" {
			label = capability.ID
		}
		labels = append(labels, label)
	}
	return labels
}

func convertWebAuthRoleDetails(src []webref.Role) []webAuthRoleDetailResult {
	if len(src) == 0 {
		return nil
	}
	dst := make([]webAuthRoleDetailResult, 0, len(src))
	for _, role := range src {
		dst = append(dst, webAuthRoleDetailResult{
			Code:                  role.Code,
			Label:                 role.Label,
			UIAliases:             append([]string(nil), role.UIAliases...),
			TeamKeySelectable:     role.TeamKeySelectable,
			IndividualKeyEligible: role.IndividualKeyEligible,
			Summary:               role.Summary,
			Capabilities:          append([]string(nil), role.Capabilities...),
			Notes:                 append([]string(nil), role.Notes...),
			ExampleTasks:          append([]string(nil), role.ExampleTasks...),
			NotableActions:        append([]string(nil), role.NotableActions...),
		})
	}
	return dst
}

func convertWebAuthCapabilities(src []webref.CapabilityGroup) []webAuthCapabilityResult {
	if len(src) == 0 {
		return []webAuthCapabilityResult{}
	}
	dst := make([]webAuthCapabilityResult, 0, len(src))
	for _, capability := range src {
		dst = append(dst, webAuthCapabilityResult{
			ID:      capability.ID,
			Label:   capability.Label,
			Summary: capability.Summary,
		})
	}
	return dst
}

func convertWebAuthDocumentedAccess(src []webref.DocumentedAccess) []webAuthDocumentedAccessResult {
	if len(src) == 0 {
		return nil
	}
	dst := make([]webAuthDocumentedAccessResult, 0, len(src))
	for _, item := range src {
		dst = append(dst, webAuthDocumentedAccessResult{
			ID:         item.ID,
			Label:      item.Label,
			Summary:    item.Summary,
			Roles:      append([]string(nil), item.Roles...),
			RoleLabels: append([]string(nil), item.RoleLabels...),
		})
	}
	return dst
}

func convertWebAuthSources(src []webref.Source) []webAuthSourceResult {
	if len(src) == 0 {
		return nil
	}
	dst := make([]webAuthSourceResult, 0, len(src))
	for _, item := range src {
		dst = append(dst, webAuthSourceResult{
			Title: item.Title,
			URL:   item.URL,
		})
	}
	return dst
}

func convertWebAuthScope(src *webref.Scope) *webAuthScopeResult {
	if src == nil {
		return nil
	}
	return &webAuthScopeResult{
		AppliesToAllApps: src.AppliesToAllApps,
		Summary:          src.Summary,
	}
}

func convertWebAuthKeyNotes(src *webref.KeyNotes) *webAuthKeyNotesResult {
	if src == nil {
		return nil
	}
	var editable *bool
	if src.EditableAfterCreation != nil {
		value := *src.EditableAfterCreation
		editable = &value
	}
	var one *bool
	if src.OneActiveKeyPerUser != nil {
		value := *src.OneActiveKeyPerUser
		one = &value
	}
	return &webAuthKeyNotesResult{
		Kind:                        src.Kind,
		RequiredCreatorRoles:        append([]string(nil), src.RequiredCreatorRoles...),
		SelectableRoles:             append([]string(nil), src.SelectableRoles...),
		EditableAfterCreation:       editable,
		EligibleUserRoles:           append([]string(nil), src.EligibleUserRoles...),
		OneActiveKeyPerUser:         one,
		DefaultGenerationPermission: src.DefaultGenerationPermission,
		ManageableBy:                append([]string(nil), src.ManageableBy...),
	}
}
