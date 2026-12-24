package metadata

import (
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestMetadataPullCommand_AppInfoFlagDefault(t *testing.T) {
	cmd := newMetadataPullCommand(metadataTestDeps())
	f := cmd.FlagSet.Lookup("app-info")
	if f == nil {
		t.Fatal("expected --app-info flag to be defined")
		return
	}
	if f.DefValue != "" {
		t.Fatalf("expected --app-info default to be empty, got %q", f.DefValue)
	}
}

func TestBuildMetadataAppInfoExample(t *testing.T) {
	tests := []struct {
		name     string
		command  string
		appID    string
		version  string
		platform string
		dir      string
		want     string
	}{
		{
			name:    "pull basic",
			command: "pull",
			appID:   "123",
			version: "1.0",
			dir:     "./metadata",
			want:    `asc metadata pull --app "123" --version "1.0" --dir ./metadata --app-info "info-1"`,
		},
		{
			name:    "push basic",
			command: "push",
			appID:   "123",
			version: "1.0",
			dir:     "./metadata",
			want:    `asc metadata push --app "123" --version "1.0" --dir ./metadata --app-info "info-1"`,
		},
		{
			name:     "with platform",
			command:  "pull",
			appID:    "123",
			version:  "1.0",
			platform: "IOS",
			dir:      "./metadata",
			want:     `asc metadata pull --app "123" --version "1.0" --platform IOS --dir ./metadata --app-info "info-1"`,
		},
		{
			name:    "dir a shell would expand",
			command: "pull",
			appID:   "123",
			version: "1.0",
			dir:     "./$app",
			want:    `asc metadata pull --app "123" --version "1.0" --dir ` + shared.ShellQuoteFlagValueOr("./$app", "METADATA_DIR") + ` --app-info "info-1"`,
		},
		{
			name:    "empty dir uses default",
			command: "pull",
			appID:   "123",
			version: "1.0",
			dir:     "",
			want:    `asc metadata pull --app "123" --version "1.0" --dir ./metadata --app-info "info-1"`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := buildMetadataAppInfoExample(tc.command, tc.appID, tc.version, tc.platform, tc.dir, "info-1")
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
