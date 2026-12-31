package shared

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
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
	normalization, err := NormalizeTestNotes(text)
	if err != nil {
		return TestNotesNormalization{}, err
	}
	if length := utf8.RuneCountInString(normalization.Notes); length > validation.LimitWhatsNew {
		return TestNotesNormalization{}, fmt.Errorf("the notes have %d characters, and the limit is %d", length, validation.LimitWhatsNew)
	}
	return normalization, nil
}

// UpsertTestNotes writes the What to Test notes of every language to buildID.
// A failed language does not stop the others. The error then names the
// languages that were saved and those that were not, with each reason.
// Languages that already have the same text are not written again.
func UpsertTestNotes(ctx context.Context, client *asc.Client, buildID string, notes []LocalizedTestNotes, opts UpsertBetaBuildLocalizationOptions) (*asc.BetaBuildLocalizationsResponse, error) {
	result := &asc.BetaBuildLocalizationsResponse{Data: []asc.Resource[asc.BetaBuildLocalizationAttributes]{}}
	var saved, failed, reasons []string
	var cause error
	for _, item := range notes {
		resp, err := UpsertBetaBuildLocalization(ctx, client, buildID, item.Locale, item.Notes, opts)
		if err != nil {
			failed = append(failed, item.Locale)
			reasons = append(reasons, item.Locale+": "+redactTestNotes(asc.SanitizeTerminalText(err.Error()), item.Notes))
			if cause == nil {
				cause = err
			}
			continue
		}
		saved = append(saved, item.Locale)
		result.Data = append(result.Data, resp.Data)
	}
	if cause == nil {
		return result, nil
	}
	savedText := "none"
	if len(saved) > 0 {
		savedText = strings.Join(saved, ", ")
	}
	message := fmt.Sprintf("What to Test notes for build %q were not saved for every language. Not saved: %s. Saved: %s. Reasons: %s",
		SanitizeTerminal(buildID), strings.Join(failed, ", "), savedText, strings.Join(reasons, "; "))
	return result, &TestNotesLanguagesError{Saved: saved, Failed: failed, message: message, cause: cause}
}

// TestNotesLanguagesError reports What to Test notes that were not saved in
// every language. It unwraps to the first failure.
type TestNotesLanguagesError struct {
	Saved   []string
	Failed  []string
	message string
	cause   error
}

func (e *TestNotesLanguagesError) Error() string { return e.message }

func (e *TestNotesLanguagesError) Unwrap() error { return e.cause }

const testNotesDirRetryJSONHint JSONHint = "The build is in App Store Connect, but not every language's What to Test notes were saved. Do not upload the build again. Fix the cause, then write the notes with asc builds test-notes create --build-id BUILD_ID --from-dir NOTES_DIR."

// WithTestNotesDirRetry adds the command that writes the notes of dir to an
// uploaded build again without uploading it.
func WithTestNotesDirRetry(err error, buildID, dir string) error {
	command := "asc builds test-notes create --build-id BUILD_ID --from-dir NOTES_DIR"
	quotedID, idOK := ShellQuote(buildID)
	quotedDir, dirOK := ShellQuote(dir)
	if idOK && dirOK {
		command = fmt.Sprintf("%s builds test-notes create --build-id %s --from-dir %s", NextCommandPrefix(), quotedID, quotedDir)
	}
	return WithRecoveryHints(err, "Do not upload the build again. Fix the cause, then run: "+command, testNotesDirRetryJSONHint)
}
