package xcode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

const (
	attachmentManifestName     = "manifest.json"
	maxAttachmentManifestBytes = 64 << 20
)

// TestAttachment is one file that `xcresulttool export attachments` wrote.
// Every name in it comes from the result bundle and is untrusted.
type TestAttachment struct {
	TestIdentifier        string   `json:"-"`
	TestIdentifierURL     string   `json:"-"`
	ExportedFileName      string   `json:"exportedFileName"`
	SuggestedName         string   `json:"suggestedHumanReadableName"`
	AssociatedWithFailure bool     `json:"isAssociatedWithFailure"`
	Timestamp             float64  `json:"timestamp"`
	ConfigurationName     string   `json:"configurationName"`
	DeviceName            string   `json:"deviceName"`
	DeviceID              string   `json:"deviceId"`
	RepetitionNumber      int      `json:"repetitionNumber"`
	Arguments             []string `json:"arguments"`
}

// ExportTestAttachments exports the attachments of an .xcresult bundle into
// the existing, private directory destination and returns their manifest.
func ExportTestAttachments(ctx context.Context, resultBundlePath string, destination rootfs.Root, testID string) ([]TestAttachment, error) {
	args := []string{"xcresulttool", "export", "attachments", "--path", resultBundlePath, "--output-path", destination.Path()}
	if testID != "" {
		args = append(args, "--test-id="+testID)
	}
	cmd, err := trustedXcodeCommand(ctx, "xcrun", args, nil)
	if err != nil {
		if isTrustedXcodeToolUnavailable(err, "xcrun") {
			return nil, &CommandFailureError{message: "xcrun not available; install Xcode and ensure the active developer directory is configured", err: err}
		}
		return nil, err
	}
	diagnostics := boundedXcresulttoolOutput{limit: maxXcresulttoolDiagnosticBytes}
	cmd.Stdout = io.Discard
	cmd.Stderr = &diagnostics
	if err := runXcodeCommand(cmd); err != nil {
		if ctxErr := contextError(ctx); ctxErr != nil {
			return nil, fmt.Errorf("xcresulttool export attachments: %w", errors.Join(ctxErr, err))
		}
		detail, _, _ := strings.Cut(string(diagnostics.Bytes()), "\nUsage:")
		if detail = strings.TrimSpace(strings.TrimPrefix(detail, "Error:")); detail == "" {
			detail = err.Error()
		}
		return nil, &CommandFailureError{message: "xcresulttool export attachments: " + detail, err: err}
	}
	data, err := destination.ReadFileLimited(attachmentManifestName, maxAttachmentManifestBytes)
	if err != nil {
		return nil, fmt.Errorf("read xcresulttool attachment manifest: %w", err)
	}
	var tests []struct {
		TestIdentifier    string           `json:"testIdentifier"`
		TestIdentifierURL string           `json:"testIdentifierURL"`
		Attachments       []TestAttachment `json:"attachments"`
	}
	if err := json.Unmarshal(data, &tests); err != nil {
		return nil, fmt.Errorf("decode xcresulttool attachment manifest: %w", err)
	}
	var attachments []TestAttachment
	for _, test := range tests {
		for _, attachment := range test.Attachments {
			attachment.TestIdentifier = test.TestIdentifier
			attachment.TestIdentifierURL = test.TestIdentifierURL
			attachments = append(attachments, attachment)
		}
	}
	return attachments, nil
}
