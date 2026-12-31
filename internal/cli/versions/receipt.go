package versions

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// readAttachedBuild returns the version and build number of an attached build.
// The attach is already done, so a failed read leaves them empty.
func readAttachedBuild(ctx context.Context, client *asc.Client, buildID string) (version, number string) {
	resp, err := client.GetBuild(ctx, buildID, asc.WithBuildInclude([]string{"preReleaseVersion"}))
	if err != nil {
		return "", ""
	}
	return attachedBuildNames(resp)
}

func attachedBuildNames(resp *asc.BuildResponse) (version, number string) {
	if resp == nil {
		return "", ""
	}
	var included []asc.Resource[asc.PrereleaseVersionAttributes]
	if json.Unmarshal(resp.Included, &included) == nil {
		for _, item := range included {
			if item.Type == asc.ResourceTypePreReleaseVersions {
				version = item.Attributes.Version
			}
		}
	}
	return version, resp.Data.Attributes.Version
}

// warnVersionSettingsDiffer reports settings that App Store Connect accepted
// but answered with another value. Settings missing from the answer are skipped.
func warnVersionSettingsDiffer(w io.Writer, versionID string, asked asc.AppStoreVersionUpdateAttributes, got asc.AppStoreVersionAttributes) {
	var differences []string
	compare := func(name string, want *string, have string) {
		if want == nil || strings.TrimSpace(*want) == "" || have == "" || sameVersionSetting(*want, have) {
			return
		}
		differences = append(differences, fmt.Sprintf("%s %q instead of the requested %q", name, have, *want))
	}
	compare("copyright", asked.Copyright, got.Copyright)
	compare("releaseType", asked.ReleaseType, got.ReleaseType)
	compare("reviewType", asked.ReviewType, got.ReviewType)
	compare("earliestReleaseDate", asked.EarliestReleaseDate, got.EarliestReleaseDate)
	if len(differences) == 0 {
		return
	}
	fmt.Fprintf(w, "Warning: App Store Connect returned %s; check the version with: asc versions view --version-id %q --output json\n", strings.Join(differences, ", "), versionID)
}

func sameVersionSetting(want, have string) bool {
	if strings.TrimSpace(want) == strings.TrimSpace(have) {
		return true
	}
	wantTime, wantErr := time.Parse(time.RFC3339, want)
	haveTime, haveErr := time.Parse(time.RFC3339, have)
	return wantErr == nil && haveErr == nil && wantTime.Equal(haveTime)
}
