package cmdtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestPublishTestflightPreflightsAndReconcilesExternalRelease(t *testing.T) {
	for _, tc := range []struct {
		name           string
		submit         bool
		failure        string
		mixed          bool
		wrongApp       bool
		wrongOwnerType bool
		invalidBuild   string
		incremental    string
		noNotify       bool
		autoNotify     bool
		settling       bool
	}{
		{name: "submit", submit: true},
		{name: "submit while TestFlight still prepares the build", submit: true, settling: true},
		{name: "reconcile assigned group with pending notes and review", submit: true, failure: "unknown_delivery"},
		{name: "build expired after approval", submit: true, noNotify: true, failure: "expired"},
		{name: "build for internal testing only", submit: true, noNotify: true, failure: "INTERNAL_ONLY"},
		{name: "terminal detail EXPIRED", submit: true, failure: "EXPIRED"},
		{name: "terminal detail NOT_APPLICABLE", submit: true, failure: "NOT_APPLICABLE"},
		{name: "terminal detail PROCESSING_EXCEPTION", submit: true, failure: "PROCESSING_EXCEPTION"},
		{name: "without submit"},
		{name: "existing review rejected", submit: true, noNotify: true, failure: "rejected"},
		{name: "missing export compliance", submit: true, noNotify: true, failure: "export compliance"},
		{name: "mixed groups", submit: true, mixed: true},
		{name: "mixed groups without submit", mixed: true},
		{name: "without submit wrong app", wrongApp: true},
		{name: "submit wrong app", submit: true, wrongApp: true},
		{name: "wrong owner type", wrongOwnerType: true},
		{name: "wrong build id", invalidBuild: "id"},
		{name: "wrong build type", invalidBuild: "type"},
		{name: "notification send unknown", failure: "send"},
		{name: "notification settings unknown", failure: "read"},
		{name: "notification settings unknown after automatic delivery", failure: "read automatic", autoNotify: true},
		{name: "notification committed response unknown", failure: "committed"},
		{name: "notification acknowledgement wrong type", failure: "ack"},
		{name: "provider cannot claim local notification action", failure: "action"},
		{name: "notification settings missing state", failure: "state missing"},
		{name: "notification settings wrong type", failure: "state type"},
		{name: "automatic notification already enabled", autoNotify: true},
		{name: "incremental named with notification", incremental: "named"},
		{name: "incremental unnamed with notification", incremental: "unnamed"},
		{name: "incremental named without notification", incremental: "named", noNotify: true},
		{name: "incremental unnamed without notification", incremental: "unnamed", noNotify: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ready, assigned, submitted := false, false, false
			writes, buildReads, ownerReads, detailReads := 0, 0, 0, 0
			terminalDetail := tc.failure == "EXPIRED" || tc.failure == "NOT_APPLICABLE" || tc.failure == "PROCESSING_EXCEPTION"
			pendingNotes := tc.failure == "unknown_delivery" || terminalDetail
			if pendingNotes {
				assigned = true
			}
			manualNotifications, automaticNotifications := 0, 0
			notificationCommitted := false
			groups := []asc.Resource[asc.BetaGroupAttributes]{
				{Type: "betaGroups", ID: "g1", Attributes: asc.BetaGroupAttributes{Name: "External", PublicLinkEnabled: true}},
			}
			if tc.mixed {
				groups = append(groups, asc.Resource[asc.BetaGroupAttributes]{Type: "betaGroups", ID: "g2", Attributes: asc.BetaGroupAttributes{Name: "Internal", IsInternalGroup: true, HasAccessToAllBuilds: true}})
			}
			if tc.incremental != "" {
				groups = append(groups, asc.Resource[asc.BetaGroupAttributes]{Type: "betaGroups", ID: "g0", Attributes: asc.BetaGroupAttributes{Name: "Existing", PublicLinkEnabled: true}})
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var payload string
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/apps/123/betaGroups":
					body, err := json.Marshal(asc.BetaGroupsResponse{Data: groups})
					if err != nil {
						t.Error(err)
					}
					payload = string(body)
				case "GET /v1/builds/b1/preReleaseVersion":
					payload = `{"data":{"type":"preReleaseVersions","id":"pr-1","attributes":{"version":"1.2.3","platform":"IOS"}}}`
				case "GET /v1/builds/b1":
					buildReads++
					if tc.wrongApp || tc.wrongOwnerType {
						t.Error("build content read before ownership was verified")
					}
					payload = `{"data":{"type":"builds","id":"b1","attributes":{"version":"42","processingState":"VALID"}}}`
					if ready && tc.failure == "expired" {
						payload = `{"data":{"type":"builds","id":"b1","attributes":{"version":"42","processingState":"VALID","expired":true}}}`
					}
					if ready && tc.failure == "INTERNAL_ONLY" {
						payload = `{"data":{"type":"builds","id":"b1","attributes":{"version":"42","processingState":"VALID","expired":false,"buildAudienceType":"INTERNAL_ONLY"}}}`
					}
					switch tc.invalidBuild {
					case "id":
						payload = `{"data":{"type":"builds","id":"other-build","attributes":{"version":"42","processingState":"VALID"}}}`
					case "type":
						payload = `{"data":{"type":"apps","id":"b1","attributes":{"version":"42","processingState":"VALID"}}}`
					}
				case "GET /v1/builds/b1/app":
					ownerReads++
					if ownerReads > 1 {
						t.Error("build ownership was read more than once")
					}
					payload = `{"data":{"type":"apps","id":"123"}}`
					if tc.wrongApp {
						payload = `{"data":{"type":"apps","id":"other-app"}}`
					}
					if tc.wrongOwnerType {
						payload = `{"data":{"type":"builds","id":"123"}}`
					}
				case "GET /v1/builds/b1/betaAppReviewSubmission":
					if ready && tc.failure == "expired" {
						payload = `{"data":{"type":"betaAppReviewSubmissions","id":"s1","attributes":{"betaReviewState":"APPROVED"}}}`
					} else if ready && tc.failure == "rejected" {
						payload = `{"data":{"type":"betaAppReviewSubmissions","id":"s1","attributes":{"betaReviewState":"REJECTED"}}}`
					} else if submitted {
						payload = `{"data":{"type":"betaAppReviewSubmissions","id":"s1"}}`
					} else {
						w.WriteHeader(404)
						payload = `{"errors":[{"status":"404","code":"NOT_FOUND","title":"missing"}]}`
					}
				case "GET /v1/betaAppLocalizations":
					if ready {
						payload = `{"data":[{"type":"betaAppLocalizations","id":"l1","attributes":{"locale":"en-US","description":"Test app","feedbackEmail":"test@example.com"}}]}`
					} else {
						payload = `{"data":[]}`
					}
				case "GET /v1/betaAppReviewDetails":
					payload = `{"data":[{"type":"betaAppReviewDetails","id":"d1","attributes":{"contactFirstName":"Dev","contactLastName":"Tester","contactPhone":"+1 408 555 0100","contactEmail":"test@example.com"}}]}`
				case "GET /v1/builds/b1/buildBetaDetail":
					if ready && tc.settling && detailReads < 2 {
						detailReads++
						payload = `{"data":{"type":"buildBetaDetails","id":"bd1","attributes":{"externalBuildState":"PROCESSING"}}}`
						break
					}
					if ready && terminalDetail {
						payload = fmt.Sprintf(`{"data":{"type":"buildBetaDetails","id":"bd1","attributes":{"externalBuildState":%q}}}`, tc.failure)
					} else if ready && tc.failure == "INTERNAL_ONLY" {
						payload = `{"data":{"type":"buildBetaDetails","id":"bd1","attributes":{"externalBuildState":"NOT_APPLICABLE"}}}`
					} else if ready && tc.failure == "export compliance" {
						payload = `{"data":{"type":"buildBetaDetails","id":"bd1","attributes":{"externalBuildState":"MISSING_EXPORT_COMPLIANCE"}}}`
					} else if strings.HasPrefix(tc.failure, "read") {
						w.WriteHeader(http.StatusForbidden)
						payload = `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Notification settings unavailable"}]}`
					} else {
						payload = fmt.Sprintf(`{"data":{"type":"buildBetaDetails","id":"bd1","attributes":{"externalBuildState":"READY_FOR_BETA_SUBMISSION","autoNotifyEnabled":%t}}}`, tc.autoNotify || notificationCommitted)
					}
					switch tc.failure {
					case "state missing":
						payload = `{"data":{"type":"buildBetaDetails","id":"bd1","attributes":{}}}`
					case "state type":
						payload = `{"data":{"type":"apps","id":"bd1","attributes":{"autoNotifyEnabled":false}}}`
					}
				case "GET /v1/betaGroups/g2/relationships/betaTesters":
					payload = `{"data":[{"type":"betaTesters","id":"t1"}]}`
				case "GET /v1/betaGroups/g1/relationships/builds", "GET /v1/betaGroups/g2/relationships/builds", "GET /v1/betaGroups/g0/relationships/builds":
					if tc.wrongApp {
						t.Error("group membership read before build ownership was verified")
					}
					if assigned || strings.Contains(r.URL.Path, "/g0/") {
						payload = `{"data":[{"type":"builds","id":"b1"}]}`
					} else {
						payload = `{"data":[]}`
					}
				case "PATCH /v1/betaBuildLocalizations/bl1":
					pendingNotes = false
					writes++
					payload = `{"data":{"type":"betaBuildLocalizations","id":"bl1","attributes":{"locale":"en-US","whatsNew":"Changed notes"}}}`
				case "POST /v1/builds/b1/relationships/betaGroups":
					if tc.failure == "expired" || tc.failure == "INTERNAL_ONLY" {
						w.WriteHeader(409)
						payload = `{"errors":[{"status":"409","code":"STATE_ERROR","title":"Cannot distribute this build"}]}`
						break
					}
					var body struct {
						Data []struct {
							ID string `json:"id"`
						} `json:"data"`
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					ids := make([]string, 0, len(body.Data))
					for _, group := range body.Data {
						ids = append(ids, group.ID)
					}
					wantIDs := []string{"g1"}
					if tc.mixed {
						wantIDs = append(wantIDs, "g2")
					}
					slices.Sort(ids)
					if !slices.Equal(ids, wantIDs) {
						t.Errorf("assigned groups=%v, want %v", ids, wantIDs)
					}
					assigned = true
					if tc.autoNotify {
						automaticNotifications++
					}
					writes++
					w.WriteHeader(204)
					return
				case "GET /v1/builds/b1/betaBuildLocalizations":
					if tc.wrongApp {
						t.Error("test notes read before build ownership was verified")
					}
					payload = `{"data":[{"type":"betaBuildLocalizations","id":"bl1","attributes":{"locale":"en-US","whatsNew":"Existing instructions"}}]}`
					if pendingNotes {
						payload = `{"data":[{"type":"betaBuildLocalizations","id":"bl1","attributes":{"locale":"en-US","whatsNew":"Stale notes"}}]}`
					}
				case "POST /v1/buildBetaNotifications":
					writes++
					manualNotifications++
					var request struct {
						Data struct {
							Relationships struct {
								Build struct {
									Data struct {
										Type string
										ID   string
									}
								}
							}
						}
					}
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Error(err)
					}
					if request.Data.Relationships.Build.Data.Type != "builds" || request.Data.Relationships.Build.Data.ID != "b1" {
						t.Errorf("notification is not scoped to the selected build: %+v", request)
					}

					if tc.failure == "send" {
						w.WriteHeader(http.StatusForbidden)
						payload = `{"errors":[{"status":"403","code":"FORBIDDEN","title":"Notification failed"}]}`
					} else {
						notificationCommitted = true
						switch tc.failure {
						case "committed":
							payload = "{"
						case "ack":
							payload = `{"data":{"type":"apps","id":"n1"}}`
						case "action":
							payload = `{"notificationAction":"auto_notify_enabled"}`
						default:
							payload = `{"data":{"type":"buildBetaNotifications","id":"n1"}}`
						}
					}
				case "POST /v1/betaAppReviewSubmissions":
					if !tc.submit {
						t.Error("review submission was not requested")
					}
					submitted = true
					writes++
					payload = `{"data":{"type":"betaAppReviewSubmissions","id":"s1"}}`
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(500)
					return
				}
				if _, err := w.Write([]byte(payload)); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			client := stubServerClient(t, server)
			run := func() (string, string, error) {
				buildReads, ownerReads = 0, 0
				groupNames := "External"
				if tc.mixed {
					groupNames = "External,Internal"
				}
				if tc.incremental == "named" {
					groupNames = "Existing,External"
				}
				notes := "Existing instructions"
				if tc.failure == "expired" || tc.failure == "INTERNAL_ONLY" {
					notes = "Changed notes"
				}
				args := []string{"publish", "testflight", "--app", "123", "--build-id", "b1", "--group", groupNames, "--test-notes", notes, "--locale", "en-US"}
				if tc.settling {
					args = append(args, "--poll-interval", "1ms")
				}
				if !tc.noNotify {
					args = append(args, "--notify")
				}
				if tc.wrongApp || tc.wrongOwnerType {
					args = append(args, "--wait")
				}
				if tc.submit {
					args = append(args, "--submit", "--confirm")
				}
				return runRootWithDeps(t, client, args...)
			}
			if tc.submit && !tc.wrongApp {
				stdout, stderr, err := run()
				const fix = `asc testflight app-localizations create --app "123" --locale "en-US" --description "DESCRIPTION" --feedback-email "EMAIL"`
				if err == nil || writes != 0 || !strings.Contains(err.Error()+stderr, "feedback email") || !strings.Contains(err.Error()+stderr, fix) {
					t.Fatalf("writes=%d stdout=%s stderr=%s err=%v", writes, stdout, stderr, err)
				}
			}
			ready = true
			stdout, stderr, err := run()
			if terminalDetail {
				var receipt asc.TestFlightPublishResult
				if err == nil || writes != 0 || !pendingNotes || submitted || json.Unmarshal([]byte(stdout), &receipt) != nil || receipt.Status != "failed" || !strings.Contains(err.Error()+stderr, tc.failure) {
					t.Fatalf("externalBuildState=%s writes=%d notesPatched=%t reviewSubmitted=%t stdout=%s stderr=%s err=%v", tc.failure, writes, !pendingNotes, submitted, stdout, stderr, err)
				}
				return
			}
			if tc.failure == "unknown_delivery" {
				for attempt, wantStatus := range []string{"partial", "failed"} {
					if attempt == 1 {
						stdout, stderr, err = run()
					}
					var result asc.TestFlightPublishResult
					if err == nil || json.Unmarshal([]byte(stdout), &result) != nil || pendingNotes || !submitted || writes != 2 || manualNotifications != 0 || automaticNotifications != 0 ||
						result.Status != wantStatus || result.Notified != nil || result.FailureCode != "notification_delivery_unknown" || result.NotificationRecovery == nil || result.NotificationRecovery.State != "unknown" || strings.Contains(stdout, `"command"`) ||
						result.BetaReviewSubmitted == nil || !*result.BetaReviewSubmitted {
						t.Fatalf("attempt=%d writes=%d submitted=%v pendingNotes=%v stdout=%s stderr=%s err=%v", attempt, writes, submitted, pendingNotes, stdout, stderr, err)
					}
				}
				return
			}
			if tc.failure == "expired" || tc.failure == "INTERNAL_ONLY" {
				if err == nil || writes != 0 || !strings.Contains(strings.ToLower(err.Error()+stderr), strings.ToLower(tc.failure)) {
					t.Fatalf("known blocker: writes=%d receipt=%s err=%v", writes, stdout, err)
				}
				return
			}
			if tc.failure == "rejected" || tc.failure == "export compliance" {
				var receipt asc.TestFlightPublishResult
				if err == nil || writes != 0 || json.Unmarshal([]byte(stdout), &receipt) != nil || receipt.Status != "failed" || receipt.FailureStage != "beta_review_submission" {
					t.Fatalf("writes=%d stdout=%s stderr=%s err=%v", writes, stdout, stderr, err)
				}
				want := []string{"rejected"}
				if tc.failure == "export compliance" {
					want = []string{`asc builds update --build-id "b1" --uses-non-exempt-encryption=false`, `asc encryption declarations assign-builds --id "DECLARATION_ID" --build-id "b1"`}
				}
				for _, hint := range want {
					if !strings.Contains(err.Error()+stderr, hint) {
						t.Fatalf("missing diagnostic %q: stderr=%s err=%v", hint, stderr, err)
					}
				}
				return
			}
			if tc.wrongApp || tc.wrongOwnerType {
				if err == nil || writes != 0 || buildReads != 0 || ownerReads != 1 || !strings.Contains(err.Error()+stderr, "does not belong to app 123") {
					t.Fatalf("wrong-app writes=%d stdout=%s stderr=%s err=%v", writes, stdout, stderr, err)
				}
				return
			}
			if tc.invalidBuild != "" {
				if err == nil || writes != 0 || buildReads != 1 || !strings.Contains(err.Error()+stderr, "does not match requested build b1") {
					t.Fatalf("invalid build: reads=%d writes=%d stdout=%s stderr=%s err=%v", buildReads, writes, stdout, stderr, err)
				}
				return
			}
			wantWrites := 2
			if tc.submit {
				wantWrites = 3
			}
			if strings.HasPrefix(tc.failure, "read") || strings.HasPrefix(tc.failure, "state ") || tc.noNotify || tc.autoNotify {
				wantWrites = 1
			}
			if (err != nil) != (tc.failure != "") || writes != wantWrites {
				t.Fatalf("writes=%d stdout=%s stderr=%s err=%v", writes, stdout, stderr, err)
			}
			var output asc.TestFlightPublishResult
			if err := json.Unmarshal([]byte(stdout), &output); err != nil {
				t.Fatal(err)
			}
			if tc.settling && detailReads != 2 {
				t.Fatalf("beta detail read %d times while settling, want 2", detailReads)
			}
			if tc.submit && (output.BetaReviewSubmitted == nil || !*output.BetaReviewSubmitted) {
				t.Fatalf("output=%s", stdout)
			}
			if tc.failure != "" {
				recovery := output.NotificationRecovery
				if output.Status != "partial" || output.FailureStage != "notification" || output.FailureCode != "notification_delivery_unknown" || recovery == nil || recovery.State != "unknown" || recovery.BuildID != "b1" {
					t.Fatalf("notification recovery=%s", stdout)
				}
				if strings.Contains(stdout, `"command"`) || strings.Contains(stdout, `"arguments"`) {
					t.Fatalf("unknown delivery offers a replay: %s", stdout)
				}
			}
			if (tc.noNotify || tc.autoNotify || strings.HasPrefix(tc.failure, "read") || strings.HasPrefix(tc.failure, "state ")) && manualNotifications != 0 {
				t.Fatalf("unexpected manual notifications: %d", manualNotifications)
			}
			if tc.autoNotify && automaticNotifications != 1 {
				t.Fatalf("automatic notification fixture did not deliver on assignment: %d", automaticNotifications)
			}
			if (tc.failure == "committed" || tc.failure == "ack") && (!notificationCommitted || manualNotifications != 1) {
				t.Fatal("ambiguous response did not follow one committed notification")
			}

			stdout, stderr, err = run()
			if (err != nil) != !tc.noNotify || writes != wantWrites {
				t.Fatalf("repeat writes=%d stdout=%s stderr=%s err=%v", writes, stdout, stderr, err)
			}
			output = asc.TestFlightPublishResult{}
			if err := json.Unmarshal([]byte(stdout), &output); err != nil {
				t.Fatal(err)
			}
			if tc.noNotify {
				if output.NotificationRecovery != nil || manualNotifications != 0 {
					t.Fatalf("non-notifying reconciliation scheduled notification: %s", stdout)
				}
				return
			}
			if output.Status != "failed" || output.FailureCode != "notification_delivery_unknown" || strings.Contains(stdout, `"command"`) || strings.Contains(stdout, `"arguments"`) {
				t.Fatalf("repeat must fail closed without replay: %s", stdout)
			}
			if output.NotificationRecovery == nil || output.NotificationRecovery.State != "unknown" || !strings.Contains(output.NotificationRecovery.Message, "do not replay") {
				t.Fatalf("repeat must not imply notification delivery is known: %s", stdout)
			}
		})
	}
}
