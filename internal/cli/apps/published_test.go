package apps

import (
	"testing"
)

func TestAppsPublishedCommandDefaultsToJSON(t *testing.T) {
	d, _ := newAppsTestDeps()
	cmd := newAppsPublishedCommand(d)

	output := cmd.FlagSet.Lookup("output")
	if output == nil {
		t.Fatal("expected --output flag")
	}
	if output.DefValue != "json" {
		t.Fatalf("default output = %q, want json", output.DefValue)
	}
}
