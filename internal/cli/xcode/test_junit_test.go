package xcode

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const junitSummaryFixture = `{
  "totalTestCount": 4,
  "passedTests": 1,
  "failedTests": 1,
  "skippedTests": 1,
  "expectedFailures": 1
}`

const junitCasesFixture = `{
  "testNodes": [
    {
      "nodeType": "Test Case",
      "nodeIdentifier": "DemoTests/Smoke/testPass",
      "name": "testPass",
      "result": "Passed"
    },
    {
      "nodeType": "Test Case",
      "nodeIdentifier": "DemoTests/Smoke/testFail",
      "name": "testFail",
      "result": "Failed",
      "children": [
        {"nodeType":"Expected Failure","name":"An anticipated issue in this test."},
        {"nodeType":"Failure Message","name":"expected true"}
      ]
    },
    {
      "nodeType": "Test Case",
      "nodeIdentifier": "ReasonTests/testSkippedFeature()",
      "name": "testSkippedFeature()",
      "result": "Skipped",
      "children": [{"nodeType":"Skip Message","name":"Test skipped - The fixture deliberately skips an unavailable feature."}]
    },
    {
      "nodeType": "Test Case",
      "nodeIdentifier": "ReasonTests/testExpectedFailure()",
      "name": "testExpectedFailure()",
      "result": "Expected Failure",
      "children": [{"nodeType":"Expected Failure","name":"The fixture tracks a known calculation discrepancy."}]
    }
  ]
}`

func TestXcodeTestJUnitWritesGoldenReportFromFixtureSummary(t *testing.T) {
	summary, err := localxcode.ParseTestResultSummary([]byte(junitSummaryFixture))
	if err != nil {
		t.Fatalf("parse summary: %v", err)
	}
	cases, err := localxcode.ParseTestResultCases([]byte(junitCasesFixture))
	if err != nil {
		t.Fatalf("parse cases: %v", err)
	}
	summary.Cases = cases
	reportFile := filepath.Join(t.TempDir(), "junit.xml")
	t.Cleanup(SetXCResultSummaryLoaderForTesting(func(ctx context.Context, _ string) (*localxcode.TestSummary, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("loader context has no deadline")
		}
		return summary, nil
	}))

	d := newXcodeTestDeps(nil)
	cmd := newXcodeTestJUnitCommand(d)
	if err := cmd.Parse([]string{"--xcresult", "Test.xcresult", "--report-file", reportFile, "--output", "json", "--allow-failures"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := cmd.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	data, err := os.ReadFile(reportFile)
	if err != nil {
		t.Fatal(err)
	}
	var suite struct {
		Name     string `xml:"name,attr"`
		Tests    int    `xml:"tests,attr"`
		Failures int    `xml:"failures,attr"`
		Skipped  int    `xml:"skipped,attr"`
		Cases    []struct {
			Name    string `xml:"name,attr"`
			Failure *struct {
				Message string `xml:"message,attr"`
			} `xml:"failure"`
			Skipped *struct {
				Message string `xml:"message,attr"`
			} `xml:"skipped"`
			SystemOut string `xml:"system-out"`
		} `xml:"testcase"`
	}
	if err := xml.Unmarshal(data, &suite); err != nil {
		t.Fatalf("decode junit: %v\n%s", err, data)
	}
	if suite.Name != "asc xcode test junit" || suite.Tests != 4 || suite.Failures != 1 || suite.Skipped != 1 || len(suite.Cases) != 4 {
		t.Fatalf("unexpected junit suite: %s", data)
	}
	wantMessages := map[string]string{
		"testPass": "", "testFail": "expected true",
		"testSkippedFeature()":  "Test skipped - The fixture deliberately skips an unavailable feature.",
		"testExpectedFailure()": "Expected failure: The fixture tracks a known calculation discrepancy.",
	}
	for _, testCase := range suite.Cases {
		want, ok := wantMessages[testCase.Name]
		if !ok {
			t.Fatalf("unexpected testcase %q: %s", testCase.Name, data)
		}
		delete(wantMessages, testCase.Name)
		if (testCase.Failure != nil) != (testCase.Name == "testFail") || (testCase.Skipped != nil) != (testCase.Name == "testSkippedFeature()") {
			t.Errorf("testcase %q status lost: %s", testCase.Name, data)
		}
		message := testCase.SystemOut
		if testCase.Failure != nil {
			message = testCase.Failure.Message
		} else if testCase.Skipped != nil {
			message = testCase.Skipped.Message
		}
		if message != want {
			t.Errorf("testcase %q message = %q, want %q", testCase.Name, message, want)
		}
	}
}

const junitVariantSummaryFixture = `{
  "totalTestCount": 5,
  "passedTests": 2,
  "failedTests": 3,
  "skippedTests": 0,
  "expectedFailures": 0
}`

// Trimmed from a merged two-device result bundle run with retries enabled.
const junitVariantCasesFixture = `{
  "testNodes": [{
    "nodeType": "Test Plan",
    "name": "DemoKit",
    "result": "Failed",
    "children": [{
      "nodeType": "Unit test bundle",
      "name": "DemoKitTests",
      "result": "Failed",
      "children": [
        {"nodeType": "Test Case", "nodeIdentifier": "greetsByName()", "name": "greetsByName()", "result": "Passed", "children": [
          {"nodeType": "Device", "name": "iPhone 18 Pro", "result": "Passed"},
          {"nodeType": "Device", "name": "My Mac", "result": "Passed"}
        ]},
        {"nodeType": "Test Case", "nodeIdentifier": "failsOnlyOnPhone()", "name": "failsOnlyOnPhone()", "result": "Failed", "children": [
          {"nodeType": "Device", "name": "iPhone 18 Pro", "result": "Failed", "children": [
            {"nodeType": "Repetition", "name": "First Run", "result": "Failed", "children": [
              {"nodeType": "Failure Message", "name": "Expectation failed: fails on iPhone only"}
            ]},
            {"nodeType": "Repetition", "name": "Retry 1", "result": "Failed", "children": [
              {"nodeType": "Failure Message", "name": "Expectation failed: fails on iPhone only"}
            ]}
          ]},
          {"nodeType": "Device", "name": "My Mac", "result": "Passed"}
        ]},
        {"nodeType": "Test Case", "nodeIdentifier": "parameterised(value:)", "name": "parameterised(value:)", "result": "Failed", "children": [
          {"nodeType": "Device", "name": "iPhone 18 Pro", "result": "Failed", "children": [
            {"nodeType": "Arguments", "name": "1", "result": "Passed"},
            {"nodeType": "Arguments", "name": "2", "result": "Failed", "children": [
              {"nodeType": "Repetition", "name": "First Run", "result": "Failed", "children": [
                {"nodeType": "Failure Message", "name": "Expectation failed: value != 2"}
              ]}
            ]},
            {"nodeType": "Arguments", "name": "3", "result": "Passed"}
          ]},
          {"nodeType": "Device", "name": "My Mac", "result": "Failed", "children": [
            {"nodeType": "Arguments", "name": "1", "result": "Passed"},
            {"nodeType": "Arguments", "name": "2", "result": "Failed", "children": [
              {"nodeType": "Repetition", "name": "First Run", "result": "Failed", "children": [
                {"nodeType": "Failure Message", "name": "Expectation failed: value != 2"}
              ]}
            ]},
            {"nodeType": "Arguments", "name": "3", "result": "Passed"}
          ]}
        ]},
        {"nodeType": "Test Case", "nodeIdentifier": "withCaseMessage()", "name": "withCaseMessage()", "result": "Failed", "message": "case failed", "children": [
          {"nodeType": "Device", "name": "iPhone 18 Pro", "result": "Failed", "children": [
            {"nodeType": "Failure Message", "name": "Expectation failed: case on iPhone"}
          ]}
        ]},
        {"nodeType": "Test Suite", "name": "FlakyTests", "result": "Passed", "children": [
          {"nodeType": "Test Case", "nodeIdentifier": "FlakyTests/testPassesOnSecondAttempt()", "name": "testPassesOnSecondAttempt()", "result": "Passed", "children": [
            {"nodeType": "Device", "name": "iPhone 18 Pro", "result": "Passed", "children": [
              {"nodeType": "Repetition", "name": "First Run", "result": "Failed", "children": [
                {"nodeType": "Failure Message", "name": "failed - first attempt fails"}
              ]},
              {"nodeType": "Repetition", "name": "Retry 1", "result": "Passed"}
            ]}
          ]}
        ]}
      ]
    }]
  }]
}`

func TestXcodeTestJUnitAttributesFailuresToVariants(t *testing.T) {
	summary, err := localxcode.ParseTestResultSummary([]byte(junitVariantSummaryFixture))
	if err != nil {
		t.Fatalf("parse summary: %v", err)
	}
	cases, err := localxcode.ParseTestResultCases([]byte(junitVariantCasesFixture))
	if err != nil {
		t.Fatalf("parse cases: %v", err)
	}
	summary.Cases = cases
	reportFile := filepath.Join(t.TempDir(), "junit.xml")
	t.Cleanup(SetXCResultSummaryLoaderForTesting(func(context.Context, string) (*localxcode.TestSummary, error) {
		return summary, nil
	}))

	d := newXcodeTestDeps(nil)
	cmd := newXcodeTestJUnitCommand(d)
	if err := cmd.Parse([]string{"--xcresult", "Test.xcresult", "--report-file", reportFile, "--output", "json", "--allow-failures"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := cmd.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	data, err := os.ReadFile(reportFile)
	if err != nil {
		t.Fatal(err)
	}
	var suite struct {
		Tests     int `xml:"tests,attr"`
		Failures  int `xml:"failures,attr"`
		TestCases []struct {
			Name    string `xml:"name,attr"`
			Failure *struct {
				Message string `xml:"message,attr"`
			} `xml:"failure"`
		} `xml:"testcase"`
	}
	if err := xml.Unmarshal(data, &suite); err != nil {
		t.Fatalf("decode junit: %v\n%s", err, data)
	}
	if suite.Tests != 5 || suite.Failures != 3 {
		t.Fatalf("tests=%d failures=%d, want 5 and 3:\n%s", suite.Tests, suite.Failures, data)
	}
	want := map[string]string{
		"greetsByName()": "",
		"failsOnlyOnPhone()": "iPhone 18 Pro, First Run: Expectation failed: fails on iPhone only\n" +
			"iPhone 18 Pro, Retry 1: Expectation failed: fails on iPhone only",
		"parameterised(value:)": "iPhone 18 Pro, argument '2', First Run: Expectation failed: value != 2\n" +
			"My Mac, argument '2', First Run: Expectation failed: value != 2",
		"withCaseMessage()":           "iPhone 18 Pro: Expectation failed: case on iPhone",
		"testPassesOnSecondAttempt()": "",
	}
	for _, testCase := range suite.TestCases {
		wantMessage, ok := want[testCase.Name]
		if !ok {
			t.Fatalf("unexpected testcase %q:\n%s", testCase.Name, data)
		}
		gotMessage := ""
		if testCase.Failure != nil {
			gotMessage = testCase.Failure.Message
		}
		if (testCase.Failure != nil) != (wantMessage != "") || gotMessage != wantMessage {
			t.Errorf("testcase %q failure = %q, want %q", testCase.Name, gotMessage, wantMessage)
		}
	}
}

// Trimmed from `xcresulttool get test-results tests` on Xcode 27.3 for a
// package with an XCTest class and a nested Swift Testing suite, plus a case
// whose first failure has no sourceLocation.
const junitSourceLocationCasesFixture = `{
  "testNodes": [{
    "nodeType": "Test Plan", "name": "Lib-Package", "result": "Failed",
    "children": [{
      "nodeType": "Unit test bundle", "name": "LibTests", "result": "Failed",
      "children": [
        {"nodeType": "Test Suite", "name": "XCLibTests", "result": "Failed", "children": [
          {"nodeType": "Test Case", "nodeIdentifier": "XCLibTests/testFails()", "name": "testFails()", "result": "Failed", "durationInSeconds": 0.31, "children": [
            {"nodeType": "Failure Message", "name": "XCTAssertEqual failed: (\"1\") is not equal to (\"2\") - xc mismatch", "sourceLocation": {"filePath": "/tmp/Pkg/Tests/LibTests/LibTests.swift", "lineNumber": 5}}
          ]},
          {"nodeType": "Test Case", "nodeIdentifier": "XCLibTests/testUnlocatedFirst()", "name": "testUnlocatedFirst()", "result": "Failed", "durationInSeconds": 0.02, "children": [
            {"nodeType": "Failure Message", "name": "first failure without location"},
            {"nodeType": "Failure Message", "name": "second failure", "sourceLocation": {"filePath": "/tmp/Pkg/Tests/LibTests/LibTests.swift", "lineNumber": 9}}
          ]}
        ]},
        {"nodeType": "Test Suite", "name": "Outer", "result": "Failed", "children": [
          {"nodeType": "Test Suite", "name": "Inner", "result": "Failed", "children": [
            {"nodeType": "Test Case", "nodeIdentifier": "Outer/Inner/nested()", "name": "nested()", "result": "Failed", "durationInSeconds": 0.0008, "children": [
              {"nodeType": "Failure Message", "name": "Expectation failed: one() == 3\none() → 1", "sourceLocation": {"filePath": "/tmp/Pkg/Tests/LibTests/LibTests.swift", "lineNumber": 7}}
            ]}
          ]}
        ]}
      ]
    }]
  }]
}`

func TestXcodeTestJUnitReportsFailureLocationAndNestedSuite(t *testing.T) {
	cases, err := localxcode.ParseTestResultCases([]byte(junitSourceLocationCasesFixture))
	if err != nil {
		t.Fatalf("parse cases: %v", err)
	}
	summary := &localxcode.TestSummary{Total: 3, Failed: 3, Cases: cases}
	reportFile := filepath.Join(t.TempDir(), "junit.xml")
	t.Cleanup(SetXCResultSummaryLoaderForTesting(func(context.Context, string) (*localxcode.TestSummary, error) {
		return summary, nil
	}))

	d := newXcodeTestDeps(nil)
	cmd := newXcodeTestJUnitCommand(d)
	if err := cmd.Parse([]string{"--xcresult", "Test.xcresult", "--report-file", reportFile, "--output", "json", "--allow-failures"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := cmd.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	data, err := os.ReadFile(reportFile)
	if err != nil {
		t.Fatal(err)
	}
	type failure struct {
		Message string `xml:"message,attr"`
		File    string `xml:"file,attr"`
		Line    string `xml:"line,attr"`
	}
	type testCase struct {
		Name      string   `xml:"name,attr"`
		Classname string   `xml:"classname,attr"`
		Failure   *failure `xml:"failure"`
	}
	var suite struct {
		TestCases []testCase `xml:"testcase"`
	}
	if err := xml.Unmarshal(data, &suite); err != nil {
		t.Fatalf("decode junit: %v\n%s", err, data)
	}
	const file = "/tmp/Pkg/Tests/LibTests/LibTests.swift"
	want := []testCase{
		{Name: "testFails()", Classname: "XCLibTests", Failure: &failure{Message: `XCTAssertEqual failed: ("1") is not equal to ("2") - xc mismatch`, File: file, Line: "5"}},
		{Name: "testUnlocatedFirst()", Classname: "XCLibTests", Failure: &failure{Message: "first failure without location"}},
		{Name: "nested()", Classname: "Outer.Inner", Failure: &failure{Message: "Expectation failed: one() == 3\none() → 1", File: file, Line: "7"}},
	}
	if len(suite.TestCases) != len(want) {
		t.Fatalf("got %d testcases, want %d:\n%s", len(suite.TestCases), len(want), data)
	}
	for i, got := range suite.TestCases {
		if got.Name != want[i].Name || got.Classname != want[i].Classname || got.Failure == nil || *got.Failure != *want[i].Failure {
			t.Errorf("testcase %d = %+v %+v, want %+v %+v", i, got, got.Failure, want[i], want[i].Failure)
		}
	}
}

func TestXcodeTestJUnitFailsClosedWhenCaseEnrichmentFails(t *testing.T) {
	reportFile := filepath.Join(t.TempDir(), "junit.xml")
	t.Cleanup(SetXCResultSummaryLoaderForTesting(func(ctx context.Context, _ string) (*localxcode.TestSummary, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("loader context has no deadline")
		}
		return &localxcode.TestSummary{
			Total:  1,
			Passed: 1,
		}, errors.New("case enrichment unavailable")
	}))

	d := newXcodeTestDeps(nil)
	cmd := newXcodeTestJUnitCommand(d)
	if err := cmd.Parse([]string{"--xcresult", "Test.xcresult", "--report-file", reportFile, "--output", "json"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	err := cmd.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "case enrichment unavailable") {
		t.Fatalf("run error = %v, want case-enrichment failure", err)
	}
	if _, statErr := os.Stat(reportFile); !os.IsNotExist(statErr) {
		t.Fatalf("report stat error = %v, want no report after failed enrichment", statErr)
	}
}

func TestXcodeTestJUnitRequiresPathsBeforeLoading(t *testing.T) {
	called := false
	t.Cleanup(SetXCResultSummaryLoaderForTesting(func(context.Context, string) (*localxcode.TestSummary, error) {
		called = true
		return nil, nil
	}))
	d := newXcodeTestDeps(nil)
	cmd := newXcodeTestJUnitCommand(d)
	cmd.FlagSet.SetOutput(ioDiscard(t))
	if err := cmd.Parse([]string{"--output", "json"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	err := cmd.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "--xcresult is required") {
		t.Fatalf("error = %v", err)
	}
	if called {
		t.Fatal("loader ran before usage validation")
	}
}

func TestXcodeTestDestinationsParsesFixtureAndFiltersUnavailable(t *testing.T) {
	var calls int
	t.Cleanup(SetSimulatorListLoaderForTesting(func(ctx context.Context) ([]byte, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("loader context has no deadline")
		}
		calls++
		return []byte(`{
		  "runtimes": [
		    {"identifier":"com.apple.CoreSimulator.SimRuntime.iOS-27-1","version":"27.1"},
		    {"identifier":"com.apple.CoreSimulator.SimRuntime.iOS-27-2-iPhone19-4","version":"27.2"}
		  ],
		  "devices": {
		    "com.apple.CoreSimulator.SimRuntime.iOS-27-2-iPhone19-4": [
		      {"udid":"11111111-1111-1111-1111-111111111111","name":"iPhone 16","state":"Shutdown","isAvailable":true},
		      {"udid":"22222222-2222-2222-2222-222222222222","name":"iPhone 16 Unavailable","state":"Shutdown","isAvailable":false}
		    ],
		    "com.apple.CoreSimulator.SimRuntime.iOS-18-2": [
		      {"udid":"44444444-4444-4444-4444-444444444444","name":"iPhone 16 Legacy","state":"Shutdown","isAvailable":true}
		    ],
		    "com.apple.CoreSimulator.SimRuntime.xrOS-2-1": [
		      {"udid":"33333333-3333-3333-3333-333333333333","name":"Apple Vision Pro","state":"Shutdown","isAvailable":true}
		    ]
		  }
		}`), nil
	}))
	d := newXcodeTestDeps(nil)
	cmd := newXcodeTestDestinationsCommand(d)
	if err := cmd.Parse([]string{"--platform", "iOS", "--available-only", "--output", "json"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	stdout := captureTestDestinations(t, d, cmd)
	if calls != 1 {
		t.Fatalf("simctl calls = %d", calls)
	}
	if !strings.Contains(stdout, `platform=iOS Simulator,id=11111111-1111-1111-1111-111111111111`) {
		t.Fatalf("stdout = %s", stdout)
	}
	if strings.Contains(stdout, "22222222") || strings.Contains(stdout, "visionOS") || strings.Contains(stdout, "platform=macOS") {
		t.Fatalf("filtered destinations leaked: %s", stdout)
	}
	var result asc.XcodeTestDestinationsResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("decode destinations: %v\n%s", err, stdout)
	}
	wantVersions := map[string]string{
		"11111111-1111-1111-1111-111111111111": "27.2",
		"44444444-4444-4444-4444-444444444444": "18.2",
	}
	if len(result.Destinations) != len(wantVersions) {
		t.Fatalf("destinations = %+v, want %d", result.Destinations, len(wantVersions))
	}
	for _, destination := range result.Destinations {
		if want := wantVersions[destination.UDID]; destination.Runtime != want {
			t.Errorf("destination %s runtime = %q, want %q", destination.UDID, destination.Runtime, want)
		}
	}
}

func TestXcodeTestDestinationsMacDoesNotCallSimctl(t *testing.T) {
	previous := xcodeCommandGOOS
	xcodeCommandGOOS = "darwin"
	t.Cleanup(func() { xcodeCommandGOOS = previous })
	t.Cleanup(SetSimulatorListLoaderForTesting(func(context.Context) ([]byte, error) {
		t.Fatal("simctl should not run for --platform macOS")
		return nil, nil
	}))
	d := newXcodeTestDeps(nil)
	cmd := newXcodeTestDestinationsCommand(d)
	if err := cmd.Parse([]string{"--platform", "macOS", "--output", "json"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	stdout := captureTestDestinations(t, d, cmd)
	if !strings.Contains(stdout, `"destinationString":"platform=macOS"`) {
		t.Fatalf("stdout = %s", stdout)
	}
}

func TestXcodeTestDestinationsMacRefusesNonDarwinBeforeSimctl(t *testing.T) {
	previous := xcodeCommandGOOS
	xcodeCommandGOOS = "linux"
	t.Cleanup(func() { xcodeCommandGOOS = previous })
	t.Cleanup(SetSimulatorListLoaderForTesting(func(context.Context) ([]byte, error) {
		t.Fatal("simctl should not run on a non-macOS host")
		return nil, nil
	}))
	d := newXcodeTestDeps(nil)
	cmd := newXcodeTestDestinationsCommand(d)
	if err := cmd.Parse([]string{"--platform", "macOS", "--output", "json"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	err := cmd.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "supported on macOS only") {
		t.Fatalf("error = %v", err)
	}
}

func TestXcodeTestDestinationsRejectsUnknownPlatformBeforeSimctl(t *testing.T) {
	t.Cleanup(SetSimulatorListLoaderForTesting(func(context.Context) ([]byte, error) {
		t.Fatal("simctl should not run for a usage error")
		return nil, nil
	}))
	d := newXcodeTestDeps(nil)
	cmd := newXcodeTestDestinationsCommand(d)
	cmd.FlagSet.SetOutput(ioDiscard(t))
	if err := cmd.Parse([]string{"--platform", "android"}); err != nil {
		if !strings.Contains(err.Error(), "--platform must be one of") {
			t.Fatalf("parse error = %v", err)
		}
		return
	}
	err := cmd.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "--platform must be one of") {
		t.Fatalf("error = %v", err)
	}
}

func TestXcodeTestJUnitRefusesNonDarwinBeforeLoaderWhenUnset(t *testing.T) {
	previous := xcodeCommandGOOS
	xcodeCommandGOOS = "linux"
	t.Cleanup(func() { xcodeCommandGOOS = previous })
	d := newXcodeTestDeps(nil)
	cmd := newXcodeTestJUnitCommand(d)
	if err := cmd.Parse([]string{"--xcresult", "Test.xcresult", "--report-file", filepath.Join(t.TempDir(), "junit.xml")}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	err := cmd.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "supported on macOS only") {
		t.Fatalf("error = %v", err)
	}
}

func TestClassifyXcodeLocalFailureHandlesNotFoundAndReportedTestFailures(t *testing.T) {
	notFoundErr := classifyXcodeLocalFailure(&localxcode.InputPathNotFoundError{
		Flag: "--workspace",
		Err:  os.ErrNotExist,
	})
	if !shared.IsValidationError(notFoundErr) {
		t.Fatalf("notFoundErr = %v, want validation error", notFoundErr)
	}
	diag, ok := shared.DiagnosticFromError(notFoundErr)
	if !ok || diag.Code != shared.DiagnosticFileNotFound || diag.Parameter != "--workspace" {
		t.Fatalf("notFound diagnostic = %+v (ok=%v), want file_not_found for --workspace", diag, ok)
	}

	reportedErr := classifyXcodeLocalFailure(&localxcode.ReportedTestFailuresError{Failed: 2})
	if !shared.IsValidationError(reportedErr) {
		t.Fatalf("reportedErr = %v, want validation error", reportedErr)
	}
	diag, ok = shared.DiagnosticFromError(reportedErr)
	if !ok || diag.Code != shared.DiagnosticDependencyFailed {
		t.Fatalf("reported diagnostic = %+v (ok=%v), want dependency_failed", diag, ok)
	}
}

func TestXcodeTestJUnitClassifiesReportedFailures(t *testing.T) {
	reportFile := filepath.Join(t.TempDir(), "junit.xml")
	t.Cleanup(SetXCResultSummaryLoaderForTesting(func(context.Context, string) (*localxcode.TestSummary, error) {
		return &localxcode.TestSummary{Total: 1, Failed: 1}, nil
	}))
	d := newXcodeTestDeps(nil)
	cmd := newXcodeTestJUnitCommand(d)
	if err := cmd.Parse([]string{"--xcresult", "Test.xcresult", "--report-file", reportFile, "--output", "json"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	err := cmd.Run(context.Background())
	if err == nil {
		t.Fatal("Run() error = nil, want classified failure")
	}
	if !shared.IsValidationError(err) {
		t.Fatalf("Run() error = %v, want validation error", err)
	}
	diag, ok := shared.DiagnosticFromError(err)
	if !ok || diag.Code != shared.DiagnosticDependencyFailed {
		t.Fatalf("diagnostic = %+v (ok=%v), want dependency_failed", diag, ok)
	}
}

func captureTestDestinations(t *testing.T, d *shared.Deps, cmd interface {
	Run(context.Context) error
},
) string {
	t.Helper()
	runErr := cmd.Run(context.Background())
	stdout, _ := depsOutput(d)
	if runErr != nil {
		t.Fatalf("run: %v\nstdout: %s", runErr, stdout)
	}
	return stdout
}

func ioDiscard(t *testing.T) *os.File {
	t.Helper()
	file, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	return file
}
