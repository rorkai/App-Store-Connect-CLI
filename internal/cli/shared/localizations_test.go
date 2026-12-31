package shared

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

func TestParseStringsContent(t *testing.T) {
	input := `
// Comment
"description" = "Hello\nWorld";
/* block comment */
"keywords" = "one, two"; /* closed at the end of the file */`
	values, err := parseStringsContent(input)
	if err != nil {
		t.Fatalf("parseStringsContent() error: %v", err)
	}
	if values["description"] != "Hello\nWorld" {
		t.Fatalf("expected description to be parsed, got %q", values["description"])
	}
	if values["keywords"] != "one, two" {
		t.Fatalf("expected keywords to be parsed, got %q", values["keywords"])
	}
}

func TestWriteStringsFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "en-US.strings")
	values := map[string]string{
		"description": "Hello",
		"keywords":    "one, two",
	}

	if err := writeStringsFile(path, values, []string{"description", "keywords"}); err != nil {
		t.Fatalf("writeStringsFile() error: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read file error: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "\"description\" = \"Hello\";") {
		t.Fatalf("expected description line, got: %s", content)
	}
	if !strings.Contains(content, "\"keywords\" = \"one, two\";") {
		t.Fatalf("expected keywords line, got: %s", content)
	}
}

func TestReadLocalizationStrings_FileLocale(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "en-US.strings")
	if err := os.WriteFile(path, []byte("\"description\" = \"Hello\";\n"), 0o644); err != nil {
		t.Fatalf("write file error: %v", err)
	}

	values, err := ReadLocalizationStrings(path, nil)
	if err != nil {
		t.Fatalf("readLocalizationStrings() error: %v", err)
	}
	if values["en-US"]["description"] != "Hello" {
		t.Fatalf("expected description Hello, got %q", values["en-US"]["description"])
	}
}

// Catches a --path that does not exist being reported by localizations upload,
// app-setup localizations upload, and localizations diff as an unclassified
// failure instead of a missing file.
func TestReadLocalizationStrings_MissingPathIsFileNotFound(t *testing.T) {
	_, err := ReadLocalizationStrings(filepath.Join(t.TempDir(), "missing"), nil)

	diagnostic, ok := DiagnosticFromError(err)
	if !ok || diagnostic.Code != DiagnosticFileNotFound || diagnostic.Parameter != "--path" || !IsValidationError(err) {
		t.Fatalf("err = %v, diagnostic = %+v (ok=%v); want a file_not_found validation error for --path", err, diagnostic, ok)
	}
}

func TestReadLocalizationStrings_RejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.strings")
	if err := os.WriteFile(target, []byte("\"description\" = \"Hello\";\n"), 0o644); err != nil {
		t.Fatalf("write file error: %v", err)
	}
	link := filepath.Join(dir, "en-US.strings")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	_, err := ReadLocalizationStrings(dir, nil)
	if err == nil {
		t.Fatal("expected error for symlinked strings file")
	}
}

func TestWriteVersionLocalizationStrings_Paginated(t *testing.T) {
	dir := t.TempDir()

	makePage := func(locale, next string) *asc.AppStoreVersionLocalizationsResponse {
		return &asc.AppStoreVersionLocalizationsResponse{
			Data: []asc.Resource[asc.AppStoreVersionLocalizationAttributes]{
				{
					ID: "loc-" + locale,
					Attributes: asc.AppStoreVersionLocalizationAttributes{
						Locale:      locale,
						Description: "Description " + locale,
						WhatsNew:    "Bug fixes",
					},
				},
			},
			Links: asc.Links{Next: next},
		}
	}

	firstPage := makePage("en-US", "page=2")
	response, err := asc.PaginateAll(context.Background(), firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		if nextURL != "page=2" {
			return nil, fmt.Errorf("unexpected next URL %q", nextURL)
		}
		return makePage("ja", ""), nil
	})
	if err != nil {
		t.Fatalf("PaginateAll() error: %v", err)
	}

	aggregated, ok := response.(*asc.AppStoreVersionLocalizationsResponse)
	if !ok {
		t.Fatalf("expected AppStoreVersionLocalizationsResponse, got %T", response)
	}
	if len(aggregated.Data) != 2 {
		t.Fatalf("expected 2 localizations, got %d", len(aggregated.Data))
	}

	files, err := WriteVersionLocalizationStrings(dir, aggregated.Data)
	if err != nil {
		t.Fatalf("writeVersionLocalizationStrings() error: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 files, got %d", len(files))
	}

	paths := map[string]string{}
	for _, file := range files {
		paths[file.Locale] = file.Path
	}
	for _, locale := range []string{"en-US", "ja"} {
		path, ok := paths[locale]
		if !ok {
			t.Fatalf("expected locale %q in results", locale)
		}
		expectedPath := filepath.Join(dir, locale+".strings")
		if path != expectedPath {
			t.Fatalf("expected path %q for %q, got %q", expectedPath, locale, path)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read file error: %v", err)
		}
		content := string(data)
		if !strings.Contains(content, "\"description\" = \"Description "+locale+"\";") {
			t.Fatalf("expected description for %q, got %q", locale, content)
		}
		if !strings.Contains(content, "\"whatsNew\" = \"Bug fixes\";") {
			t.Fatalf("expected whatsNew for %q, got %q", locale, content)
		}
	}
}

func TestVersionLocalizationKeysReturnsDefensiveCopy(t *testing.T) {
	keysA := VersionLocalizationKeys()
	if len(keysA) == 0 {
		t.Fatal("expected non-empty localization keys")
	}

	originalFirst := keysA[0]
	keysA[0] = "mutated-key"

	keysB := VersionLocalizationKeys()
	if len(keysB) == 0 {
		t.Fatal("expected non-empty localization keys on second call")
	}
	if keysB[0] != originalFirst {
		t.Fatalf("expected defensive copy, got first key %q want %q", keysB[0], originalFirst)
	}
}

func TestMapVersionLocalizationStrings(t *testing.T) {
	attrs := asc.AppStoreVersionLocalizationAttributes{
		Locale:          "en-US",
		Description:     "Desc",
		Keywords:        "one,two",
		MarketingURL:    "https://example.com/marketing",
		PromotionalText: "Promo",
		SupportURL:      "https://example.com/support",
		WhatsNew:        "Bug fixes",
	}

	got := MapVersionLocalizationStrings(attrs)
	expected := map[string]string{
		"description":     "Desc",
		"keywords":        "one,two",
		"marketingUrl":    "https://example.com/marketing",
		"promotionalText": "Promo",
		"supportUrl":      "https://example.com/support",
		"whatsNew":        "Bug fixes",
	}

	if len(got) != len(expected) {
		t.Fatalf("expected %d keys, got %d: %#v", len(expected), len(got), got)
	}
	for key, want := range expected {
		if got[key] != want {
			t.Fatalf("expected key %q = %q, got %q", key, want, got[key])
		}
	}
}

func TestValidateVersionLocalizationKeys(t *testing.T) {
	t.Run("accepts known keys", func(t *testing.T) {
		err := ValidateVersionLocalizationKeys("en-US", map[string]string{
			"description": "Hello",
			"keywords":    "one,two",
		})
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
	})

	t.Run("rejects unknown keys", func(t *testing.T) {
		err := ValidateVersionLocalizationKeys("en-US", map[string]string{
			"description": "Hello",
			"unknownKey":  "bad",
		})
		if err == nil {
			t.Fatal("expected unknown-key validation error")
		}
		if err.Error() != "unsupported keys for locale \"en-US\": unknownKey" {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestValidateVersionLocalizationAttributesRejectsRawKeywordCharacters(t *testing.T) {
	err := ValidateVersionLocalizationAttributes(asc.AppStoreVersionLocalizationAttributes{
		Keywords: strings.Repeat("a", 100) + " ",
	})
	if err == nil {
		t.Fatal("expected keyword length error")
	}
	if err.Error() != "keywords are 101 characters; App Store Connect allows at most 100. Remove at least 1 character." {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidateVersionLocalizationAttributesRejectsKnownConstraints(t *testing.T) {
	tests := []struct {
		name      string
		attrs     asc.AppStoreVersionLocalizationAttributes
		wantError string
	}{
		{
			name:      "description length",
			attrs:     asc.AppStoreVersionLocalizationAttributes{Description: strings.Repeat("d", validation.LimitDescription+1)},
			wantError: "description is 4001 characters; App Store Connect allows at most 4000. Remove at least 1 character.",
		},
		{
			name:      "keywords length",
			attrs:     asc.AppStoreVersionLocalizationAttributes{Keywords: strings.Repeat("k", 109)},
			wantError: "keywords are 109 characters; App Store Connect allows at most 100. Remove at least 9 characters.",
		},
		{
			name:      "whats new length",
			attrs:     asc.AppStoreVersionLocalizationAttributes{WhatsNew: strings.Repeat("n", validation.LimitWhatsNew+1)},
			wantError: "whatsNew is 4001 characters; App Store Connect allows at most 4000. Remove at least 1 character.",
		},
		{
			name:      "promotional text length",
			attrs:     asc.AppStoreVersionLocalizationAttributes{PromotionalText: strings.Repeat("p", validation.LimitPromotionalText+1)},
			wantError: "promotionalText is 171 characters; App Store Connect allows at most 170. Remove at least 1 character.",
		},
		{
			name:      "marketing URI",
			attrs:     asc.AppStoreVersionLocalizationAttributes{MarketingURL: "://invalid"},
			wantError: "marketingUrl must be a valid URI",
		},
		{
			name:      "support URI",
			attrs:     asc.AppStoreVersionLocalizationAttributes{SupportURL: "://invalid"},
			wantError: "supportUrl must be a valid URI",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateVersionLocalizationAttributes(test.attrs)
			if err == nil {
				t.Fatal("expected attribute validation error")
			}
			if err.Error() != test.wantError {
				t.Fatalf("validation error = %q, want %q", err, test.wantError)
			}
		})
	}
}

func TestValidateVersionLocalizationAttributesKeepsWarningsNonfatal(t *testing.T) {
	err := ValidateVersionLocalizationAttributes(asc.AppStoreVersionLocalizationAttributes{
		MarketingURL: "ftp://example.com/archive#part",
	})
	if err != nil {
		t.Fatalf("expected valid absolute URI to remain nonfatal, got %v", err)
	}
}

func TestValidateVersionLocalizationValueSetFormatsErrorsOnce(t *testing.T) {
	t.Run("keeps existing locale key message", func(t *testing.T) {
		err := ValidateVersionLocalizationValueSet(map[string]map[string]string{
			"ja": {
				"unknownKey": "bad",
			},
		})
		if err == nil {
			t.Fatal("expected unknown-key validation error")
		}
		if err.Error() != "unsupported keys for locale \"ja\": unknownKey" {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("adds locale once for keyword issue", func(t *testing.T) {
		err := ValidateVersionLocalizationValueSet(map[string]map[string]string{
			"ja": {
				"keywords": strings.Repeat("語", 101),
			},
		})
		if err == nil {
			t.Fatal("expected keyword length validation error")
		}
		if err.Error() != "locale \"ja\": keywords are 101 characters; App Store Connect allows at most 100. Remove at least 1 character." {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestValidateAppInfoLocalizationKeys(t *testing.T) {
	t.Run("accepts known keys", func(t *testing.T) {
		err := ValidateAppInfoLocalizationKeys("en-US", map[string]string{
			"name":     "My App",
			"subtitle": "Great app",
		})
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}
	})

	t.Run("rejects unknown keys", func(t *testing.T) {
		err := ValidateAppInfoLocalizationKeys("en-US", map[string]string{
			"name":       "My App",
			"unknownKey": "bad",
		})
		if err == nil {
			t.Fatal("expected unknown-key validation error")
		}
		if err.Error() != "unsupported keys for locale \"en-US\": unknownKey" {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestNormalizeLocalizationTypeAcceptsAppInfoSpellings(t *testing.T) {
	for value, want := range map[string]string{
		"app-info": LocalizationTypeAppInfo,
		"appInfo":  LocalizationTypeAppInfo,
		"app_info": LocalizationTypeAppInfo,
		"APP_INFO": LocalizationTypeAppInfo,
		"Version":  LocalizationTypeVersion,

		"Versions":                        LocalizationTypeVersion,
		"appStoreVersion":                 LocalizationTypeVersion,
		"app-store-versions":              LocalizationTypeVersion,
		"AppStoreVersionLocalization":     LocalizationTypeVersion,
		"app-store-version-localizations": LocalizationTypeVersion,
		"version_localization":            LocalizationTypeVersion,
		"versionLocalizations":            LocalizationTypeVersion,
		"app-infos":                       LocalizationTypeAppInfo,
		"AppInfoLocalization":             LocalizationTypeAppInfo,
		"app_info_localizations":          LocalizationTypeAppInfo,
	} {
		got, err := NormalizeLocalizationType(value)
		if err != nil || got != want {
			t.Fatalf("NormalizeLocalizationType(%q) = %q, %v; want %q", value, got, err, want)
		}
	}
	for _, value := range []string{"app", "info"} {
		_, err := NormalizeLocalizationType(value)
		if err == nil || err.Error() != `--type must be "version" or "app-info"` {
			t.Fatalf("NormalizeLocalizationType(%q) error = %v, want the accepted-types usage error", value, err)
		}
	}
}
