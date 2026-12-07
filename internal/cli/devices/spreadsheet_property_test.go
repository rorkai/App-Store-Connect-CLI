package devices

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func FuzzSpreadsheetCellNeutralization(f *testing.F) {
	f.Add("iPhone 16")
	f.Add("=CMD|' /C calc'!A0")
	f.Add("  +1+1")
	f.Add("-foo")
	f.Add("@SUM(A1:A2)")
	f.Add("'=1+1")
	f.Add("'+foo")
	f.Add("''=1+1")
	f.Add("' '=1+1")
	f.Add(" '=1+1")
	f.Add("'O'Brien's iPhone")
	f.Add("'''")

	f.Fuzz(func(t *testing.T, value string) {
		neutralized := neutralizeSpreadsheetCell(value)
		trimmed := strings.TrimLeft(neutralized, " \t\r\n")
		if trimmed != "" {
			switch trimmed[0] {
			case '=', '+', '-', '@':
				t.Fatalf("neutralizeSpreadsheetCell(%q) = %q still begins with formula trigger %q", value, neutralized, trimmed[0])
			}
		}

		roundTripped := unneutralizeSpreadsheetCell(neutralized)
		if roundTripped != value {
			t.Fatalf("round-trip lost data: value=%q -> neutralize=%q -> unneutralize=%q", value, neutralized, roundTripped)
		}
	})
}

func TestSpreadsheetCellRoundTripThroughRegisterBatch(t *testing.T) {
	t.Parallel()

	records := []deviceBatchRecord{
		{UDID: "00008110-0011223344550001", Name: "=cmd|'/C calc'!A0", Platform: "IOS"},
		{UDID: "00008110-0011223344550002", Name: "'=1+1", Platform: "IOS"},
		{UDID: "00008110-0011223344550003", Name: "'+foo", Platform: "IOS"},
		{UDID: "00008110-0011223344550004", Name: "''=1+1", Platform: "IOS"},
		{UDID: "00008110-0011223344550008", Name: "' '=1+1", Platform: "IOS"},
		{UDID: "00008110-0011223344550005", Name: "'O'Brien's iPhone", Platform: "IOS"},
		{UDID: "00008110-0011223344550006", Name: "'''", Platform: "IOS"},
		{UDID: "00008110-0011223344550007", Name: "iPhone 16 Pro", Platform: "IOS"},
	}

	path := filepath.Join(t.TempDir(), "devices.tsv")
	if err := writeDeviceRegistrationBatch(path, records); err != nil {
		t.Fatalf("writeDeviceRegistrationBatch: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	content := string(raw)

	if strings.Contains(content, "''O'Brien's iPhone") {
		t.Fatalf("non-formula apostrophe name was unnecessarily prefixed: %q", content)
	}
	if strings.Contains(content, "''''") {
		t.Fatalf("apostrophe-only name was unnecessarily prefixed: %q", content)
	}

	got, err := readDeviceBatchTSVFromReader(newTestDeps(), strings.NewReader(content), "")
	if err != nil {
		t.Fatalf("readDeviceBatchTSVFromReader: %v", err)
	}
	if len(got) != len(records) {
		t.Fatalf("got %d records, want %d", len(got), len(records))
	}
	for i := range records {
		if got[i].Name != records[i].Name {
			t.Fatalf("row %d name = %q, want %q", i, got[i].Name, records[i].Name)
		}
	}
}
