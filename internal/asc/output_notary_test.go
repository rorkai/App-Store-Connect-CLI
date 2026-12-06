package asc

import (
	"strings"
	"testing"
)

func TestPrintTable_NotarySubmissionsList_Empty(t *testing.T) {
	resp := &NotarySubmissionsListResponse{
		Data: []NotarySubmissionStatusData{},
	}

	output := captureStdout(t, func() error {
		return PrintTable(resp)
	})

	if !strings.Contains(output, "ID") {
		t.Fatalf("expected header even for empty list, got: %s", output)
	}
}

func TestPrintMarkdown_NotarizationValidateResult(t *testing.T) {
	result := &NotarizationValidateResult{
		FilePath:  "/tmp/My App.pkg",
		Operation: "validate",
		Validated: true,
	}

	output := captureStdout(t, func() error {
		return PrintMarkdown(result)
	})

	for _, want := range []string{"Operation", "File Path", "Validated", "validate", "/tmp/My App.pkg", "true"} {
		if !strings.Contains(output, want) {
			t.Fatalf("expected %q in output, got: %s", want, output)
		}
	}
	if strings.Contains(output, "Stapled") {
		t.Fatalf("validate output unexpectedly contains Stapled column: %s", output)
	}
}
