package cmdtest

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

// TestIfExistsFailNamesSkipRerun covers the create commands whose existence
// 409 under the default --if-exists fail gave no next step: the conflict keeps
// exit 5 and Apple's detail, and the hint names the resource and the exact
// rerun with --if-exists skip, which reads it back before accepting it.
func TestIfExistsFailNamesSkipRerun(t *testing.T) {
	tests := []struct {
		args     []string
		lookups  []conflictLookup
		request  asctest.Matcher
		body     string
		wantHint string
	}{
		{
			args:     []string{"bundle-ids", "capabilities", "add", "--bundle", "bundle-1", "--capability", "ICLOUD", "--output", "json"},
			lookups:  []conflictLookup{{asctest.GET("/v1/bundleIds/bundle-1"), bundleResource}},
			request:  asctest.POST("/v1/bundleIdCapabilities"),
			body:     capabilityExists409,
			wantHint: "Hint: If capability ICLOUD is already enabled on bundle ID bundle-1, rerun with --if-exists skip to read it back and exit 0 without changing it: asc bundle-ids capabilities add --bundle bundle-1 --capability ICLOUD --output json --if-exists skip",
		},
		{
			args:     []string{"review", "items", "add", "--submission", "sub-1", "--item-type", "appStoreVersions", "--item-id", "version-1"},
			request:  asctest.POST("/v1/reviewSubmissionItems"),
			body:     reviewItemExists409,
			wantHint: "Hint: If appStoreVersions version-1 is already on submission sub-1, rerun with --if-exists skip to read it back and exit 0 without changing it: asc review items add --item-id version-1 --item-type appStoreVersions --submission sub-1 --if-exists skip",
		},
		{
			args:     []string{"review", "items-add", "--submission", "sub-1", "--item-type", "appStoreVersions", "--item-id", "version-1"},
			request:  asctest.POST("/v1/reviewSubmissionItems"),
			body:     reviewItemExists409,
			wantHint: "Hint: If appStoreVersions version-1 is already on submission sub-1, rerun with --if-exists skip to read it back and exit 0 without changing it: asc review items-add --item-id version-1 --item-type appStoreVersions --submission sub-1 --if-exists skip",
		},
		{
			args:     []string{"localizations", "create", "--version", "version-1", "--locale", "ja", "--description", "It's new"},
			request:  asctest.POST("/v1/appStoreVersionLocalizations"),
			body:     localizationDuplicate409,
			wantHint: `Hint: If locale ja already exists on version version-1, rerun with --if-exists skip to read it back and exit 0 without changing it: asc localizations create --description 'It'\''s new' --locale ja --version version-1 --if-exists skip`,
		},
		{
			args:     []string{"--profile", "team b", "localizations", "create", "--version", "version-1", "--locale", "ja"},
			request:  asctest.POST("/v1/appStoreVersionLocalizations"),
			body:     localizationDuplicate409,
			wantHint: "Hint: If locale ja already exists on version version-1, rerun with --if-exists skip to read it back and exit 0 without changing it: asc --profile 'team b' localizations create --locale ja --version version-1 --if-exists skip",
		},
		{
			args:     availabilityCreateArgs(),
			lookups:  []conflictLookup{{asctest.GET("/v1/territories", "limit=200"), territoryCatalog}},
			request:  asctest.POST("/v2/appAvailabilities"),
			body:     availabilityExists409,
			wantHint: "Hint: If app app-1 already has availability, rerun with --if-exists skip to read it back and exit 0 without changing it: asc pricing availability create --app app-1 --available true --available-in-new-territories true --output json --territory 'USA,GBR' --if-exists skip",
		},
		{
			args:     []string{"subscriptions", "versions", "localizations", "create", "--version-id", "ver-1", "--locale", "en-US", "--name", "Pro Plus"},
			request:  asctest.POST("/v2/subscriptionLocalizations"),
			body:     subscriptionLocalizationDuplicate409,
			wantHint: "Hint: If locale en-US already exists on subscription version ver-1, rerun with --if-exists skip to read it back and exit 0 without changing it: asc subscriptions versions localizations create --locale en-US --name 'Pro Plus' --version-id ver-1 --if-exists skip",
		},
		{
			args:     []string{"asset-library", "placements", "create", "--version-localization-id", "loc", "--image-id", "image", "--placement-type", "PRODUCT_PAGE_HEADER_ASSET"},
			request:  placementCreateRequest("PRODUCT_PAGE_HEADER_ASSET"),
			body:     placementGroupFull409,
			wantHint: "Hint: If image image is already placed as PRODUCT_PAGE_HEADER_ASSET in DEFAULT_PROFILE on loc, rerun with --if-exists skip to read it back and exit 0 without changing it: asc asset-library placements create --image-id image --placement-type PRODUCT_PAGE_HEADER_ASSET --version-localization-id loc --if-exists skip",
		},
	}

	for _, test := range tests {
		t.Run(strings.Join(test.args[:3], " "), func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "nonexistent.json"))
			reg := asctest.NewRegistry(t)
			for _, lookup := range test.lookups {
				reg.Register(lookup.request, asctest.JSON(http.StatusOK, lookup.body))
			}
			reg.Register(test.request, asctest.JSON(http.StatusConflict, test.body))

			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), test.args...)

			if code != cmd.ExitConflict {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, cmd.ExitConflict, stderr)
			}
			if stdout != "" {
				t.Fatalf("stdout = %q, want empty", stdout)
			}
			if got := strings.Count(stderr, test.wantHint+"\n"); got != 1 {
				t.Fatalf("stderr has %d copies of %q, want 1:\n%s", got, test.wantHint, stderr)
			}
		})
	}
}
