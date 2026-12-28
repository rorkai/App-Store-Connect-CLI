package publish

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

func TestPublishAnswersExportComplianceOnlyWhenUnanswered(t *testing.T) {
	yes, no := true, false
	for _, command := range []struct {
		name string
		new  func(*shared.Deps) *ffcli.Command
		args []string
	}{
		{"testflight", newPublishTestFlightCommand, []string{"--group", "External"}},
		{"appstore", newPublishAppStoreCommand, nil},
	} {
		for _, tc := range []struct {
			name      string
			current   *bool
			late      *bool  // the build's own answer, readable only after VALID
			betaState string // fixed TestFlight state; "404" for a build without a record
			args      []string
			wantPatch string
			wantErr   string
		}{
			{name: "no flag", args: []string{"--wait"}},
			{name: "false on an unanswered build", args: []string{"--uses-non-exempt-encryption", "false"}, wantPatch: `{"data":{"type":"builds","id":"build-123","attributes":{"usesNonExemptEncryption":false}}}`},
			{name: "true on an unanswered build", args: []string{"--uses-non-exempt-encryption", "true"}, wantPatch: `{"data":{"type":"builds","id":"build-123","attributes":{"usesNonExemptEncryption":true}}}`},
			{name: "own answer arrives after processing", late: &yes, args: []string{"--uses-non-exempt-encryption", "false"}, wantErr: `build "build-123" already has usesNonExemptEncryption=true, not the requested false`},
			{name: "no TestFlight record", betaState: "404", args: []string{"--uses-non-exempt-encryption", "false"}, wantPatch: `{"data":{"type":"builds","id":"build-123","attributes":{"usesNonExemptEncryption":false}}}`},
			{name: "TestFlight never ready", betaState: "PROCESSING", args: []string{"--uses-non-exempt-encryption", "false"}, wantErr: `TestFlight is still preparing build "build-123"`},
			{name: "same answer", current: &no, args: []string{"--uses-non-exempt-encryption", "false"}},
			{name: "opposite answer", current: &yes, args: []string{"--uses-non-exempt-encryption", "false"}, wantErr: `build "build-123" already has usesNonExemptEncryption=true, not the requested false`},
		} {
			t.Run(command.name+"/"+tc.name, func(t *testing.T) {
				stubPublishCommandSeams(t)
				stubPublishIPAUpload(asc.BuildProcessingStateProcessing)
				waits := 0
				waitForPublishBuildProcessingFn = func(*shared.Deps, context.Context, *asc.Client, string, string, time.Duration) (*asc.BuildResponse, error) {
					waits++
					build := publishUploadOnlyResult("1.2.3", "42", asc.BuildProcessingStateValid).Build
					build.Data.Attributes.UsesNonExemptEncryption = tc.current
					return build, nil
				}
				t.Cleanup(SetJournalRootForTest(t.TempDir()))
				patch, attached, patchedLate := "", false, false
				staleStates, settled := 1, false
				swapTransport(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
					switch req.Method + " " + req.URL.Path {
					case "PATCH /v1/builds/build-123":
						body, err := io.ReadAll(req.Body)
						patch, patchedLate = strings.TrimSpace(string(body)), attached
						if err != nil {
							return nil, err
						}
						return publishCommandJSONResponse(http.StatusOK, `{"data":{"type":"builds","id":"build-123","attributes":{"version":"42","processingState":"VALID"}}}`)
					case "GET /v1/builds/build-123":
						return publishCommandJSONResponse(http.StatusOK, fmt.Sprintf(`{"data":{"type":"builds","id":"build-123","attributes":{"version":"42","processingState":"VALID"%s}}}`, usesNonExemptEncryptionField(tc.late)))
					case "GET /v1/builds/build-123/buildBetaDetail":
						if tc.betaState == "404" {
							return publishCommandJSONResponse(http.StatusNotFound, publishNotFoundBody)
						}
						state := "MISSING_EXPORT_COMPLIANCE"
						if tc.betaState != "" {
							state = tc.betaState
						} else if patch != "" {
							if staleStates == 0 {
								state, settled = "READY_FOR_BETA_SUBMISSION", true
							}
							staleStates--
						}
						return publishCommandJSONResponse(http.StatusOK, `{"data":{"type":"buildBetaDetails","id":"build-123","attributes":{"externalBuildState":"`+state+`"}}}`)
					case "GET /v1/builds/build-123/app":
						return publishCommandJSONResponse(http.StatusOK, `{"data":{"type":"apps","id":"app-123"}}`)
					case "GET /v1/apps/app-123/betaGroups":
						return publishCommandJSONResponse(http.StatusOK, publishListExternalBetaGroups.body)
					case "POST /v1/builds/build-123/relationships/betaGroups":
						attached = true
						if strings.Contains(patch, "false") && !settled && tc.betaState == "" {
							t.Error("groups were assigned while the build was still MISSING_EXPORT_COMPLIANCE")
						}
						return publishCommandJSONResponse(http.StatusNoContent, "")
					case "GET /v1/apps/app-123/appStoreVersions":
						return publishCommandJSONResponse(http.StatusOK, publishAttachToPreparedVersion[0].body)
					case "GET /v1/appStoreVersions/version-1/build":
						return publishCommandJSONResponse(http.StatusNotFound, publishNotFoundBody)
					case "PATCH /v1/appStoreVersions/version-1/relationships/build":
						attached = true
						return publishCommandJSONResponse(http.StatusNoContent, "")
					}
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
					return nil, errors.New("unexpected request")
				}))

				args := append([]string{"--app", "app-123", "--ipa", writePublishIPA(t, "iPhoneOS"), "--version", "1.2.3", "--build-number", "42", "--output", "json", "--poll-interval", "1m"}, command.args...)
				stdout, _, err := runPublishCommandOnFakeClock(t, command.new, append(args, tc.args...))
				if waits != 1 || patch != tc.wantPatch || patchedLate {
					t.Fatalf("waits = %d, PATCH body = %q, sent after the build was attached = %t; want one wait and %q first", waits, patch, patchedLate, tc.wantPatch)
				}
				if tc.wantErr != "" {
					hinted, ok := errors.AsType[*shared.HintedError](err)
					if command.name == "testflight" && (!ok || !strings.Contains(hinted.Hint, "asc publish testflight again with --build-id build-123")) {
						t.Fatalf("error = %v, want a hint that continues with the uploaded build", err)
					}
					if err == nil || !strings.Contains(err.Error(), tc.wantErr) || attached {
						t.Fatalf("error = %v, attached = %t, want %q and no attached build", err, attached, tc.wantErr)
					}
					if tc.betaState == "" && strings.Contains(stdout, `"fix"`) {
						t.Fatalf("stdout = %s, want no command that fails the same way again", stdout)
					}
					return
				}
				if err != nil || !attached {
					t.Fatalf("run error: %v, attached = %t\nstdout=%s", err, attached, stdout)
				}
			})
		}
	}
}

func usesNonExemptEncryptionField(value *bool) string {
	if value == nil {
		return ""
	}
	return fmt.Sprintf(`,"usesNonExemptEncryption":%t`, *value)
}

func TestPublishRejectsInvalidExportComplianceAnswer(t *testing.T) {
	for name, newCommand := range map[string]func(*shared.Deps) *ffcli.Command{
		"testflight": newPublishTestFlightCommand,
		"appstore":   newPublishAppStoreCommand,
	} {
		for _, value := range []string{"", "maybe"} {
			t.Run(name+"/"+value, func(t *testing.T) {
				args := []string{"--app", "123", "--ipa", "app.ipa", "--uses-non-exempt-encryption", value}
				if name == "testflight" {
					args = append(args, "--upload-only")
				}
				_, stderr, err := runPublishCommand(t, newCommand, args)
				if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr, "--uses-non-exempt-encryption must be 'true' or 'false'") {
					t.Fatalf("err = %v, stderr = %q, want a usage error", err, stderr)
				}
			})
		}
	}
}
