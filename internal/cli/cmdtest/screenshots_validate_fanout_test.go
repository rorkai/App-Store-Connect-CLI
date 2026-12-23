package cmdtest

import (
	"encoding/json"
	"fmt"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeScreenshotLocaleFolder(t *testing.T, dir string, sizes ...[2]int) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for index, size := range sizes {
		writeScreenshotValidatePNG(t, filepath.Join(dir, fmt.Sprintf("%02d.png", index+1)), size[0], size[1], color.RGBA{R: uint8(index + 1), A: 255}, png.BestSpeed)
	}
}

func TestScreenshotsValidateFanOutReportsEveryLocale(t *testing.T) {
	phone, wrong := [2]int{1242, 2688}, [2]int{100, 100}
	complete := t.TempDir()
	writeScreenshotLocaleFolder(t, filepath.Join(complete, "en-US", "iphone"), phone, phone)
	writeScreenshotLocaleFolder(t, filepath.Join(complete, "de-DE"), phone, phone)
	broken := t.TempDir()
	writeScreenshotLocaleFolder(t, filepath.Join(broken, "en-US"), phone, phone)
	writeScreenshotLocaleFolder(t, filepath.Join(broken, "de-DE"), phone, wrong)
	writeScreenshotLocaleFolder(t, filepath.Join(broken, "fr-FR"))
	writeScreenshotLocaleFolder(t, filepath.Join(broken, "it"), phone, phone)
	writeScreenshotLocaleFolder(t, filepath.Join(broken, "ja"), phone, phone)
	if err := os.WriteFile(filepath.Join(broken, "ja", "02.png"), []byte("not an image"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeScreenshotLocaleFolder(t, filepath.Join(broken, "not a locale"), phone)
	writeScreenshotLocaleFolder(t, filepath.Join(broken, "notes"))
	writeScreenshotLocaleFolder(t, filepath.Join(broken, "old"), phone, phone)
	brokenIssues := map[string][]string{
		"en-US":        nil,
		"de-DE":        {"skipped_file", "unexpected_count"},
		"es-ES":        {"missing_locale"},
		"fr-FR":        {"no_files"},
		"it":           {"unexpected_locale"},
		"ja":           {"read_failure"},
		"not a locale": {"invalid_locale"},
		"old":          {"invalid_locale"},
	}
	locked := filepath.Join(broken, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	if _, err := os.ReadDir(locked); err != nil { // Windows and root can still read it.
		brokenIssues["locked"] = []string{"read_failure"}
	}

	for _, test := range []struct {
		name, root string
		wantCode   int
		want       map[string][]string
	}{
		{name: "complete listing", root: complete, want: map[string][]string{"en-US": nil, "de-DE": nil}},
		{name: "broken listing", root: broken, wantCode: 1, want: brokenIssues},
	} {
		t.Run(test.name, func(t *testing.T) {
			locales := "en-US,de-DE"
			if test.wantCode != 0 {
				locales += ",es-ES,fr-FR,ja"
			}
			stdout, stderr, code := runWithDeps(t, nil, "screenshots", "validate", "--path", test.root, "--device-type", "IPHONE_65", "--fan-out", "--expect", "2", "--locale", locales, "--output", "json")
			var result struct {
				ErrorCount    int `json:"errorCount"`
				Localizations []struct {
					Locale string `json:"locale"`
					screenshotValidateOutput
				} `json:"localizations"`
			}
			if err := json.Unmarshal([]byte(stdout), &result); err != nil {
				t.Fatalf("decode output: %v; stdout=%q stderr=%q", err, stdout, stderr)
			}
			got := map[string][]string{}
			errorCount := 0
			for _, item := range result.Localizations {
				var codes []string
				for _, issue := range item.Issues {
					codes = append(codes, issue.Code)
				}
				got[item.Locale] = codes
				errorCount += item.ErrorCount
			}
			if code != test.wantCode || !reflect.DeepEqual(got, test.want) || result.ErrorCount != errorCount {
				t.Fatalf("exit=%d issues=%v errorCount=%d (sum %d) stderr=%q; want exit %d and %v", code, got, result.ErrorCount, errorCount, stderr, test.wantCode, test.want)
			}
		})
	}
}

func TestScreenshotsValidateListingFlagErrors(t *testing.T) {
	dir := t.TempDir()
	writeScreenshotLocaleFolder(t, dir, [2]int{1242, 2688})
	_, stderr, code := runWithDeps(t, nil, "--error-format", "json", "screenshots", "validate", "--path", dir, "--device-type", "IPHONE_65", "--fan-out")
	if code != 1 || !strings.Contains(stderr, `"type":"invalid_input"`) || !strings.Contains(stderr, "remove --fan-out") {
		t.Fatalf("exit=%d stderr=%q; want an invalid_input error that says to remove --fan-out for a folder without locales", code, stderr)
	}

	link := filepath.Join(t.TempDir(), "listing")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := runWithDeps(t, nil, "screenshots", "validate", "--path", link, "--device-type", "IPHONE_65", "--fan-out"); code != 1 || !strings.Contains(stderr, "refusing to read symlink") {
		t.Fatalf("exit=%d stderr=%q; want the symlink named as the problem, not a missing directory", code, stderr)
	}

	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{name: "locale without fan-out", args: []string{"--locale", "en-US"}, want: "--locale requires --fan-out"},
		{name: "repeated locale", args: []string{"--fan-out", "--locale", "de-DE", "--locale", "en-US"}, want: "--locale specified multiple times"},
		{name: "empty locale list", args: []string{"--fan-out", "--locale", ","}, want: "--locale must name at least one locale"},
		{name: "zero expected files", args: []string{"--expect", "0"}, want: "--expect must be between 1 and 10"},
	} {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr, code := runWithDeps(t, nil, append([]string{"screenshots", "validate", "--path", dir, "--device-type", "IPHONE_65"}, test.args...)...)
			if code != 2 || stdout != "" || !strings.Contains(stderr, test.want) {
				t.Fatalf("exit=%d stdout=%q stderr=%q; want usage error %q", code, stdout, stderr, test.want)
			}
		})
	}
}
