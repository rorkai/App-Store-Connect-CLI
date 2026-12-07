package shared

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestAskPrompt(t *testing.T) {
	selection := &PromptSelect{
		Message: "Platform:",
		Help:    "Choose a platform",
		Default: "IOS",
		Options: []string{"IOS", "MAC_OS"},
	}
	tests := []struct {
		name      string
		prompt    any
		input     string
		validator PromptValidator
		want      string
		wantErr   error
		shown     []string
		hidden    string
	}{
		{
			name: "input default", prompt: &PromptInput{Message: "Locale:", Help: "Primary language", Default: "en-US"},
			input: "\n", want: "en-US", shown: []string{"Primary language", "Locale: [en-US]"},
		},
		{
			name: "input retries", prompt: &PromptInput{Message: "App name:"},
			input: "\nMy App\n", validator: PromptRequired, want: "My App",
			shown: []string{"App name:", "value is required", "App name:"},
		},
		{
			name: "input EOF", prompt: &PromptInput{Message: "Locale:", Default: "en-US"},
			input: "", wantErr: io.EOF,
		},
		{
			name: "input interrupt", prompt: &PromptInput{Message: "App name:"},
			input: "unfinished\x03", wantErr: io.EOF,
		},
		{
			name: "password preserves spaces without echo", prompt: &PromptPassword{Message: "Password:"},
			input: "  my-password  \n", validator: PromptRequired, want: "  my-password  ", hidden: "my-password",
		},
		{
			name: "password retries empty and accepts whitespace", prompt: &PromptPassword{Message: "Password:"},
			input: "\n   \n", validator: PromptRequired, want: "   ",
			shown: []string{"Password:", "value is required", "Password:"},
		},
		{
			name: "password interrupt", prompt: &PromptPassword{Message: "Password:"},
			input: "unfinished\x03", wantErr: io.EOF, hidden: "unfinished",
		},
		{
			name: "select default", prompt: selection, input: "\r", want: "IOS",
			shown: []string{"Platform:", "Choose a platform", "> IOS", "  MAC_OS", "Platform: IOS\r\n"},
		},
		{
			name: "select highlights a nonfirst default", prompt: &PromptSelect{Message: "Platform:", Default: "MAC_OS", Options: selection.Options},
			input: "\n", want: "MAC_OS", shown: []string{"  IOS", "> MAC_OS"},
		},
		{
			name: "select without default", prompt: &PromptSelect{Message: "Platform:", Options: selection.Options},
			input: "\r", want: "IOS", shown: []string{"> IOS"},
		},
		{
			name: "select down redraws in place", prompt: selection, input: "\x1b[B\r", want: "MAC_OS",
			shown: []string{"> IOS", "  MAC_OS", "\x1b[", "\r\x1b[2K  IOS", "> MAC_OS", "Platform: MAC_OS\r\n"},
		},
		{name: "select up wraps", prompt: selection, input: "\x1b[A\r", want: "MAC_OS"},
		{name: "select down wraps", prompt: selection, input: "\x1b[B\x1b[B\r", want: "IOS"},
		{name: "select down then up", prompt: selection, input: "\x1b[B\x1b[A\r", want: "IOS"},
		{name: "select SS3 down", prompt: selection, input: "\x1bOB\r", want: "MAC_OS"},
		{name: "select SS3 up", prompt: selection, input: "\x1bOA\r", want: "MAC_OS"},
		{name: "select j", prompt: selection, input: "j\r", want: "MAC_OS"},
		{name: "select k", prompt: selection, input: "k\r", want: "MAC_OS"},
		{name: "select Ctrl-N", prompt: selection, input: "\x0e\r", want: "MAC_OS"},
		{name: "select Ctrl-P", prompt: selection, input: "\x10\r", want: "MAC_OS"},
		{name: "select interrupt", prompt: selection, input: "\x03", wantErr: io.EOF, shown: []string{"  MAC_OS\r\n\r\n"}},
		{name: "select interrupt after invalid input and partial arrow", prompt: selection, input: "\uFFFD\xff\x1b[\x03", wantErr: io.EOF},
		{name: "select EOF", prompt: selection, wantErr: io.EOF},
		{name: "select filters invalid bytes before down", prompt: selection, input: "\uFFFD\xff\x1b[B\r", want: "MAC_OS"},
		{
			name: "select validator retries", prompt: selection, input: "\r\x1b[B\r", want: "MAC_OS",
			validator: func(value string) error {
				if value == "IOS" {
					return fmt.Errorf("choose a Mac platform")
				}
				return nil
			},
			shown: []string{"> IOS", "choose a Mac platform", "> MAC_OS", "Platform: MAC_OS\r\n"},
		},
		{
			name: "input filters U+FFFD and invalid UTF-8 without wedging", prompt: &PromptInput{Message: "App name:"},
			input: "bad\uFFFD\xffapp\n", want: "badapp",
		},
		{
			name: "invalid UTF-8 before interrupt still interrupts", prompt: &PromptInput{Message: "App name:"},
			input: "\uFFFD\xff\x03", wantErr: io.EOF,
		},
		{name: "select EOF key", prompt: selection, input: "\x04", wantErr: io.EOF},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			answer := "unchanged"
			var output strings.Builder
			err := askPrompt(strings.NewReader(tt.input), &output, tt.prompt, &answer, tt.validator)
			if errors.Is(err, flag.ErrHelp) || !errors.Is(err, tt.wantErr) {
				t.Fatalf("askPrompt error = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil && err.Error() != "interrupt" {
				t.Errorf("askPrompt error message = %q, want %q", err, "interrupt")
			}
			want := tt.want
			if tt.wantErr != nil {
				want = "unchanged"
			}
			if answer != want {
				t.Errorf("answer = %q, want %q", answer, want)
			}
			rendered := output.String()
			if tt.hidden != "" && strings.Contains(rendered, tt.hidden) {
				t.Error("prompt output exposed the password")
			}
			for _, fragment := range tt.shown {
				_, remaining, found := strings.Cut(rendered, fragment)
				if !found {
					t.Fatalf("missing %q in remaining output %q", fragment, rendered)
				}
				rendered = remaining
			}
		})
	}
}

func TestAskOneRejectsInvalidInputsBeforeTerminal(t *testing.T) {
	var target string
	for _, tc := range []struct {
		name   string
		prompt any
		target *string
	}{
		{name: "nil target", prompt: &PromptInput{Message: "Name:"}, target: nil},
		{name: "typed nil input", prompt: (*PromptInput)(nil), target: &target},
		{name: "typed nil password", prompt: (*PromptPassword)(nil), target: &target},
		{name: "typed nil select", prompt: (*PromptSelect)(nil), target: &target},
		{name: "empty select options", prompt: &PromptSelect{Message: "Platform:"}, target: &target},
		{name: "unknown select default", prompt: &PromptSelect{Message: "Platform:", Default: "WATCH", Options: []string{"IOS"}}, target: &target},
		{name: "unsupported prompt type", prompt: "raw", target: &target},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := AskOne(tc.prompt, tc.target); err == nil {
				t.Fatalf("AskOne(%s) = nil, want error", tc.name)
			}
		})
	}
}
