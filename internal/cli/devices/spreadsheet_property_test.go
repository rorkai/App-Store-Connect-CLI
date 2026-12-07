package devices

import (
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
