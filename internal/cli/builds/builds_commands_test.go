package builds

import (
	"encoding/json"
	"errors"
	"flag"
	"reflect"
	"strings"
	"testing"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestBuildsListQueryFlagsAreRegistered(t *testing.T) {
	d, _ := newBuildsTestDeps(nil)
	for _, test := range []struct {
		name string
		cmd  *ffcli.Command
		flag string
	}{
		{name: "list beta review state", cmd: newBuildsListCommand(d), flag: "beta-review-state"},
		{name: "list include", cmd: newBuildsListCommand(d), flag: "include"},
		{name: "count beta review state", cmd: newBuildsCountCommand(d), flag: "beta-review-state"},
	} {
		t.Run(test.name, func(t *testing.T) {
			queryFlag := test.cmd.FlagSet.Lookup(test.flag)
			if queryFlag == nil {
				t.Fatalf("%s flag is not registered", test.flag)
			}
		})
	}
}

func TestBuildsUploadCommandHasExplicitSensitiveOutputOptIn(t *testing.T) {
	d, _ := newBuildsTestDeps(nil)
	cmd := newBuildsUploadCommand(d)
	flag := cmd.FlagSet.Lookup("include-sensitive")
	if flag == nil {
		t.Fatal("expected --include-sensitive to be registered")
	}
	if !strings.Contains(flag.Usage, "secret") {
		t.Fatalf("expected sensitive-output warning in flag usage, got %q", flag.Usage)
	}
}

func TestNormalizeBuildProcessingStateFilter(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    []string
		wantErr bool
	}{
		{
			name:  "empty",
			input: "",
			want:  nil,
		},
		{
			name:  "single state",
			input: "processing",
			want:  []string{asc.BuildProcessingStateProcessing},
		},
		{
			name:  "all expands",
			input: "all",
			want: []string{
				asc.BuildProcessingStateProcessing,
				asc.BuildProcessingStateFailed,
				asc.BuildProcessingStateInvalid,
				asc.BuildProcessingStateValid,
			},
		},
		{
			name:    "all combined invalid",
			input:   "all,valid",
			wantErr: true,
		},
		{
			name:    "unknown invalid",
			input:   "foo",
			wantErr: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d, _ := newBuildsTestDeps(nil)
			got, err := normalizeBuildProcessingStateFilter(d, test.input)
			if test.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !errors.Is(err, flag.ErrHelp) {
					t.Fatalf("expected flag.ErrHelp usage error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeBuildProcessingStateFilter() error: %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("normalizeBuildProcessingStateFilter() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestBuildsUpdateCommand_Shape(t *testing.T) {
	d, _ := newBuildsTestDeps(nil)
	cmd := newBuildsUpdateCommand(d)
	if cmd.Name != "update" {
		t.Fatalf("unexpected command name: %q", cmd.Name)
	}

	buildIDFlag := cmd.FlagSet.Lookup("build-id")
	if buildIDFlag == nil {
		t.Fatal("expected --build-id flag to be defined")
	}

	appFlag := cmd.FlagSet.Lookup("app")
	if appFlag == nil {
		t.Fatal("expected --app flag to be defined")
	}

	latestFlag := cmd.FlagSet.Lookup("latest")
	if latestFlag == nil {
		t.Fatal("expected --latest flag to be defined")
	}

	buildNumberFlag := cmd.FlagSet.Lookup("build-number")
	if buildNumberFlag == nil {
		t.Fatal("expected --build-number flag to be defined")
	}

	encFlag := cmd.FlagSet.Lookup("uses-non-exempt-encryption")
	if encFlag == nil {
		t.Fatal("expected --uses-non-exempt-encryption flag to be defined")
	}
}

func TestBuildSelectorCommandsExposeExcludeExpiredFlags(t *testing.T) {
	tests := []struct {
		name string
		cmd  func(*shared.Deps) *ffcli.Command
	}{
		{name: "add-groups", cmd: newBuildsAddGroupsCommand},
		{name: "dsyms", cmd: newBuildsDsymsCommand},
		{name: "update", cmd: newBuildsUpdateCommand},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			d, _ := newBuildsTestDeps(nil)
			flags := test.cmd(d).FlagSet
			if flags.Lookup("exclude-expired") == nil {
				t.Fatal("expected --exclude-expired flag to be defined")
			}
			if flags.Lookup("not-expired") == nil {
				t.Fatal("expected --not-expired flag to be defined")
			}
		})
	}
}

func TestBuildsUpdateCommand_ShortUsageShowsRequiredFlag(t *testing.T) {
	d, _ := newBuildsTestDeps(nil)
	cmd := newBuildsUpdateCommand(d)
	want := "asc builds update (--build-id BUILD_ID | --app APP --latest | --app APP --build-number BUILD_NUMBER --platform PLATFORM [--version VERSION]) --uses-non-exempt-encryption [true|false] [flags]"
	if cmd.ShortUsage != want {
		t.Fatalf("expected ShortUsage %q, got %q", want, cmd.ShortUsage)
	}
}

func TestBuildUpdateAttributes_JSONMarshal(t *testing.T) {
	v := false
	attrs := asc.BuildUpdateAttributes{
		UsesNonExemptEncryption: &v,
	}
	data, err := json.Marshal(attrs)
	if err != nil {
		t.Fatalf("json.Marshal error: %v", err)
	}
	got := string(data)
	if !strings.Contains(got, `"usesNonExemptEncryption":false`) {
		t.Fatalf("expected usesNonExemptEncryption in JSON, got %q", got)
	}

	// Nil fields should be omitted
	empty := asc.BuildUpdateAttributes{}
	data, err = json.Marshal(empty)
	if err != nil {
		t.Fatalf("json.Marshal error: %v", err)
	}
	if string(data) != "{}" {
		t.Fatalf("expected empty JSON object, got %q", string(data))
	}
}
