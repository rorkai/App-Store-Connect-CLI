package cmdtest

import (
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestVersionsNextBumpsHighestPlatformVersionAcrossPages(t *testing.T) {
	setupAuth(t)
	reg := asctest.NewRegistry(t)
	reg.Install()
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "filter[platform]=IOS", "limit=200"), asctest.JSON(http.StatusOK, `{"data":[
		{"type":"appStoreVersions","id":"ver-old","attributes":{"platform":"IOS","versionString":"1.9","appVersionState":"REPLACED_WITH_NEW_VERSION"}}
	],"links":{"next":"https://api.appstoreconnect.apple.com/v1/apps/123456789/appStoreVersions?cursor=page2"}}`))
	reg.Register(asctest.GET("/v1/apps/123456789/appStoreVersions", "cursor=page2"), asctest.JSON(http.StatusOK, `{"data":[
		{"type":"appStoreVersions","id":"ver-live","attributes":{"platform":"IOS","versionString":"1.10","appVersionState":"READY_FOR_DISTRIBUTION"}}
	],"links":{}}`))

	stdout, _, err := runCommand(t, []string{"versions", "next", "--app", "123456789", "--platform", "ios", "--bump", "minor", "--output", "json"})
	if err != nil {
		t.Fatalf("run error: %v", err)
	}
	var result asc.AppStoreVersionNextResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("unmarshal output: %v (%q)", err, stdout)
	}
	if result.CurrentHighest == nil || *result.CurrentHighest != "1.10" || result.NextVersion != "1.11" || result.Existing || result.Platform != "IOS" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestVersionsNextRejectsUnknownBump(t *testing.T) {
	setupAuth(t)

	stdout, stderr, err := runCommand(t, []string{"versions", "next", "--app", "123456789", "--platform", "IOS", "--bump", "build"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected usage error, got %v", err)
	}
	if stdout != "" || !strings.Contains(stderr, `--bump must be one of major, minor, patch (got "build")`) {
		t.Fatalf("unexpected output: stdout=%q stderr=%q", stdout, stderr)
	}
}
