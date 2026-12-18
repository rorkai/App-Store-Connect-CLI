package validation

import (
	"strings"
	"testing"
)

func TestBinaryLanguageChecks(t *testing.T) {
	locs := func(locales ...string) []VersionLocalization {
		out := make([]VersionLocalization, 0, len(locales))
		for index, locale := range locales {
			out = append(out, VersionLocalization{ID: "loc-" + string(rune('a'+index)), Locale: locale})
		}
		return out
	}

	tests := []struct {
		name        string
		locs        []VersionLocalization
		binary      *BinaryLocalizations
		wantMissing string
		wantBinary  string
	}{
		{
			name:        "Base only lists the development region alone",
			locs:        locs("en-US", "en-GB", "tr", "de-DE"),
			binary:      &BinaryLocalizations{Folders: []string{"Base"}, DevelopmentRegion: "en"},
			wantMissing: "(de-DE, tr)",
			wantBinary:  "languages: en",
		},
		{
			name:   "language subtag covers regional locales",
			locs:   locs("en-US", "es-MX", "pt-PT", "fr-CA"),
			binary: &BinaryLocalizations{Folders: []string{"Base", "en", "es", "pt-BR", "fr"}},
		},
		{
			name:        "Chinese script must match",
			locs:        locs("en-US", "zh-Hans", "zh-Hant"),
			binary:      &BinaryLocalizations{Folders: []string{"en", "zh-Hans"}},
			wantMissing: "(zh-Hant)",
			wantBinary:  "languages: en, zh-Hans",
		},
		{
			name:   "scriptless Chinese development region covers both scripts",
			locs:   locs("zh-Hans", "zh-Hant"),
			binary: &BinaryLocalizations{Folders: []string{"zh-Hans"}, DevelopmentRegion: "zh"},
		},
		{
			name:   "legacy and region-style folder names",
			locs:   locs("en-US", "ja", "zh-Hans", "zh-Hant", "no", "he"),
			binary: &BinaryLocalizations{Folders: []string{"English", "Japanese", "zh_CN", "zh-TW", "nb", "iw"}},
		},
		{
			name:        "no folders and no development region",
			locs:        locs("en-US"),
			binary:      &BinaryLocalizations{},
			wantMissing: "(en-US)",
			wantBinary:  "languages: none",
		},
		{
			name: "no binary inspected",
			locs: locs("en-US", "tr"),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			checks := binaryLanguageChecks("ver-1", test.locs, test.binary)
			if test.wantMissing == "" {
				if len(checks) != 0 {
					t.Fatalf("expected no checks, got %+v", checks)
				}
				return
			}
			if len(checks) != 1 {
				t.Fatalf("expected one check, got %+v", checks)
			}
			check := checks[0]
			if check.ID != CheckBinaryLanguagesMissing || check.Severity != SeverityInfo || check.ResourceID != "ver-1" {
				t.Fatalf("unexpected check %+v", check)
			}
			if !strings.Contains(check.Message, test.wantMissing) || !strings.HasSuffix(check.Message, test.wantBinary) {
				t.Fatalf("message %q, want missing %q and binary %q", check.Message, test.wantMissing, test.wantBinary)
			}
		})
	}
}
