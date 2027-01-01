package cmdtest

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
)

func TestLocalizationsDelete(t *testing.T) {
	const (
		versionList         = `{"data":[{"type":"appStoreVersionLocalizations","id":"loc-0","attributes":{"locale":"en-US"}},{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"ja"}}],"links":{}}`
		versionListPath     = "/v1/appStoreVersions/ver-1/appStoreVersionLocalizations?limit=200"
		versionAppPath      = "/v1/appStoreVersions/ver-1?include=app&fields[appStoreVersions]=app&fields[apps]=primaryLocale"
		versionLocalization = `{"data":{"type":"appStoreVersionLocalizations","id":"loc-1","attributes":{"locale":"ja"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"ver-1"}}}}}`
		appInfoLocalization = `{"data":{"type":"appInfoLocalizations","id":"loc-1","attributes":{"locale":"ja"},"relationships":{"appInfo":{"data":{"type":"appInfos","id":"info-1"}}}}}`
		versionByIDPath     = "/v1/appStoreVersionLocalizations/loc-1?include=appStoreVersion&fields[appStoreVersionLocalizations]=locale,appStoreVersion"
		infoAppPath         = "/v1/appInfos/info-1?include=app&fields[appInfos]=app&fields[apps]=primaryLocale"
	)
	parent := func(resourceType, id, appID, primaryLocale string) string {
		return `{"data":{"type":"` + resourceType + `","id":"` + id + `","relationships":{"app":{"data":{"type":"apps","id":"` + appID + `"}}}},"included":[{"type":"apps","id":"` + appID + `","attributes":{"primaryLocale":"` + primaryLocale + `"}}]}`
	}
	tests := []struct {
		name       string
		args       []string
		responses  [][2]string
		wantCode   int
		wantStdout string
		wantStderr string
		wantDelete string
	}{
		{
			name:       "version and locale",
			args:       []string{"--version", "ver-1", "--locale", "ja", "--confirm"},
			responses:  [][2]string{{versionListPath, versionList}, {versionAppPath, parent("appStoreVersions", "ver-1", "123456789", "en-US")}},
			wantStdout: `{"id":"loc-1","type":"version","locale":"ja","versionId":"ver-1","deleted":true}` + "\n",
			wantDelete: "/v1/appStoreVersionLocalizations/loc-1",
		},
		{
			name: "app info and locale",
			args: []string{"--app", "123456789", "--app-info", "info-1", "--locale", "ja", "--confirm"},
			responses: [][2]string{
				{"/v1/appInfos/info-1?include=app", parent("appInfos", "info-1", "123456789", "en-US")},
				{"/v1/appInfos/info-1/appInfoLocalizations?limit=200", `{"data":[{"type":"appInfoLocalizations","id":"loc-1","attributes":{"locale":"ja"}}],"links":{}}`},
				{infoAppPath, parent("appInfos", "info-1", "123456789", "en-US")},
			},
			wantStdout: `{"id":"loc-1","type":"app-info","locale":"ja","appInfoId":"info-1","deleted":true}` + "\n",
			wantDelete: "/v1/appInfoLocalizations/loc-1",
		},
		{
			name: "dry run by app-info ID",
			args: []string{"--type", "app-info", "--id", "loc-1", "--dry-run"},
			responses: [][2]string{
				{"/v1/appInfoLocalizations/loc-1?include=appInfo&fields[appInfoLocalizations]=locale,appInfo", appInfoLocalization},
				{infoAppPath, parent("appInfos", "info-1", "123456789", "en-US")},
			},
			wantStdout: `{"id":"loc-1","type":"app-info","locale":"ja","appInfoId":"info-1","dryRun":true,"deleted":false}` + "\n",
		},
		{
			name:       "primary language",
			args:       []string{"--id", "loc-1", "--confirm"},
			responses:  [][2]string{{versionByIDPath, versionLocalization}, {versionAppPath, parent("appStoreVersions", "ver-1", "123456789", "ja")}},
			wantCode:   cmd.ExitError,
			wantStderr: `ja is the primary language of app "123456789"`,
		},
		{
			name:       "ID of another app",
			args:       []string{"--app", "123456789", "--id", "loc-1", "--confirm"},
			responses:  [][2]string{{versionByIDPath, versionLocalization}, {versionAppPath, parent("appStoreVersions", "ver-1", "999", "en-US")}},
			wantCode:   cmd.ExitError,
			wantStderr: `belongs to app "999"`,
		},
		{
			name:       "without confirm",
			args:       []string{"--id", "loc-1"},
			wantCode:   cmd.ExitUsage,
			wantStderr: "--confirm is required unless --dry-run is set",
		},
		{
			name:       "ID with a parent",
			args:       []string{"--id", "loc-1", "--version", "ver-1", "--confirm"},
			wantCode:   cmd.ExitUsage,
			wantStderr: "drop --version",
		},
		{
			name:       "second ID",
			args:       []string{"--id", "loc-0", "--id", "loc-1", "--confirm"},
			wantCode:   cmd.ExitUsage,
			wantStderr: "--id takes one localization ID, but it was given more than once",
		},
		{
			name:       "second version",
			args:       []string{"--version", "ver-0", "--version", "ver-1", "--locale", "ja", "--confirm"},
			wantCode:   cmd.ExitUsage,
			wantStderr: "--version takes one version, but it was given more than once",
		},
		{
			name:       "second locale",
			args:       []string{"--version", "ver-1", "--locale", "de-DE", "--locale", "ja", "--confirm"},
			wantCode:   cmd.ExitUsage,
			wantStderr: "--locale takes one locale, but it was given more than once",
		},
		{
			name:       "second type",
			args:       []string{"--app-info", "info-1", "--type", "version", "--type", "app-info", "--locale", "ja", "--confirm"},
			wantCode:   cmd.ExitUsage,
			wantStderr: "--type takes one localization type, but it was given more than once",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("ASC_APP_ID", "")
			reg := asctest.NewRegistry(t)
			for _, response := range test.responses {
				path, query, _ := strings.Cut(response[0], "?")
				reg.Register(asctest.GET(path, strings.Split(query, "&")...), asctest.JSON(http.StatusOK, response[1]))
			}
			if test.wantDelete != "" {
				reg.Register(asctest.DELETE(test.wantDelete), asctest.JSON(http.StatusNoContent, ""))
			}
			stdout, stderr, code := runWithDeps(t, stubClient(t, reg), slices.Concat([]string{"localizations", "delete"}, test.args, []string{"--output", "json"})...)
			if code != test.wantCode || stdout != test.wantStdout || !strings.Contains(stderr, test.wantStderr) {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
			}
		})
	}
}
