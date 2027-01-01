package shared

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/validation"
)

const testNotesFileLimit = 1 << 20

// LocalizedTestNotes is the What to Test text of one App Store language.
type LocalizedTestNotes struct {
	Locale string
	Notes  string
}

// ReadTestNotesDir reads the What to Test notes in dir, the --from-dir value:
// one UTF-8 text file per App Store language, named after it (en-US.txt).
// Hidden files and files with another extension are left out. Every file is
// checked, and a usage error names each one that cannot be used.
func (d *Deps) ReadTestNotesDir(dir string) ([]LocalizedTestNotes, error) {
	refuse := func(err error) error {
		return WithDiagnostic(d.UsageErr(err), DiagnosticInvalidInput, "--from-dir")
	}
	root, err := rootfs.NewExisting(d.OSPath(dir))
	if err != nil {
		return nil, refuse(fmt.Errorf("--from-dir: %w", err))
	}
	defer root.Close()
	opened, err := root.OpenRoot()
	if err != nil {
		return nil, refuse(fmt.Errorf("--from-dir: %w", err))
	}
	entries, err := fs.ReadDir(opened.FS(), ".")
	_ = opened.Close()
	if err != nil {
		return nil, refuse(fmt.Errorf("--from-dir: %w", err))
	}

	var notes []LocalizedTestNotes
	var problems, notices []string
	files := make(map[string]string)
	for _, entry := range entries {
		name := entry.Name()
		extension := filepath.Ext(name)
		if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.EqualFold(extension, ".txt") {
			continue
		}
		locale, err := ResolveSupportedAppStoreLocalizationLocale(strings.TrimSuffix(name, extension))
		if err != nil {
			problems = append(problems, fmt.Sprintf("%q: %v", name, err))
			continue
		}
		if other, exists := files[locale]; exists {
			problems = append(problems, fmt.Sprintf("%q: %s is already in %q", name, locale, other))
			continue
		}
		files[locale] = name
		data, err := root.ReadFileLimited(name, testNotesFileLimit)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%q: %v", name, err))
			continue
		}
		normalization, err := parseTestNotesFile(data)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%q: %v", name, err))
			continue
		}
		if notice := normalization.Notice(); notice != "" {
			notices = append(notices, strings.Replace(notice, "What to Test notes", fmt.Sprintf("What to Test notes in %q", name), 1))
		}
		notes = append(notes, LocalizedTestNotes{Locale: locale, Notes: normalization.Notes})
	}
	if len(problems) > 0 {
		return nil, refuse(errors.New("--from-dir has What to Test notes that cannot be used: " + strings.Join(problems, "; ")))
	}
	if len(notes) == 0 {
		return nil, refuse(fmt.Errorf("--from-dir %q has no What to Test notes; add one text file per App Store language, such as en-US.txt", dir))
	}
	for _, notice := range notices {
		fmt.Fprintln(d.IO.ErrOut, notice)
	}
	return notes, nil
}

func parseTestNotesFile(data []byte) (TestNotesNormalization, error) {
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	if !utf8.Valid(data) {
		return TestNotesNormalization{}, errors.New("the file is not UTF-8 text")
	}
	text := strings.TrimSpace(strings.ReplaceAll(string(data), "\r\n", "\n"))
	if text == "" {
		return TestNotesNormalization{}, errors.New("the file is empty")
	}
	if err := RejectValueReference("the file", text); err != nil {
		return TestNotesNormalization{}, err
	}
	normalization, err := NormalizeTestNotes(text)
	if err != nil {
		return TestNotesNormalization{}, err
	}
	if length := utf8.RuneCountInString(normalization.Notes); length > validation.LimitWhatsNew {
		return TestNotesNormalization{}, fmt.Errorf("the notes have %d characters, and the limit is %d", length, validation.LimitWhatsNew)
	}
	return normalization, nil
}

// UpsertTestNotes writes the What to Test notes of every language to buildID
// and returns the languages that have them. A failed language does not stop the
// others. The error is then a *TestNotesLanguagesError. Languages that already
// have the same text are not written again.
func UpsertTestNotes(ctx context.Context, client *asc.Client, buildID string, notes []LocalizedTestNotes, opts UpsertBetaBuildLocalizationOptions) ([]string, error) {
	var saved, failed, unconfirmed, reasons []string
	var cause error
	for _, item := range notes {
		_, err := UpsertBetaBuildLocalization(ctx, client, buildID, item.Locale, item.Notes, opts)
		_, notesWrite := errors.AsType[*testNotesWriteError](err)
		lostAnswer := notesWrite && (asc.IsUnansweredWrite(err) || asc.IsUnreadableWriteResponse(err))
		confirmed := lostAnswer && testNotesSaved(ctx, client, buildID, item)
		if confirmed && opts.NotesWritten != nil {
			opts.NotesWritten()
		}
		if err == nil || confirmed {
			saved = append(saved, item.Locale)
			continue
		}
		if lostAnswer {
			unconfirmed = append(unconfirmed, item.Locale)
		} else {
			failed = append(failed, item.Locale)
		}
		reasons = append(reasons, item.Locale+": "+redactTestNotes(asc.SanitizeTerminalText(err.Error()), item.Notes))
		if cause == nil {
			cause = err
		}
	}
	if cause == nil {
		return saved, nil
	}
	message := fmt.Sprintf("What to Test notes for build %q were not saved for every language.", SanitizeTerminal(buildID))
	for _, group := range []struct {
		label   string
		locales []string
	}{{"Not saved", failed}, {"Sent, but App Store Connect's answer was lost", unconfirmed}, {"Saved", saved}} {
		if len(group.locales) > 0 {
			message += fmt.Sprintf(" %s: %s.", group.label, strings.Join(group.locales, ", "))
		}
	}
	message += " Reasons: " + strings.Join(reasons, "; ")
	return saved, &TestNotesLanguagesError{Saved: saved, Failed: failed, Unconfirmed: unconfirmed, message: message, cause: cause}
}

// testNotesSaved reads the notes of buildID back and reports whether item's
// language has its text.
func testNotesSaved(ctx context.Context, client *asc.Client, buildID string, item LocalizedTestNotes) bool {
	resp, err := client.GetBetaBuildLocalizations(ctx, buildID, asc.Limit[asc.BetaBuildLocalizationsOption](200))
	return err == nil && resp != nil && slices.ContainsFunc(resp.Data, func(localization asc.Resource[asc.BetaBuildLocalizationAttributes]) bool {
		return strings.EqualFold(strings.TrimSpace(localization.Attributes.Locale), item.Locale) &&
			strings.TrimSpace(localization.Attributes.WhatsNew) == item.Notes
	})
}

// TestNotesLanguagesError reports What to Test notes that are not known to be
// saved in every language. Unconfirmed languages were sent, but the answer was
// lost and a second read did not show the text. It unwraps to the first failure.
type TestNotesLanguagesError struct {
	Saved       []string
	Failed      []string
	Unconfirmed []string
	message     string
	cause       error
}

func (e *TestNotesLanguagesError) Error() string { return e.message }

func (e *TestNotesLanguagesError) Unwrap() error { return e.cause }

const testNotesDirRetryJSONHint JSONHint = "The build is in App Store Connect, but not every language's What to Test notes are known to be saved. Do not upload the build again. Find its ID with asc builds list --app APP_ID --version VERSION --build-number BUILD_NUMBER and verify its platform. Fix the cause, then write the notes with asc builds test-notes create --build-id BUILD_ID --from-dir NOTES_DIR."

// WithTestNotesDirRetry adds the command that writes the notes of dir to
// buildID again without another upload.
func WithTestNotesDirRetry(err error, buildID, dir string) error {
	command := fmt.Sprintf("%s builds test-notes create --build-id %s --from-dir %s", NextCommandPrefix(),
		ShellQuotePathOr(buildID, "BUILD_ID", runtime.GOOS), ShellQuotePathOr(dir, "NOTES_DIR", runtime.GOOS))
	return WithRecoveryHints(err, "Do not upload the build again. Fix the cause, then write the notes with: "+command, testNotesDirRetryJSONHint)
}
