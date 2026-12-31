package xcode

import (
	"context"
	"flag"
	"fmt"
	"runtime"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

var (
	xcodeCommandGOOS    = runtime.GOOS
	loadXCResultSummary = func(ctx context.Context, path string) (*localxcode.TestSummary, error) {
		if xcodeCommandGOOS != "darwin" {
			return nil, fmt.Errorf("xcode test junit is supported on macOS only; current platform is %s", xcodeCommandGOOS)
		}
		return localxcode.ReadTestResultSummary(ctx, path)
	}
)

// SetCommandGOOSForTesting replaces the host platform that macOS-only xcode
// commands check before running.
func SetCommandGOOSForTesting(goos string) func() {
	previous := xcodeCommandGOOS
	xcodeCommandGOOS = goos
	return func() { xcodeCommandGOOS = previous }
}

// SetXCResultSummaryLoaderForTesting replaces the xcresult reader. The restored
// loader still refuses non-macOS hosts.
func SetXCResultSummaryLoaderForTesting(fn func(context.Context, string) (*localxcode.TestSummary, error)) func() {
	previous := loadXCResultSummary
	if fn == nil {
		loadXCResultSummary = previous
	} else {
		loadXCResultSummary = fn
	}
	return func() { loadXCResultSummary = previous }
}

// XcodeTestJUnitCommand converts an existing .xcresult bundle to JUnit XML.
func newXcodeTestJUnitCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("xcode test junit", flag.ExitOnError)
	xcresult := fs.String("xcresult", "", "Path to an existing .xcresult bundle")
	reportFile := fs.String("report-file", "", "Path to write the JUnit XML report")
	allowFailures := fs.Bool("allow-failures", false, "Exit 0 even when the bundle contains failed tests")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "junit",
		ShortUsage: "asc xcode test junit --xcresult PATH --report-file PATH [flags]",
		ShortHelp:  "Convert an existing .xcresult bundle to JUnit XML.",
		LongHelp: `Convert an existing Xcode result bundle to JUnit XML without running tests.

The command reads the bundle with xcresulttool and writes the same report shape
as asc --report junit --report-file PATH xcode test. It does not call App Store
Connect.
The xcresulttool reads use the configured ASC timeout, defaulting to 30 seconds.
If aggregate summary loading succeeds but per-case enrichment fails, the command
fails closed and does not write a partial report.

When the bundle contains failed tests, the command writes the report and prints
its receipt, then exits 1, the same exit code as a failed asc xcode test run.
Pass --allow-failures to exit 0 whatever the bundle contains.

Examples:
  asc xcode test junit --xcresult ./Test.xcresult --report-file ./junit.xml --output json`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			bundlePath := osPath(d, strings.TrimSpace(*xcresult))
			reportPath := osPath(d, strings.TrimSpace(*reportFile))
			if bundlePath == "" {
				return d.RequiredFlagError("--xcresult", "xcode test junit: --xcresult is required")
			}
			if reportPath == "" {
				return d.RequiredFlagError("--report-file", "xcode test junit: --report-file is required")
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}
			readCtx, cancel := d.ResolvedTimeout(ctx, asc.DefaultTimeout)
			defer cancel()
			summary, err := loadXCResultSummary(readCtx, bundlePath)
			if err != nil {
				return fmt.Errorf("xcode test junit: %w", err)
			}
			var reportedFailures error
			if summary != nil && summary.Failed > 0 {
				reportedFailures = &localxcode.ReportedTestFailuresError{Failed: summary.Failed}
			}
			report := testResultJUnitReport(d, &localxcode.TestResult{
				Tests:            summary,
				ResultBundlePath: bundlePath,
				Success:          reportedFailures == nil,
				Action:           "junit",
			}, reportedFailures)
			report.Name = "asc xcode test junit"
			if err := report.Write(reportPath); err != nil {
				return fmt.Errorf("xcode test junit: %w", err)
			}
			receipt := junitReceipt(bundlePath, reportPath, report)
			if err := d.PrintOutput(receipt, *output.Output, *output.Pretty); err != nil {
				return err
			}
			failed := receipt.Failures
			if summary != nil {
				failed = max(failed, summary.Failed)
			}
			if failed == 0 || *allowFailures {
				return nil
			}
			fmt.Fprintf(d.IO.ErrOut, "Error: xcode test junit: %d failed test(s); report written to %s\n", failed, reportPath)
			return shared.NewStderrReportedError(xcodeCommandError("xcode test junit", &localxcode.ReportedTestFailuresError{Failed: failed}))
		},
	}
}

func junitReceipt(bundlePath, reportPath string, report *shared.JUnitReport) *asc.XcodeJUnitResult {
	result := &asc.XcodeJUnitResult{
		XCResult:   bundlePath,
		ReportFile: reportPath,
	}
	if report == nil {
		return result
	}
	for _, testCase := range report.Tests {
		result.Tests++
		if testCase.Skipped {
			result.Skipped++
			continue
		}
		if testCase.Failure != "" {
			result.Failures++
			continue
		}
		result.Passed++
	}
	return result
}
