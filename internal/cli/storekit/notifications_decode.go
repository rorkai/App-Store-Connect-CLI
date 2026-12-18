package storekit

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	storekitapi "github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
)

const maxSignedPayloadBytes = 1 << 20

func notificationsDecodeCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit notifications decode", flag.ExitOnError)
	signedPayload := fs.String("signed-payload", "", "signedPayload JWS, or the {\"signedPayload\":...} request body")
	file := fs.String("file", "", "File holding the signedPayload JWS or request body (- for stdin)")
	noVerify := fs.Bool("no-verify", false, "Decode WITHOUT verifying Apple's signature and certificate chain")
	output := d.BindOutputFlags(fs)
	return documentedLeafCommand(d, "decode", "asc storekit notifications decode (--signed-payload JWS | --file PATH) [flags]",
		"Verify and decode an App Store Server Notifications V2 signedPayload.",
		`Verify and decode the signedPayload that the App Store POSTs to your App Store
Server Notifications V2 URL. The command checks the ES256 signature and that the
x5c certificate chain leads to Apple Root CA - G3 with Apple's signing
extensions, at the payload's signedDate, then does the same for the nested
signedTransactionInfo, signedRenewalInfo, and signedAppTransactionInfo. It
works offline and needs no credentials.

JSON output reports verified, notificationType, subtype, environment, bundleId,
the decoded payload, and the decoded transaction, renewalInfo, and
appTransaction. Verification failure exits non-zero without output.
--no-verify decodes without checking signatures and reports verified false;
never grant entitlements from unverified output.

Examples:
  asc storekit notifications decode --file ./notification.json
  pbpaste | asc storekit notifications decode --file -
  asc storekit notifications decode --signed-payload "eyJhbGciOiJFUzI1NiIs..." --no-verify`, fs,
		func(ctx context.Context, args []string) error {
			if *signedPayload != "" && *file != "" {
				return shared.WithDiagnostic(d.InvalidUsageError("exactly one of --signed-payload or --file is required"), shared.DiagnosticConflictingInput, "--file")
			}
			if *signedPayload == "" && *file == "" {
				return d.MissingUsageError("exactly one of --signed-payload or --file is required")
			}
			input := *signedPayload
			if *file != "" {
				read, err := readSignedPayloadFile(d, *file)
				if err != nil {
					return fmt.Errorf("storekit notifications decode: %w", err)
				}
				input = read
			}
			token, err := signedPayloadToken(input)
			if err != nil {
				return fmt.Errorf("storekit notifications decode: %w", err)
			}
			var roots *x509.CertPool
			if !*noVerify {
				roots = storekitapi.AppleRootCertPool()
			}
			result, err := storekitapi.DecodeNotification(token, roots, d.Now())
			if err != nil {
				return fmt.Errorf("storekit notifications decode: %w", err)
			}
			if !result.Verified {
				fmt.Fprintln(d.IO.ErrOut, "Warning: decoded JWS payloads are not signature-verified")
			}
			return d.PrintOutput(result, *output.Output, *output.Pretty)
		})
}

func readSignedPayloadFile(d *shared.Deps, path string) (string, error) {
	var reader io.Reader
	if path == "-" {
		if d.IO.StdinTTY {
			return "", fmt.Errorf("stdin is a terminal; pipe the signedPayload to --file -")
		}
		reader = d.IO.In
	} else {
		file, err := shared.OpenExistingNoFollow(d.OSPath(path))
		if err != nil {
			return "", err
		}
		defer file.Close()
		reader = file
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxSignedPayloadBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxSignedPayloadBytes {
		return "", fmt.Errorf("signedPayload input exceeds %d bytes", maxSignedPayloadBytes)
	}
	return string(data), nil
}

// signedPayloadToken accepts a bare JWS or Apple's {"signedPayload": ...} body.
func signedPayloadToken(input string) (string, error) {
	trimmed := strings.TrimSpace(input)
	if !strings.HasPrefix(trimmed, "{") {
		if trimmed == "" {
			return "", fmt.Errorf("signedPayload is empty")
		}
		return trimmed, nil
	}
	var body struct {
		SignedPayload string `json:"signedPayload"`
	}
	if err := json.Unmarshal([]byte(trimmed), &body); err != nil {
		return "", fmt.Errorf("invalid JSON request body: %w", err)
	}
	if strings.TrimSpace(body.SignedPayload) == "" {
		return "", fmt.Errorf("request body has no signedPayload")
	}
	return strings.TrimSpace(body.SignedPayload), nil
}
