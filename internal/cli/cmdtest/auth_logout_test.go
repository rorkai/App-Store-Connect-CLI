package cmdtest

import (
	"errors"
	"flag"
	"path/filepath"
	"strings"
	"testing"

	authsvc "github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	authcmd "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// cmdtest runs with ASC_BYPASS_KEYCHAIN=1, so every logout prints this note.
const authLogoutBypassNote = "Note: ASC_BYPASS_KEYCHAIN is set, so auth logout changes config files only and leaves keychain entries untouched.\n"

type authLogoutCalls struct {
	names   []string
	all     int
	options []authsvc.RemoveOptions
}

func stubAuthLogoutRemovers(t *testing.T) *authLogoutCalls {
	t.Helper()
	// The retained-global-config warning reads the global config, so keep it
	// away from the developer's home directory.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	calls := &authLogoutCalls{}
	restore := authcmd.SetLogoutCredentialRemovers(
		func(name string, opts authsvc.RemoveOptions) error {
			calls.names = append(calls.names, name)
			calls.options = append(calls.options, opts)
			return nil
		},
		func(opts authsvc.RemoveOptions) error {
			calls.all++
			calls.options = append(calls.options, opts)
			return nil
		},
	)
	t.Cleanup(restore)
	return calls
}

func TestAuthLogoutUsageErrorsRemoveNothing(t *testing.T) {
	const missingConfirm = "--confirm is required\n"
	const nameInWords = "pass that profile's name to --name to remove it, or use --all"
	wantExpandable := nameInWords
	if expandable, ok := shared.ShellQuote("$work"); ok {
		wantExpandable = "use --name " + expandable + " to"
	}
	escaped, ok := shared.ShellQuote("@@env:WORK")
	if !ok {
		t.Fatal("cannot quote @@env:WORK")
	}
	for _, tt := range []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "implicit all without confirm", args: []string{"auth", "logout"}, wantErr: missingConfirm},
		{name: "explicit all without confirm", args: []string{"auth", "logout", "--all"}, wantErr: missingConfirm},
		{name: "named without confirm", args: []string{"auth", "logout", "--name", "demo"}, wantErr: missingConfirm},
		{name: "blank name", args: []string{"auth", "logout", "--name", "   "}, wantErr: "--name cannot be blank"},
		{name: "empty name", args: []string{"auth", "logout", "--name", "", "--confirm"}, wantErr: "--name cannot be blank"},
		{name: "all turned off without a name", args: []string{"auth", "logout", "--all=false", "--confirm"}, wantErr: "--all=false needs --name"},
		{name: "profile selector instead of name", args: []string{"--profile", "work", "auth", "logout", "--confirm"}, wantErr: "use --name work to"},
		{name: "profile name a shell would expand", args: []string{"--profile", "$work", "auth", "logout", "--confirm"}, wantErr: wantExpandable},
		{name: "profile name no quoting makes safe", args: []string{"--profile", "work\u202e", "auth", "logout", "--confirm"}, wantErr: nameInWords},
		{name: "profile name that looks indirect", args: []string{"--profile", "@env:WORK", "auth", "logout", "--confirm"}, wantErr: "use --name " + escaped + " to"},
		{name: "explicit false confirm", args: []string{"auth", "logout", "--all", "--confirm=false"}, wantErr: "--confirm must be true when specified"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := stubAuthLogoutRemovers(t)

			stdout, stderr, err := runRootWithDeps(t, nil, tt.args...)
			if !errors.Is(err, flag.ErrHelp) {
				t.Fatalf("run error = %v, want flag.ErrHelp", err)
			}

			if stdout != "" {
				t.Fatalf("expected empty stdout, got %q", stdout)
			}
			if !strings.Contains(stderr, tt.wantErr) {
				t.Fatalf("expected %q in stderr, got %q", tt.wantErr, stderr)
			}
			if strings.Contains(stderr, "Warning") || strings.Contains(stderr, "5.0.0") {
				t.Fatalf("stderr still carries deprecation wording: %q", stderr)
			}
			if len(calls.names) != 0 || calls.all != 0 {
				t.Fatalf("expected no removal, got %+v", calls)
			}
		})
	}
}

func TestAuthExportToConfigRefusesAProfileItWouldIgnore(t *testing.T) {
	t.Setenv("ASC_CONFIG_PATH", filepath.Join(t.TempDir(), "config.json"))
	exports := 0
	t.Cleanup(authcmd.SetMigrateKeychainToConfig(func(authsvc.MigrateKeychainToConfigOptions) (authsvc.MigrateKeychainToConfigResult, error) {
		exports++
		return authsvc.MigrateKeychainToConfigResult{}, nil
	}))

	_, stderr, err := runRootWithDeps(t, nil, "--profile", "work", "auth", "export-to-config", "--remove-keychain", "--confirm")
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "--profile does not select what auth export-to-config exports") {
		t.Fatalf("error = %v, stderr = %q; want --profile refused", err, stderr)
	}
	if exports != 0 {
		t.Fatal("exported and removed every profile, although --profile named one")
	}
}
