package shared

import (
	"flag"
	"os"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func FlagProvided(fs *flag.FlagSet, names ...string) bool {
	if fs == nil || len(names) == 0 {
		return false
	}
	provided := false
	fs.Visit(func(f *flag.Flag) {
		if slices.Contains(names, f.Name) {
			provided = true
		}
	})
	return provided
}

// RejectBlankFlags reports the first named flag that was given without a value,
// such as one fed by an unset shell variable, so a command does not run as if
// the flag had been left out. A list of only commas counts as blank.
func (d *Deps) RejectBlankFlags(fs *flag.FlagSet, names ...string) error {
	for _, name := range names {
		if FlagProvided(fs, name) && len(SplitCSV(fs.Lookup(name).Value.String())) == 0 {
			err := WithJSONRecoveryHint(d.InvalidUsageErrorf("--%s must not be empty", name), "Give the flag a value, or leave it out if you do not need it.")
			return WithDiagnostic(err, DiagnosticInvalidInput, "--"+name)
		}
	}
	return nil
}

func FirstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func ContainsFoldTrimmed(values []string, want string) bool {
	target := strings.TrimSpace(want)
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), target) {
			return true
		}
	}
	return false
}

func OpenValidatedImageFile(path string) (*os.File, os.FileInfo, error) {
	if err := asc.ValidateImageFile(path); err != nil {
		return nil, nil, err
	}
	file, err := OpenExistingNoFollow(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

func SanitizePathSegment(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	sanitized := strings.Trim(b.String(), " .")
	for strings.Contains(sanitized, "..") {
		sanitized = strings.ReplaceAll(sanitized, "..", "_")
	}
	if sanitized == "" || sanitized == "." || sanitized == ".." {
		return ""
	}
	return sanitized
}

func EncryptionDeclarationFieldsList() []string {
	return []string{
		"appDescription",
		"createdDate",
		"usesEncryption",
		"exempt",
		"containsProprietaryCryptography",
		"containsThirdPartyCryptography",
		"availableOnFrenchStore",
		"platform",
		"uploadedDate",
		"documentUrl",
		"documentName",
		"documentType",
		"appEncryptionDeclarationState",
		"codeValue",
		"app",
		"builds",
		"appEncryptionDeclarationDocument",
	}
}

func EncryptionDocumentFieldsList() []string {
	return []string{
		"fileSize",
		"fileName",
		"assetToken",
		"downloadUrl",
		"sourceFileChecksum",
		"uploadOperations",
		"assetDeliveryState",
	}
}

func EncryptionDeclarationIncludeList() []string {
	return []string{
		"app",
		"builds",
		"appEncryptionDeclarationDocument",
	}
}
