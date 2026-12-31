package builds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const buildScopeMismatchJSONHint shared.JSONHint = "The build passed with --build-id does not belong to the selected app, version, or platform. List the builds of the version with asc builds list --app APP_ID --version VERSION --platform PLATFORM and pass one of those, or select the version that matches the build."

type buildScopeMismatchError struct{ error }

func (e buildScopeMismatchError) Unwrap() error { return e.error }

type buildScopeRelationships struct {
	App               asc.Relationship `json:"app"`
	PreReleaseVersion asc.Relationship `json:"preReleaseVersion"`
}

// ExplainBuildIDScopeMismatch marks a scope mismatch as an invalid --build-id
// and returns any other error unchanged.
func ExplainBuildIDScopeMismatch(err error) error {
	if _, mismatch := errors.AsType[buildScopeMismatchError](err); !mismatch {
		return err
	}
	return shared.WithDiagnostic(shared.WithJSONRecoveryHint(shared.NewValidationError(err), buildScopeMismatchJSONHint), shared.DiagnosticInvalidInput, "--build-id")
}

// otherVersionRecovery says what to do with a build that was uploaded as
// uploaded when the App Store version is version.
func otherVersionRecovery(version, uploaded string) string {
	return fmt.Sprintf("choose a build of version %s, or, if that App Store version is still editable and the build is the one you mean, rename the version: %s versions update --version-id VERSION_ID --version %q",
		version, shared.NextCommandPrefix(), uploaded)
}

// CheckVersionBuild reads buildID and proves that it is a VALID App Store
// build of scope's app, version and platform.
func CheckVersionBuild(ctx context.Context, client *asc.Client, buildID string, scope VersionBuildScope) error {
	resp, err := client.GetBuild(ctx, buildID, asc.WithBuildInclude([]string{"app", "preReleaseVersion"}))
	return CheckVersionBuildResponse(resp, err, buildID, scope)
}

// CheckVersionBuildResponse is CheckVersionBuild for a build read, with its app
// and preReleaseVersion included, that already finished.
func CheckVersionBuildResponse(resp *asc.BuildResponse, err error, buildID string, scope VersionBuildScope) error {
	if err != nil {
		return fmt.Errorf("failed to verify build %q app and marketing train: %w", buildID, err)
	}
	if resp == nil {
		return fmt.Errorf("empty build proof for %q", buildID)
	}
	if resp.Data.Type != asc.ResourceTypeBuilds {
		return fmt.Errorf("build proof returned resource type %q, not %q", resp.Data.Type, asc.ResourceTypeBuilds)
	}
	if strings.TrimSpace(resp.Data.ID) != strings.TrimSpace(buildID) {
		return fmt.Errorf("build proof returned ID %q, not %q", resp.Data.ID, buildID)
	}
	if err := RequireValidBuild(&asc.BuildResponse{Data: resp.Data}); err != nil {
		return err
	}

	var relationships buildScopeRelationships
	if len(resp.Data.Relationships) == 0 {
		return fmt.Errorf("build %q has no app and marketing train relationships", buildID)
	}
	if err := json.Unmarshal(resp.Data.Relationships, &relationships); err != nil {
		return fmt.Errorf("failed to parse build %q scope relationships: %w", buildID, err)
	}
	if appID := strings.TrimSpace(relationships.App.Data.ID); relationships.App.Data.Type != asc.ResourceTypeApps || appID != strings.TrimSpace(scope.AppID) {
		err := fmt.Errorf("build %q belongs to app %q, not %q", buildID, relationships.App.Data.ID, scope.AppID)
		if relationships.App.Data.Type != asc.ResourceTypeApps || appID == "" {
			return err
		}
		return buildScopeMismatchError{err}
	}
	if relationships.PreReleaseVersion.Data.Type != asc.ResourceTypePreReleaseVersions || strings.TrimSpace(relationships.PreReleaseVersion.Data.ID) == "" {
		return fmt.Errorf("build %q has no valid marketing train relationship", buildID)
	}

	var included []asc.Resource[asc.PrereleaseVersionAttributes]
	if len(resp.Included) == 0 || json.Unmarshal(resp.Included, &included) != nil {
		return fmt.Errorf("build %q did not return its marketing train proof", buildID)
	}
	trainID := strings.TrimSpace(relationships.PreReleaseVersion.Data.ID)
	for _, resource := range included {
		if resource.Type != asc.ResourceTypePreReleaseVersions || strings.TrimSpace(resource.ID) != trainID {
			continue
		}
		if !shared.IsEquivalentAppStoreVersion(scope.Version, resource.Attributes.Version) {
			uploadedVersion := strings.TrimSpace(resource.Attributes.Version)
			if uploadedVersion == "" {
				return fmt.Errorf("build %q belongs to marketing train %q, not version %q", buildID, trainID, scope.Version)
			}
			return buildScopeMismatchError{fmt.Errorf("build %s (%s) was uploaded as version %q, not %q; %s",
				strings.TrimSpace(resp.Data.Attributes.Version), buildID, uploadedVersion, scope.Version, otherVersionRecovery(scope.Version, uploadedVersion))}
		}
		platform, err := shared.NormalizeAppStoreVersionPlatform(string(resource.Attributes.Platform))
		if err != nil {
			return fmt.Errorf("marketing train %q has invalid platform: %w", trainID, err)
		}
		if !strings.EqualFold(platform, strings.TrimSpace(scope.Platform)) {
			return buildScopeMismatchError{fmt.Errorf("build %q belongs to platform %q, not %q", buildID, platform, scope.Platform)}
		}
		if buildNumber := strings.TrimSpace(scope.BuildNumber); buildNumber != "" && strings.TrimSpace(resp.Data.Attributes.Version) != buildNumber {
			return fmt.Errorf("build %q reports build number %q, not %q", buildID, resp.Data.Attributes.Version, buildNumber)
		}
		return nil
	}
	return fmt.Errorf("build %q did not include marketing train %q", buildID, trainID)
}
