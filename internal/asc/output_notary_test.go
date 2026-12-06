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
