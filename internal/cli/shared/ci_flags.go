package shared

import (
	"flag"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

// CI report format types
const (
	ReportFormatJUnit = "junit"
)

var (
	reportFormat string
	reportFile   string
	junitReport  *JUnitReport
)

// BindCIFlags registers CI-related flags for report output.
// These are separate from BindRootFlags to keep CI concerns isolated.
func BindCIFlags(fs *flag.FlagSet) {
	fs.StringVar(&reportFormat, "report", "", "Report format for CI output (e.g., junit)")
	fs.StringVar(&reportFile, "report-file", "", "Path to write CI report file")
	AllowBlankFlags(fs, "report", "report-file")
}

// ValidateReportFlags validates the CI report flags and returns an error if invalid.
func ValidateReportFlags() error {
	if reportFormat != "" && reportFormat != ReportFormatJUnit {
		return fmt.Errorf("--report must be %q if specified, got %q", ReportFormatJUnit, reportFormat)
	}
	if reportFormat == ReportFormatJUnit && strings.TrimSpace(reportFile) == "" {
		return fmt.Errorf("--report-file is %w when --report is specified", inputerror.ErrRequired)
	}
	if reportFile != "" && reportFormat == "" {
		return fmt.Errorf("--report is %w when --report-file is specified", inputerror.ErrRequired)
	}
	return nil
}

// ReportFormat returns the configured report format.
func ReportFormat() string {
	return reportFormat
}

// ReportFile returns the configured report file path.
func ReportFile() string {
	return reportFile
}

// SetReportFormat sets the report format (for testing).
func SetReportFormat(format string) {
	reportFormat = format
}

// SetReportFile sets the report file path (for testing).
func SetReportFile(path string) {
	reportFile = path
}

// SetJUnitReport registers a command-produced JUnit report for the current
// invocation. The root runner consumes it after the command returns so
// command-specific reports can coexist with the generic command report.
func SetJUnitReport(report *JUnitReport) {
	junitReport = report
}

// ConsumeJUnitReport returns and clears the command-produced JUnit report.
func ConsumeJUnitReport() *JUnitReport {
	report := junitReport
	junitReport = nil
	return report
}
