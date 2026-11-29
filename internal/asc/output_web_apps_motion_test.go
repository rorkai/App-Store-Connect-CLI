package asc

import (
	"strings"
	"testing"
)

func TestWebAppMotionResultUsesRegisteredRenderers(t *testing.T) {
	previous := false
	result := &WebAppMotionResult{
		VersionID:                  "version-1",
		Platform:                   "VISION_OS",
		HasHighMotionLabel:         true,
		PreviousHasHighMotionLabel: &previous,
		Changed:                    true,
		Status:                     "updated",
	}
	ensureOutputRegistryPopulated()
	if !isRegistryTypeRegistered(typeForPtr[WebAppMotionResult]()) {
		t.Fatal("WebAppMotionResult is not registered with the output renderer")
	}
	for name, render := range map[string]func(any) error{"table": PrintTable, "markdown": PrintMarkdown} {
		output := captureStdout(t, func() error { return render(result) })
		for _, want := range []string{"version-1", "VISION_OS", "Yes", "No", "updated"} {
			if !strings.Contains(output, want) {
				t.Fatalf("%s output missing %q: %q", name, want, output)
			}
		}
	}
}
