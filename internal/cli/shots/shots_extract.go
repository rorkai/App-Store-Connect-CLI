package shots

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"
	"golang.org/x/text/unicode/norm"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

const extractDefaultTimeout = 10 * time.Minute

// testAttachmentSuffix is what XCTest appends to the name of an attachment a
// test adds itself: "01-home" is exported as "01-home_0_<UUID>.png". The
// screenshots Xcode takes on its own have no such suffix.
var testAttachmentSuffix = regexp.MustCompile(`_[0-9]+_[0-9A-Fa-f]{8}(?:-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`)

// NewShotsExtractCommand returns the screenshots extract subcommand.
func NewShotsExtractCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("extract", flag.ExitOnError)
	xcresult := fs.String("xcresult", "", "Path to an existing .xcresult bundle (required)")
	outputDir := fs.String("output-dir", "", "Directory for the extracted screenshots (required)")
	testID := fs.String("test-id", "", "Only this test case or suite, such as ShotTests or ShotTests/testHome()")
	namePattern := fs.String("name-pattern", "", `Only screenshots whose file name matches this glob, such as "01-*.png"`)
	var localeMap shared.MultiStringFlag
	fs.Var(&localeMap, "locale-map", `Test plan configuration and its App Store locale, such as "Turkish=tr" (repeatable)`)
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "extract",
		ShortUsage: "asc screenshots extract --xcresult PATH --output-dir DIR [flags]",
		ShortHelp:  "Extract the screenshots UI tests attached to an .xcresult bundle.",
		LongHelp: `Extract the screenshots that UI tests attached to an Xcode result bundle.

In the test, attach each screenshot with a name and keep it after success:

  let shot = XCTAttachment(screenshot: app.screenshot())
  shot.name = "01-home"
  shot.lifetime = .keepAlways
  add(shot)

It is written as 01-home.png. Screenshots Xcode takes on its own, attachments
associated with a test failure, and files other than PNG or JPEG are left out;
the receipt counts them under "skipped". When a test ran more than once, only
its last attempt with a screenshot is used. A second screenshot with the same
name in one folder gets a number: 01-home-2.png.

Files go to OUTPUT_DIR/CONFIGURATION/DEVICE, using the names of the test plan
configuration and the device. asc does not guess a language from a configuration
name. --locale-map names the App Store locale of a configuration, and its folder
is then OUTPUT_DIR/LOCALE/DEVICE. If a configuration it names has no screenshot
to write, nothing is written. Existing files are never overwritten: if one
is in the way, nothing is written.

When every configuration has a locale, check and upload the whole directory at
once. Each run takes only the files that match --device-type:

  asc screenshots validate --path ./shots --device-type "IPHONE_61" --fan-out
  asc screenshots upload --app "123456789" --version "1.2.3" --path ./shots --device-type "IPHONE_61" --dry-run

Without --locale-map, upload one folder with --locale and --path. To frame
screenshots first, pass one device folder to asc screenshots frame --input-dir.

Runs only on macOS with Xcode installed. Does not contact App Store Connect.

Examples:
  asc screenshots extract --xcresult ./Test.xcresult --output-dir ./shots
  asc screenshots extract --xcresult ./Test.xcresult --output-dir ./shots --locale-map "English=en-US" --locale-map "Turkish=tr"
  asc screenshots extract --xcresult ./Test.xcresult --output-dir ./shots --test-id "ShotTests" --name-pattern "01-*.png" --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if hostGOOS != "darwin" {
				err := errors.New("asc screenshots extract runs only on macOS with Xcode installed")
				return shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticDependencyFailed, "")
			}
			if len(args) > 0 {
				return d.InvalidUsageErrorf("screenshots extract: unexpected argument %q", args[0])
			}
			if strings.TrimSpace(*xcresult) == "" {
				return d.RequiredFlag("--xcresult")
			}
			if strings.TrimSpace(*outputDir) == "" {
				return d.RequiredFlag("--output-dir")
			}
			if err := d.RejectBlankFlags(fs, "test-id", "name-pattern"); err != nil {
				return err
			}
			if _, err := path.Match(*namePattern, ""); err != nil {
				return shared.WithDiagnostic(d.UsageErrorf("--name-pattern %q is not a valid glob", *namePattern), shared.DiagnosticInvalidInput, "--name-pattern")
			}
			locales, err := parseExtractLocaleMap(localeMap)
			if err != nil {
				return shared.WithDiagnostic(d.UsageErr(err), shared.DiagnosticInvalidInput, "--locale-map")
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}
			bundle, err := d.Abs(*xcresult)
			if err != nil {
				return fmt.Errorf("screenshots extract: resolve --xcresult: %w", err)
			}
			absOutputDir, err := d.Abs(*outputDir)
			if err != nil {
				return fmt.Errorf("screenshots extract: resolve --output-dir: %w", err)
			}
			if _, err := os.Stat(bundle); err != nil {
				return shared.ClassifyLocalFileError(fmt.Errorf("screenshots extract: read --xcresult: %w", err), "--xcresult", "")
			}
			runCtx, cancel := d.ResolvedTimeout(ctx, extractDefaultTimeout)
			defer cancel()
			result, err := extractScreenshots(runCtx, extractRequest{
				bundle:      bundle,
				outputDir:   absOutputDir,
				testID:      strings.TrimSpace(*testID),
				namePattern: *namePattern,
				locales:     locales,
			})
			if err != nil {
				return fmt.Errorf("screenshots extract: %w", err)
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

// parseExtractLocaleMap reads CONFIGURATION=LOCALE entries. Two configurations
// may not share a locale: their screenshots would mix in one folder.
func parseExtractLocaleMap(entries []string) (map[string]string, error) {
	locales := make(map[string]string, len(entries))
	owners := make(map[string]string, len(entries))
	for _, entry := range entries {
		separator := strings.LastIndex(entry, "=")
		if separator < 0 {
			return nil, fmt.Errorf("--locale-map must be CONFIGURATION=LOCALE, got %q", entry)
		}
		configuration := strings.TrimSpace(entry[:separator])
		if configuration == "" {
			return nil, fmt.Errorf("--locale-map must be CONFIGURATION=LOCALE, got %q", entry)
		}
		locale, err := shared.ResolveSupportedAppStoreLocalizationLocale(entry[separator+1:])
		if err != nil {
			return nil, fmt.Errorf("--locale-map %q: %w", entry, err)
		}
		if _, ok := locales[configuration]; ok {
			return nil, fmt.Errorf("--locale-map names configuration %q more than once", configuration)
		}
		if owner, ok := owners[locale]; ok {
			return nil, fmt.Errorf("--locale-map gives configurations %q and %q the same locale %s", owner, configuration, locale)
		}
		locales[configuration] = locale
		owners[locale] = configuration
	}
	return locales, nil
}

type extractRequest struct {
	bundle      string
	outputDir   string
	testID      string
	namePattern string
	locales     map[string]string
}

type extractCandidate struct {
	localxcode.TestAttachment
	name string
}

func extractScreenshots(ctx context.Context, req extractRequest) (*asc.ScreenshotsExtractResult, error) {
	outputRoot, err := rootfs.New(req.outputDir)
	if err != nil {
		return nil, shared.ClassifyLocalFileError(fmt.Errorf("open --output-dir: %w", err), "--output-dir", "")
	}
	defer outputRoot.Close()
	exportDir, err := os.MkdirTemp("", "asc-xcresult-attachments-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary export directory: %w", err)
	}
	defer os.RemoveAll(exportDir)
	exportRoot, err := rootfs.NewExisting(exportDir)
	if err != nil {
		return nil, fmt.Errorf("open temporary export directory: %w", err)
	}
	defer exportRoot.Close()

	attachments, err := localxcode.ExportTestAttachments(ctx, req.bundle, exportRoot, req.testID)
	if err != nil {
		if _, ok := errors.AsType[*localxcode.CommandFailureError](err); ok {
			return nil, shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticDependencyFailed, "")
		}
		return nil, err
	}
	result := &asc.ScreenshotsExtractResult{XCResult: req.bundle, OutputDir: req.outputDir}
	candidates := selectExtractCandidates(attachments, req.namePattern, &result.Skipped)
	if len(candidates) == 0 {
		skipped := result.Skipped
		return nil, shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf(
			"no matching screenshots; left out %d taken by Xcode, %d associated with a failure, %d not PNG or JPEG, and %d not matching --name-pattern. Tests must add screenshots as an XCTAttachment with lifetime keepAlways",
			skipped.Automatic, skipped.Failure, skipped.NotPNGOrJPEG, skipped.NameNotMatched,
		)), shared.DiagnosticStateNotReady, "")
	}
	if err := checkExtractConfigurations(candidates, req.locales); err != nil {
		return nil, shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "--locale-map")
	}
	relativePaths := layOutExtractedScreenshots(candidates, req.locales)
	for i, candidate := range candidates {
		file, err := exportRoot.OpenFile(candidate.ExportedFileName)
		if err != nil {
			return nil, fmt.Errorf("read exported attachment: %w", err)
		}
		file.Close()
		if err := outputRoot.CheckCreateNewFile(relativePaths[i]); err != nil {
			return nil, extractOutputError(err)
		}
	}
	for i, candidate := range candidates {
		if err := copyExtractedScreenshot(ctx, exportRoot, candidate.ExportedFileName, outputRoot, relativePaths[i]); err != nil {
			return nil, fmt.Errorf("wrote %d of %d screenshots: %w", i, len(candidates), err)
		}
		result.Screenshots = append(result.Screenshots, asc.ExtractedScreenshot{
			Test:          candidate.TestIdentifier,
			Arguments:     candidate.Arguments,
			Device:        candidate.DeviceName,
			Configuration: candidate.ConfigurationName,
			Locale:        req.locales[candidate.ConfigurationName],
			Path:          filepath.Join(req.outputDir, relativePaths[i]),
		})
	}
	return result, nil
}

func extractOutputError(err error) error {
	if errors.Is(err, os.ErrExist) {
		return shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("%w; choose another --output-dir", err)), shared.DiagnosticConflictingInput, "--output-dir")
	}
	return shared.ClassifyLocalFileError(err, "--output-dir", "")
}

func copyExtractedScreenshot(ctx context.Context, from rootfs.Root, source string, to rootfs.Root, destination string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := from.OpenFile(source)
	if err != nil {
		return fmt.Errorf("read exported attachment: %w", err)
	}
	defer file.Close()
	if _, err := to.CreateNewFrom(destination, file, 0o644); err != nil {
		return extractOutputError(err)
	}
	return nil
}

// checkExtractConfigurations refuses a --locale-map entry without a screenshot
// to write, so a misspelled or missing language is not lost silently.
func checkExtractConfigurations(candidates []extractCandidate, locales map[string]string) error {
	var found []string
	for _, candidate := range candidates {
		found = append(found, candidate.ConfigurationName)
	}
	slices.Sort(found)
	found = slices.Compact(found)
	var missing []string
	for configuration := range locales {
		if !slices.Contains(found, configuration) {
			missing = append(missing, configuration)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.Sort(missing)
	return fmt.Errorf("--locale-map names configurations without a matching screenshot: %q; configurations with one: %q", missing, found)
}

func selectExtractCandidates(attachments []localxcode.TestAttachment, namePattern string, skipped *asc.ScreenshotsExtractSkipped) []extractCandidate {
	runKey := func(a localxcode.TestAttachment) string {
		return fmt.Sprintf("%q", append([]string{a.TestIdentifier, a.TestIdentifierURL, a.ConfigurationName, a.DeviceID, a.DeviceName}, a.Arguments...))
	}
	var candidates []extractCandidate
	lastRun := map[string]int{}
	for _, attachment := range attachments {
		extension := path.Ext(attachment.SuggestedName)
		stem := strings.TrimSuffix(attachment.SuggestedName, extension)
		extension = strings.ToLower(extension)
		suffix := testAttachmentSuffix.FindStringIndex(stem)
		switch {
		case attachment.AssociatedWithFailure:
			skipped.Failure++
			continue
		case extension != ".png" && extension != ".jpg" && extension != ".jpeg":
			skipped.NotPNGOrJPEG++
			continue
		case suffix == nil:
			skipped.Automatic++
			continue
		}
		name := cmp.Or(shared.SanitizePathSegment(stem[:suffix[0]]), "screenshot") + extension
		candidates = append(candidates, extractCandidate{TestAttachment: attachment, name: name})
		key := runKey(attachment)
		lastRun[key] = max(lastRun[key], attachment.RepetitionNumber)
	}
	latest := candidates[:0]
	for _, candidate := range candidates {
		if candidate.RepetitionNumber < lastRun[runKey(candidate.TestAttachment)] {
			skipped.EarlierAttempts++
			continue
		}
		if matched, _ := path.Match(namePattern, candidate.name); namePattern != "" && !matched {
			skipped.NameNotMatched++
			continue
		}
		latest = append(latest, candidate)
	}
	slices.SortStableFunc(latest, func(a, b extractCandidate) int {
		return cmp.Or(
			strings.Compare(a.ConfigurationName, b.ConfigurationName),
			strings.Compare(a.DeviceName, b.DeviceName),
			strings.Compare(a.DeviceID, b.DeviceID),
			strings.Compare(a.name, b.name),
			strings.Compare(a.TestIdentifier, b.TestIdentifier),
			strings.Compare(a.TestIdentifierURL, b.TestIdentifierURL),
			slices.Compare(a.Arguments, b.Arguments),
			cmp.Compare(a.Timestamp, b.Timestamp),
			strings.Compare(a.ExportedFileName, b.ExportedFileName),
		)
	})
	return latest
}

// layOutExtractedScreenshots returns the path of each candidate below the
// output directory. Names that differ only by case or Unicode form, or that
// become equal once they are safe to use, get a number.
func layOutExtractedScreenshots(candidates []extractCandidate, locales map[string]string) []string {
	claimed := map[string]bool{}
	claim := func(parent, name, extension string) string {
		for number := 1; ; number++ {
			candidate := name + extension
			if number > 1 {
				candidate = fmt.Sprintf("%s-%d%s", name, number, extension)
			}
			candidate = filepath.Join(parent, candidate)
			if key := strings.ToLower(norm.NFC.String(candidate)); !claimed[key] {
				claimed[key] = true
				return candidate
			}
		}
	}
	configurations := map[string]string{}
	for configuration, locale := range locales {
		configurations[configuration] = claim("", locale, "")
	}
	devices := map[[3]string]string{}
	paths := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		configuration, ok := configurations[candidate.ConfigurationName]
		if !ok {
			configuration = claim("", cmp.Or(shared.SanitizePathSegment(candidate.ConfigurationName), "configuration"), "")
			configurations[candidate.ConfigurationName] = configuration
		}
		deviceKey := [3]string{candidate.ConfigurationName, candidate.DeviceID, candidate.DeviceName}
		device, ok := devices[deviceKey]
		if !ok {
			device = claim(configuration, cmp.Or(shared.SanitizePathSegment(candidate.DeviceName), "device"), "")
			devices[deviceKey] = device
		}
		extension := filepath.Ext(candidate.name)
		paths = append(paths, claim(device, strings.TrimSuffix(candidate.name, extension), extension))
	}
	return paths
}
