package shared

import (
	"errors"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
)

func TestStoredProfileLoginErrorNamesTheNextStep(t *testing.T) {
	for _, test := range []struct {
		name       string
		kept       bool
		want       []string
		wantAbsent string
	}{
		{name: "keychain copy is used", want: []string{"Do not log in again", "--ads-profile NAME", "asc ads auth switch --name NAME"}},
		{name: "older config entry is used", kept: true, want: []string{"log in again", "--ads-profile NAME can still select the older entry"}, wantAbsent: "Do not log in again"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := StoredProfileLoginError(&auth.DefaultProfileSaveError{Name: "work", Err: errors.New("denied"), ConfigEntryKept: test.kept}, "ads auth", "--ads-profile")
			hinted, ok := errors.AsType[*HintedError](err)
			if !ok || !strings.HasPrefix(err.Error(), `ads auth login: credentials are stored in the system keychain as profile "work"`) {
				t.Fatalf("error = %v, want the stored profile and a next step", err)
			}
			for hint, name := range map[string]string{hinted.Hint: "work", JSONRecoveryHint(err): "PROFILE"} {
				for _, want := range test.want {
					if want = strings.ReplaceAll(want, "NAME", name); !strings.Contains(hint, want) {
						t.Fatalf("hint = %q, want %q", hint, want)
					}
				}
				if test.wantAbsent != "" && strings.Contains(hint, test.wantAbsent) {
					t.Fatalf("hint = %q, must not say %q", hint, test.wantAbsent)
				}
			}
		})
	}
}
