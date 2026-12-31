package xcode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

// TestXcodeExportNamesTheSigningProblem uses the output of xcodebuild
// -exportArchive for an archive without a matching profile, certificate, or
// method. The cause was only somewhere in the log, with no next command.
func TestXcodeExportNamesTheSigningProblem(t *testing.T) {
	const started = "2027-01-01 04:02:25.308 xcodebuild[36407:148908226] [MT] IDEDistribution: -[IDEDistributionLogging _createLoggingBundleAtPath:]: Created bundle at path \"/tmp/T.xcdistributionlogs\".\n"
	for _, test := range []struct {
		name, output string
		truncated    string
		want         []string
	}{
		{
			name: "no profile for the bundle ID",
			output: started + `error: exportArchive No profiles for 'com.example.asctest' were found
  Xcode couldn't find any iOS App Store provisioning profiles matching 'com.example.asctest'. Automatic signing is disabled and unable to generate a profile. To enable automatic signing, pass -allowProvisioningUpdates to xcodebuild.`,
			want: []string{"No profiles for 'com.example.asctest' were found.", "asc signing fetch --bundle-id com.example.asctest "},
		},
		{
			name:      "named profile is not installed, at the start of a truncated log",
			truncated: " (output truncated to 65536 bytes; preserving recognized errors and final output)",
			output: `error: exportArchive No "iOS App Store" profiles for team 'ABCDE12345' matching 'Missing Profile' are installed.
  Install a profile (by dragging and dropping it onto Xcode's dock item) or specify a different profile in your Export Options property list.`,
			want: []string{"matching 'Missing Profile' are installed. ", "asc profiles list --name PROFILE_NAME"},
		},
		{
			name: "no certificate",
			output: started + `error: exportArchive No signing certificate "iOS Distribution" found
  No "iOS Distribution" signing certificate matching team ID "ABCDE12345" with a private key was found.`,
			want: []string{`No signing certificate "iOS Distribution" found.`, "asc certificates list"},
		},
		{
			name:   "unknown method",
			output: started + `error: exportArchive exportOptionsPlist error for key "method" expected one {app-store-connect, release-testing, enterprise, debugging, validation} but found nonsense`,
			want:   []string{`key "method" expected one {app-store-connect`, "asc xcode export-options generate"},
		},
		{name: "other failure", output: started + "error: exportArchive Copy failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			defer overrideXcodeCommandTestHooks(t)()
			runExport = func(context.Context, localxcode.ExportOptions) (*localxcode.ExportResult, error) {
				return nil, fmt.Errorf("xcodebuild export failed%s: %s\n\n** EXPORT FAILED **%w", test.truncated, test.output, &localxcode.CommandFailureError{})
			}
			cmd := newXcodeExportCommand(newXcodeTestDeps(nil))
			cmd.FlagSet.SetOutput(io.Discard)
			if err := cmd.FlagSet.Parse([]string{"--archive-path", "Demo.xcarchive", "--export-options", "ExportOptions.plist", "--ipa-path", "Demo.ipa"}); err != nil {
				t.Fatal(err)
			}
			err := cmd.Exec(context.Background(), nil)
			if !shared.IsValidationError(err) {
				t.Fatalf("error = %v, want a validation failure", err)
			}
			hinted, ok := errors.AsType[*shared.HintedError](err)
			if ok != (test.want != nil) {
				t.Fatalf("hint present = %t for %v", ok, err)
			}
			for _, want := range test.want {
				if !strings.Contains(hinted.Hint, want) {
					t.Errorf("hint = %q, want %q", hinted.Hint, want)
				}
			}
		})
	}
}
