package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLocalizationPlatformRecovery(t *testing.T) {
	resetReportFlags(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"update", "--type", "app-info", "--app", "100000001", "--locale", "en-US", "--name", "Example", "--platform", "IOS"}, "Omit --platform"},
		{[]string{"update", "--version", "ver-1", "--locale", "en-US", "--description", "Text", "--platform", "IOS"}, "version ID"},
		{[]string{"create", "--app", "100000001", "--version", "1.2", "--locale", "en-US", "--platform", "ANDROID"}, "VISION_OS"},
		{[]string{"create", "--app", "100000001", "--version", "1.2", "--locale", "en-US", "--platform="}, "VISION_OS"},
		{[]string{"update", "--app", "100000001", "--version", "1.2", "--locale", "en-US", "--description", "Text", "--platform="}, "VISION_OS"},
	} {
		stdout, stderr := captureCommandOutput(t, func() {
			if code := Run(append([]string{"--error-format", "json", "localizations"}, tc.args...), "test"); code != ExitUsage {
				t.Errorf("%v: exit %d, want usage", tc.args, code)
			}
		})
		var result struct{ Error jsonError }
		if stdout != "" || json.Unmarshal([]byte(stderr), &result) != nil || !strings.Contains(result.Error.Hint, tc.want) {
			t.Errorf("%v: want recovery containing %q, got %q", tc.args, tc.want, stderr)
		}
	}
}
