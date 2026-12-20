package cloudkit

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestPrintConsoleStatusIncludesSessionStateInTableAndMarkdown(t *testing.T) {
	tests := []struct {
		name      string
		status    consoleStatus
		wantState string
	}{
		{
			name:      "authenticated with source",
			status:    consoleStatus{AppleID: "dev@example.com", Authenticated: true, Source: "cache"},
			wantState: "authenticated (cache)",
		},
		{
			name:      "expired session",
			status:    consoleStatus{AppleID: "dev@example.com", Authenticated: false, Expired: true},
			wantState: "expired",
		},
		{
			name:      "not authenticated",
			status:    consoleStatus{AppleID: "dev@example.com", Authenticated: false},
			wantState: "not authenticated",
		},
	}

	for _, tc := range tests {
		for _, format := range []string{"table", "markdown"} {
			t.Run(tc.name+"/"+format, func(t *testing.T) {
				var out bytes.Buffer
				d := shared.DefaultDeps()
				d.IO.Out = &out
				if err := printConsoleStatus(d, tc.status, format, false); err != nil {
					t.Fatalf("printConsoleStatus(%s) error: %v", format, err)
				}
				rendered := out.String()
				if !strings.Contains(rendered, "Status") || !strings.Contains(rendered, tc.wantState) {
					t.Fatalf("rendered %s output = %q, want Status column with %q", format, rendered, tc.wantState)
				}
			})
		}
	}
}
