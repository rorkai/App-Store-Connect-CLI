package asc

import (
	"strings"
	"testing"
)

func TestPrintTable_AppClipAdvancedExperiences_Empty(t *testing.T) {
	resp := &AppClipAdvancedExperiencesResponse{Data: []Resource[AppClipAdvancedExperienceAttributes]{}}

	output := captureStdout(t, func() error {
		return PrintTable(resp)
	})

	if !strings.Contains(output, "Business Category") {
		t.Fatalf("expected table header, got %q", output)
	}
}
