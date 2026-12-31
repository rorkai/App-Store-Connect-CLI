package shared

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestEvaluateBuildBetaGroupBuildState(t *testing.T) {
	valid := mustBuildAttributes(t, `{"processingState":"VALID","expired":false,"usesNonExemptEncryption":false,"buildAudienceType":"APP_STORE_ELIGIBLE"}`)

	tests := []struct {
		name             string
		attributes       asc.BuildAttributes
		includesExternal bool
		wantBlocked      bool
		wantMessage      string
		wantHint         string
	}{
		{name: "processing", attributes: withProcessingState(valid, asc.BuildProcessingStateProcessing), wantBlocked: true, wantMessage: "PROCESSING", wantHint: "still processing. Wait with asc builds wait --build-id BUILD_ID"},
		{name: "expired", attributes: withExpired(valid, true), wantBlocked: true, wantMessage: "has expired", wantHint: "asc builds list --app APP_ID --not-expired"},
		{name: "missing expiry", attributes: withExpiredUnknown(valid), wantBlocked: true, wantMessage: "expired was not reported", wantHint: "asc builds info --build-id BUILD_ID"},
		{name: "internal does not need audience or encryption", attributes: mustBuildAttributes(t, `{"processingState":"VALID","expired":false}`), wantBlocked: false},
		{name: "external needs audience", attributes: valid, includesExternal: true, wantBlocked: false},
		{name: "external internal-only audience", attributes: withAudience(valid, asc.BuildAudienceTypeInternalOnly), includesExternal: true, wantBlocked: true, wantMessage: "INTERNAL_ONLY", wantHint: "Use an internal beta group"},
		{name: "external unknown audience", attributes: withAudience(valid, ""), includesExternal: true, wantBlocked: true, wantMessage: "buildAudienceType", wantHint: "asc builds info --build-id BUILD_ID"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			precondition, blocked := evaluateBuildBetaGroupBuildState("build-1", test.attributes, test.includesExternal)
			if blocked != test.wantBlocked {
				t.Fatalf("blocked = %t, want %t (precondition=%+v)", blocked, test.wantBlocked, precondition)
			}
			if !contains(string(precondition.Hint), test.wantHint) {
				t.Fatalf("JSON hint = %q, want %q", precondition.Hint, test.wantHint)
			}
			if test.wantMessage != "" && !contains(precondition.Summary, test.wantMessage) {
				t.Fatalf("summary = %q, want %q", precondition.Summary, test.wantMessage)
			}
		})
	}
}

func TestEvaluateBuildBetaGroupExternalState(t *testing.T) {
	falseValue := false
	attributes := asc.BuildAttributes{UsesNonExemptEncryption: &falseValue}
	tests := []struct {
		name        string
		state       string
		wantBlocked bool
		wantMessage string
		wantFix     string
		wantHint    string
	}{
		{name: "ready for testing", state: externalBetaStateReadyForBetaTesting},
		{name: "legacy ready for testing", state: externalBetaStateReadyForTesting},
		{name: "in beta testing", state: externalBetaStateInBetaTesting},
		{name: "approved", state: externalBetaStateBetaApproved},
		{name: "ready for submission", state: externalBetaStateReadyForBetaSubmission},
		{name: "waiting for review", state: externalBetaStateWaitingForBetaReview},
		{name: "in review", state: externalBetaStateInBetaReview},
		{name: "rejected", state: externalBetaStateBetaRejected, wantBlocked: true, wantMessage: "did not pass beta app review", wantFix: `upload a new build with a higher build number, and submit that build: asc testflight review submit --build-id "NEW_BUILD_ID" --confirm`, wantHint: "upload a new build with a higher build number"},
		{name: "legacy not ready for testing", state: externalBetaStateNotReadyForTesting, wantBlocked: true, wantMessage: "not ready for external testing", wantHint: "not ready for external testing yet. Check externalBuildState"},
		{name: "missing export compliance", state: externalBetaStateMissingExportCompliance, wantBlocked: true, wantMessage: "MISSING_EXPORT_COMPLIANCE", wantHint: "still preparing the build. Wait a few minutes"},
		{name: "unknown", state: "FUTURE_STATE", wantBlocked: true, wantMessage: "not a recognized", wantHint: "asc builds build-beta-detail view --build-id BUILD_ID"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			precondition, blocked := evaluateBuildBetaGroupExternalState("build-1", attributes, test.state)
			if blocked != test.wantBlocked {
				t.Fatalf("blocked = %t, want %t (precondition=%+v)", blocked, test.wantBlocked, precondition)
			}
			if !contains(string(precondition.Hint), test.wantHint) {
				t.Fatalf("JSON hint = %q, want %q", precondition.Hint, test.wantHint)
			}
			if test.wantMessage != "" && !contains(precondition.Summary, test.wantMessage) {
				t.Fatalf("summary = %q, want %q", precondition.Summary, test.wantMessage)
			}
			if test.wantFix != "" && !contains(precondition.Fix, test.wantFix) {
				t.Fatalf("fix = %q, want %q", precondition.Fix, test.wantFix)
			}
		})
	}

	precondition, blocked := evaluateBuildBetaGroupExternalState("build-1", asc.BuildAttributes{}, externalBetaStateReadyForBetaTesting)
	if !blocked || !contains(precondition.Summary, "usesNonExemptEncryption") {
		t.Fatalf("missing encryption = blocked %t, summary %q", blocked, precondition.Summary)
	}

	precondition, blocked = evaluateBuildBetaGroupExternalState("build-1", asc.BuildAttributes{}, externalBetaStateProcessing)
	if !blocked || !contains(precondition.Summary, "still processing") || contains(precondition.Summary, "usesNonExemptEncryption") {
		t.Fatalf("processing without encryption = blocked %t, summary %q", blocked, precondition.Summary)
	}
}

type settlingBuildClient struct {
	attributes asc.BuildAttributes
	states     []string
	reads      int
}

func (c *settlingBuildClient) GetBuild(context.Context, string, ...asc.BuildOption) (*asc.BuildResponse, error) {
	return &asc.BuildResponse{Data: asc.Resource[asc.BuildAttributes]{ID: "build-1", Attributes: c.attributes}}, nil
}

func (c *settlingBuildClient) GetBuildBuildBetaDetail(context.Context, string) (*asc.BuildBetaDetailResponse, error) {
	state := c.states[min(c.reads, len(c.states)-1)]
	c.reads++
	var resp asc.BuildBetaDetailResponse
	resp.Data.Attributes.ExternalBuildState = state
	return &resp, nil
}

func (c *settlingBuildClient) GetBuilds(context.Context, string, ...asc.BuildsOption) (*asc.BuildsResponse, error) {
	return nil, errors.New("unexpected builds read")
}

func TestPreflightWaitsForSettlingExternalBuildState(t *testing.T) {
	const build = `{"processingState":"VALID","expired":false,"buildAudienceType":"APP_STORE_ELIGIBLE"%s}`
	tests := []struct {
		name       string
		encryption string
		states     []string
		expired    bool
		interval   time.Duration
		wantReads  int
		wantErr    string
	}{
		{name: "interval longer than the wait", encryption: `,"usesNonExemptEncryption":false`, states: []string{"PROCESSING", "PROCESSING", "READY_FOR_BETA_SUBMISSION"}, interval: 5 * time.Minute, wantReads: 3},
		{name: "processing", encryption: `,"usesNonExemptEncryption":false`, states: []string{"PROCESSING", "PROCESSING", "READY_FOR_BETA_SUBMISSION"}, wantReads: 3},
		{name: "export answer not taken over yet", encryption: `,"usesNonExemptEncryption":false`, states: []string{"MISSING_EXPORT_COMPLIANCE", "BETA_APPROVED"}, wantReads: 2},
		{name: "export answer really missing", states: []string{"MISSING_EXPORT_COMPLIANCE"}, wantReads: 1, wantErr: "missing an export-compliance declaration"},
		{name: "never settles", encryption: `,"usesNonExemptEncryption":false`, states: []string{"PROCESSING"}, expired: true, wantReads: 1, wantErr: "asc builds build-beta-detail view"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := &settlingBuildClient{attributes: mustBuildAttributes(t, fmt.Sprintf(build, test.encryption)), states: test.states}
				ctx := t.Context()
				if test.expired {
					var cancel context.CancelFunc
					ctx, cancel = context.WithDeadline(ctx, time.Unix(0, 0))
					defer cancel()
				}
				plan := BuildBetaGroupAssignmentPlan{GroupsToAdd: []ResolvedBetaGroup{{ID: "group-1"}}}
				var stderr bytes.Buffer
				_, err := preflightBuildBetaGroupAssignmentTo(ctx, &stderr, client, "build-1", plan, BuildBetaGroupPreflightOptions{ExternalStatePollInterval: test.interval})
				if (err != nil) != (test.wantErr != "") || !strings.Contains(stderr.String(), test.wantErr) {
					t.Fatalf("error = %v, stderr = %q, want %q", err, stderr.String(), test.wantErr)
				}
				if client.reads != test.wantReads {
					t.Fatalf("read the beta detail %d times, want %d", client.reads, test.wantReads)
				}
				if strings.Contains(stderr.String(), "asc builds wait") {
					t.Fatalf("stderr names a command that returns at once: %q", stderr.String())
				}
			})
		})
	}
}

func withProcessingState(attributes asc.BuildAttributes, state string) asc.BuildAttributes {
	attributes.ProcessingState = state
	return attributes
}

func withExpired(attributes asc.BuildAttributes, expired bool) asc.BuildAttributes {
	attributes.Expired = expired
	return attributes
}

func withExpiredUnknown(attributes asc.BuildAttributes) asc.BuildAttributes {
	return asc.BuildAttributes{
		ProcessingState:         attributes.ProcessingState,
		UsesNonExemptEncryption: attributes.UsesNonExemptEncryption,
		BuildAudienceType:       attributes.BuildAudienceType,
	}
}

func withAudience(attributes asc.BuildAttributes, audience asc.BuildAudienceType) asc.BuildAttributes {
	attributes.BuildAudienceType = audience
	return attributes
}

func contains(value, want string) bool {
	for i := 0; i+len(want) <= len(value); i++ {
		if value[i:i+len(want)] == want {
			return true
		}
	}
	return false
}

func mustBuildAttributes(t *testing.T, raw string) asc.BuildAttributes {
	t.Helper()
	var attributes asc.BuildAttributes
	if err := json.Unmarshal([]byte(raw), &attributes); err != nil {
		t.Fatalf("decode build attributes: %v", err)
	}
	return attributes
}
