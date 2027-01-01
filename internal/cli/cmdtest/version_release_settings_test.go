package cmdtest

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const releaseSettingsVersionPath = "/v1/appStoreVersions/version-1"

// releaseSettingsServer adds the release type, date and phased release of
// version-1 to publishJournalServer. writes lists every version and phased
// release write with its attributes, and submissions counts review submissions.
// Version 1.2.2 is a metadata source whose localizations cannot be read, unless
// missingSource is set. With sparseWrites the answer to a version write has no
// attributes.
type releaseSettingsServer struct {
	*publishJournalServer
	exists        bool
	attributes    map[string]string
	phased        bool
	refusePhased  bool
	missingSource bool
	sparseWrites  bool
	writes        []string
	phasedReads   int
	submissions   int
}

func (s *releaseSettingsServer) version() string {
	attributes := map[string]string{"versionString": "1.2.3", "platform": "IOS"}
	for name, value := range s.attributes {
		attributes[name] = value
	}
	data, err := json.Marshal(attributes)
	if err != nil {
		s.t.Fatal(err)
	}
	return `{"type":"appStoreVersions","id":"version-1","attributes":` + string(data) + `,"relationships":{"app":{"data":{"type":"apps","id":"app-1"}}}}`
}

func (s *releaseSettingsServer) writtenVersion() string {
	if s.sparseWrites {
		return `{"data":{"type":"appStoreVersions","id":"version-1"}}`
	}
	return `{"data":` + s.version() + `}`
}

func (s *releaseSettingsServer) write(req *http.Request) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	var request struct {
		Data struct {
			Attributes map[string]string `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		s.t.Fatalf("decode %s %s: %v", req.Method, req.URL.Path, err)
	}
	attributes, _ := json.Marshal(request.Data.Attributes)
	s.writes = append(s.writes, req.Method+" "+string(attributes))
	if strings.HasPrefix(req.URL.Path, "/v1/appStoreVersions") {
		for name, value := range request.Data.Attributes {
			// App Store Connect returns the date in another time zone.
			if date, ok := shared.ParseRFC3339Date(value); ok && name == "earliestReleaseDate" {
				value = date.In(time.FixedZone("", -8*60*60)).Format(time.RFC3339)
			}
			s.attributes[name] = value
		}
	}
}

func (s *releaseSettingsServer) RoundTrip(req *http.Request) (*http.Response, error) {
	const phased = `{"data":{"type":"appStoreVersionPhasedReleases","id":"phased-1","attributes":{"phasedReleaseState":"INACTIVE"}}}`
	switch req.Method + " " + req.URL.Path {
	case "GET /v1/apps/app-1/appStoreVersions":
		source := req.URL.Query().Get("filter[versionString]") == "1.2.2"
		if source && !s.missingSource {
			return jsonResponse(http.StatusOK, `{"data":[{"type":"appStoreVersions","id":"version-0","attributes":{"versionString":"1.2.2","platform":"IOS"}}]}`)
		}
		if source || isReleasedVersionStateQuery(req.URL.Query()) || !s.exists {
			return jsonResponse(http.StatusOK, `{"data":[]}`)
		}
		return jsonResponse(http.StatusOK, `{"data":[`+s.version()+`]}`)
	case "POST /v1/appStoreVersions":
		s.write(req)
		s.exists = true
		return jsonResponse(http.StatusCreated, s.writtenVersion())
	case "GET /v1/appStoreVersions/version-0/appStoreVersionLocalizations":
		return jsonResponse(http.StatusForbidden, `{"errors":[{"status":"403","code":"FORBIDDEN_ERROR","title":"Forbidden"}]}`)
	case "GET " + releaseSettingsVersionPath:
		return jsonResponse(http.StatusOK, `{"data":`+s.version()+`}`)
	case "PATCH " + releaseSettingsVersionPath:
		s.write(req)
		return jsonResponse(http.StatusOK, s.writtenVersion())
	case "GET " + releaseSettingsVersionPath + "/appStoreVersionPhasedRelease":
		s.phasedReads++
		if !s.phased {
			return jsonResponse(http.StatusOK, `{"data":null}`)
		}
		return jsonResponse(http.StatusOK, phased)
	case "POST /v1/appStoreVersionPhasedReleases":
		s.write(req)
		if s.refusePhased {
			return jsonResponse(http.StatusConflict, `{"errors":[{"status":"409","code":"STATE_ERROR","title":"The request cannot be fulfilled because of the state of another resource."}]}`)
		}
		s.phased = true
		return jsonResponse(http.StatusCreated, phased)
	case "POST /v1/reviewSubmissions":
		s.submissions++
	case "GET /v1/builds/BUILD_123":
		return jsonResponse(http.StatusOK, `{"data":{"type":"builds","id":"BUILD_123","attributes":{"version":"42","buildAudienceType":"APP_STORE_ELIGIBLE"},"relationships":{"app":{"data":{"type":"apps","id":"app-1"}},"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"PRE_RELEASE_123"}}}},"included":[{"type":"preReleaseVersions","id":"PRE_RELEASE_123","attributes":{"version":"1.2.3","platform":"IOS"}}]}`)
	}
	return s.publishJournalServer.RoundTrip(req)
}

func newReleaseSettingsServer(exists bool, attributes map[string]string) *releaseSettingsServer {
	if attributes == nil {
		attributes = map[string]string{}
	}
	return &releaseSettingsServer{publishJournalServer: &publishJournalServer{}, exists: exists, attributes: attributes}
}

func TestPublishAppStoreAppliesReleaseSettings(t *testing.T) {
	const date = "2099-02-01T08:00:00Z"
	for _, tc := range []struct {
		name        string
		server      *releaseSettingsServer
		args        []string
		wantWrites  []string
		wantStatus  string
		wantReads   int
		wantChanges string
	}{
		{
			name:        "new version",
			server:      newReleaseSettingsServer(false, nil),
			args:        []string{"--release-type", "manual", "--phased-release"},
			wantWrites:  []string{`POST {"platform":"IOS","releaseType":"MANUAL","versionString":"1.2.3"}`, `POST {"phasedReleaseState":"INACTIVE"}`},
			wantStatus:  "apply_release_settings=done",
			wantReads:   1,
			wantChanges: `["releaseType","phasedRelease"]`,
		},
		{
			name: "new version with a sparse answer",
			server: func() *releaseSettingsServer {
				s := newReleaseSettingsServer(false, nil)
				s.sparseWrites = true
				return s
			}(),
			args:        []string{"--release-type", "MANUAL"},
			wantWrites:  []string{`POST {"platform":"IOS","releaseType":"MANUAL","versionString":"1.2.3"}`},
			wantStatus:  "apply_release_settings=done",
			wantChanges: `["releaseType"]`,
		},
		{
			name: "existing version with a sparse answer",
			server: func() *releaseSettingsServer {
				s := newReleaseSettingsServer(true, map[string]string{"releaseType": "AFTER_APPROVAL"})
				s.sparseWrites = true
				return s
			}(),
			args:        []string{"--release-type", "MANUAL"},
			wantWrites:  []string{`PATCH {"releaseType":"MANUAL"}`},
			wantStatus:  "apply_release_settings=done",
			wantChanges: `["releaseType"]`,
		},
		{
			name:        "existing version with another release type",
			server:      newReleaseSettingsServer(true, map[string]string{"releaseType": "AFTER_APPROVAL"}),
			args:        []string{"--release-type", "SCHEDULED", "--earliest-release-date", "2099-02-01T13:00:00+05:30"},
			wantWrites:  []string{`PATCH {"earliestReleaseDate":"2099-02-01T13:00:00+05:30","releaseType":"SCHEDULED"}`},
			wantStatus:  "apply_release_settings=done",
			wantChanges: `["releaseType","earliestReleaseDate"]`,
		},
		{
			name: "existing version with the same settings",
			server: func() *releaseSettingsServer {
				s := newReleaseSettingsServer(true, map[string]string{"releaseType": "SCHEDULED", "earliestReleaseDate": "2099-02-01T00:00:00-08:00"})
				s.phased = true
				return s
			}(),
			args:        []string{"--release-type", "SCHEDULED", "--earliest-release-date", date, "--phased-release"},
			wantStatus:  "apply_release_settings=skipped-verified",
			wantReads:   1,
			wantChanges: `[]`,
		},
		{
			name:       "new version without the flags",
			server:     newReleaseSettingsServer(false, nil),
			wantWrites: []string{`POST {"platform":"IOS","versionString":"1.2.3"}`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, args := setupPublishJournalTest(t, tc.server.publishJournalServer)
			stdout, _, err := runRootWithDeps(t, stubClient(t, tc.server), append(args, tc.args...)...)
			if err != nil {
				t.Fatalf("run error: %v", err)
			}
			if !slices.Equal(tc.server.writes, tc.wantWrites) || tc.server.phasedReads != tc.wantReads {
				t.Fatalf("writes = %q with %d phased release reads, want %q with %d", tc.server.writes, tc.server.phasedReads, tc.wantWrites, tc.wantReads)
			}
			statuses := parsePublishJournalReceipt(t, stdout).statuses()
			if tc.wantStatus == "" {
				if strings.Contains(stdout, "releaseSettings") || strings.Contains(statuses, "release_settings") {
					t.Fatalf("receipt = %s, want no release settings", stdout)
				}
				return
			}
			if !strings.Contains(statuses, "ensure_version=done,"+tc.wantStatus+",attach_build=done") || !strings.Contains(stdout, `"changes":`+tc.wantChanges) {
				t.Fatalf("steps = %s, want %s before the build is attached and changes %s\n%s", statuses, tc.wantStatus, tc.wantChanges, stdout)
			}
		})
	}
}

// A resumed run must not trust the journal: someone may have changed the
// version since.
func TestPublishAppStoreResumeChecksReleaseSettingsAgain(t *testing.T) {
	server := newReleaseSettingsServer(true, map[string]string{"releaseType": "AFTER_APPROVAL"})
	server.buildReadFails = true
	_, args := setupPublishJournalTest(t, server.publishJournalServer)
	args = append(args, "--release-type", "MANUAL", "--phased-release")

	stdout, _, err := runRootWithDeps(t, stubClient(t, server), args...)
	if err == nil {
		t.Fatal("expected the first run to fail at attach_build")
	}
	steps := parsePublishJournalReceipt(t, stdout).Steps
	if fix := steps[len(steps)-1].Fix; !strings.HasSuffix(fix, " --release-type MANUAL --phased-release") {
		t.Fatalf("resume command = %q, want it to ask for the same release settings", fix)
	}

	plan, _, err := runRootWithDeps(t, stubClient(t, server), append(slices.Clone(args), "--dry-run")...)
	if err != nil || !strings.Contains(plan, `"name":"apply_release_settings"`) || !strings.Contains(plan, "release type MANUAL and a phased release") {
		t.Fatalf("plan = %s, err = %v, want the requested release settings", plan, err)
	}

	server.buildReadFails = false
	server.attributes["releaseType"] = "AFTER_APPROVAL"
	server.writes = nil
	stdout, _, err = runRootWithDeps(t, stubClient(t, server), args...)
	if err != nil {
		t.Fatalf("resume run error: %v", err)
	}
	if want := []string{`PATCH {"releaseType":"MANUAL"}`}; !slices.Equal(server.writes, want) {
		t.Fatalf("writes = %q, want %q", server.writes, want)
	}
	if got := parsePublishJournalReceipt(t, stdout).statuses(); !strings.Contains(got, "apply_release_settings=redone") {
		t.Fatalf("resume receipt steps = %s", got)
	}
}

func TestPublishAppStoreStopsBeforeReviewWhenPhasedReleaseIsRefused(t *testing.T) {
	server := newReleaseSettingsServer(false, nil)
	server.refusePhased = true
	_, args := setupPublishJournalTest(t, server.publishJournalServer)

	stdout, stderr, code := runWithDeps(t, stubClient(t, server), append(append([]string{"--profile", "release"}, args...), "--phased-release", "--submit", "--confirm")...)
	if code != cmd.ExitConflict || !strings.Contains(stderr, "App Store Connect refused a phased release for version version-1") || !strings.Contains(stderr, "asc --profile release versions view --version-id version-1") {
		t.Fatalf("exit = %d, stderr = %q, want the refusal and a next step", code, stderr)
	}
	receipt := parsePublishJournalReceipt(t, stdout)
	if !strings.HasSuffix(receipt.statuses(), "apply_release_settings=failed") || receipt.Steps[len(receipt.Steps)-1].Fix != "" {
		t.Fatalf("receipt = %s, want a failed step without a command that is refused again", stdout)
	}
	if server.submissions != 0 || server.versionBuild != "" {
		t.Fatalf("submissions = %d, attached build = %q, want the run to stop before both", server.submissions, server.versionBuild)
	}
}

func TestReleaseStageAppliesReleaseSettings(t *testing.T) {
	setupAuth(t)
	t.Chdir(t.TempDir())
	server := newReleaseSettingsServer(true, map[string]string{"releaseType": "AFTER_APPROVAL"})
	server.t = t
	// The metadata source cannot be read, so each confirmed run stops after the
	// release settings and the next one resumes.
	stage := []string{"release", "stage", "--app", "app-1", "--version", "1.2.3", "--build-id", "BUILD_123", "--copy-metadata-from", "1.2.2", "--release-type", "MANUAL", "--phased-release"}
	run := func(mode string) string {
		t.Helper()
		server.writes = nil
		stdout, stderr, _ := runWithDeps(t, stubClient(t, server), append(slices.Clone(stage), mode, "--output", "json")...)
		if !strings.Contains(stdout, `"name":"apply_release_settings"`) || !strings.Contains(stdout, `"failedStep":"apply_metadata"`) {
			t.Fatalf("stage result = %s\nstderr=%s", stdout, stderr)
		}
		return stdout
	}

	if plan := run("--dry-run"); len(server.writes) != 0 || !strings.Contains(plan, "would give the version release type MANUAL and a phased release") || !strings.Contains(plan, `"changes":["releaseType","phasedRelease"]`) {
		t.Fatalf("plan = %s, writes = %q", plan, server.writes)
	}
	run("--confirm")
	if want := []string{`PATCH {"releaseType":"MANUAL"}`, `POST {"phasedReleaseState":"INACTIVE"}`}; !slices.Equal(server.writes, want) {
		t.Fatalf("writes = %q, want %q", server.writes, want)
	}
	server.attributes["releaseType"] = "AFTER_APPROVAL"
	if resumed := run("--confirm"); !strings.Contains(resumed, `"resumed":true`) || !slices.Equal(server.writes, []string{`PATCH {"releaseType":"MANUAL"}`}) {
		t.Fatalf("resumed run writes = %q, want the release type set again and the phased release kept\n%s", server.writes, resumed)
	}
}

// The metadata source is checked before the version changes, also when a
// resumed run skips ensure_version.
func TestReleaseStageChecksTheMetadataSourceBeforeReleaseSettings(t *testing.T) {
	setupAuth(t)
	t.Chdir(t.TempDir())
	server := newReleaseSettingsServer(true, map[string]string{"releaseType": "AFTER_APPROVAL"})
	server.t = t
	server.missingSource = true
	for _, run := range []string{"first", "resumed"} {
		_, stderr, code := runWithDeps(t, stubClient(t, server), "release", "stage", "--app", "app-1", "--version", "1.2.3", "--build-id", "BUILD_123", "--copy-metadata-from", "1.2.2", "--release-type", "MANUAL", "--phased-release", "--confirm")
		if code != cmd.ExitNotFound || !strings.Contains(stderr, `source version "1.2.2" not found`) || len(server.writes) != 0 {
			t.Fatalf("%s run: exit = %d, writes = %q, want the missing source refused before any write\n%s", run, code, server.writes, stderr)
		}
	}
}

// Catches a version that keeps a new release type although its metadata was
// refused.
func TestReleaseStageChecksTheMetadataURLsBeforeReleaseSettings(t *testing.T) {
	setupAuth(t)
	t.Chdir(t.TempDir())
	server := newReleaseSettingsServer(true, map[string]string{"releaseType": "MANUAL"})
	server.t = t
	dir := t.TempDir()
	writeMetadataScopeFile(t, dir+"/version/1.2.3/en-US.json", `{"supportUrl":"not a URL"}`)

	stdout, stderr, code := runWithDeps(t, stubClient(t, server), "release", "stage", "--app", "app-1", "--version", "1.2.3", "--build-id", "BUILD_123", "--metadata-dir", dir, "--release-type", "AFTER_APPROVAL", "--confirm", "--output", "json")
	if code == cmd.ExitSuccess || !strings.Contains(stderr, "supportUrl") || len(server.writes) != 0 {
		t.Fatalf("exit = %d, writes = %q, want the URL refused before any write\nstdout=%s\nstderr=%s", code, server.writes, stdout, stderr)
	}
}

func TestReleaseStageCreatesTheVersionWithReleaseSettings(t *testing.T) {
	setupAuth(t)
	t.Chdir(t.TempDir())
	server := newReleaseSettingsServer(false, nil)
	server.t = t
	server.refusePhased = true
	dir := t.TempDir()
	writeMetadataScopeFile(t, dir+"/version/1.2.3/en-US.json", `{"description":"Demo"}`)

	stdout, _, err := runRootWithDeps(t, stubClient(t, server), "release", "stage", "--app", "app-1", "--version", "1.2.3", "--build-id", "BUILD_123", "--metadata-dir", dir, "--release-type", "MANUAL", "--phased-release", "--confirm", "--output", "json")
	if !errors.Is(err, asc.ErrConflict) || !strings.Contains(stdout, `"failedStep":"apply_release_settings"`) {
		t.Fatalf("error = %v, want the phased release refusal\n%s", err, stdout)
	}
	if want := []string{`POST {"platform":"IOS","releaseType":"MANUAL","versionString":"1.2.3"}`, `POST {"phasedReleaseState":"INACTIVE"}`}; !slices.Equal(server.writes, want) {
		t.Fatalf("writes = %q, want %q", server.writes, want)
	}
}

// nil deps fail any request, so each case is refused before the upload.
func TestReleaseSettingsUsageErrors(t *testing.T) {
	publish := []string{"publish", "appstore", "--app", "app-1", "--ipa", "missing.ipa", "--version", "1.2.3"}
	stage := []string{"release", "stage", "--app", "app-1", "--version", "1.2.3", "--build-id", "BUILD_123", "--copy-metadata-from", "1.2.2", "--confirm"}
	var cases []usageExitCase
	for name, command := range map[string][]string{"publish": publish, "stage": stage} {
		for _, tc := range []struct {
			args    []string
			wantErr string
		}{
			{[]string{"--release-type", "AUTOMATIC"}, "use AFTER_APPROVAL"},
			{[]string{"--release-type", "SCHEDULED"}, "--earliest-release-date is required with --release-type SCHEDULED"},
			{[]string{"--earliest-release-date", "2099-02-01T08:00:00Z"}, "--earliest-release-date requires --release-type SCHEDULED"},
			{[]string{"--release-type", "MANUAL", "--earliest-release-date", "2099-02-01T08:00:00Z"}, "got --release-type MANUAL"},
			{[]string{"--release-type", "SCHEDULED", "--earliest-release-date", "2099-02-01"}, "must be an RFC3339 timestamp"},
			{[]string{"--release-type", "SCHEDULED", "--earliest-release-date", "2099-03-10T14:37:00+01:00"}, "must be a full hour"},
			{[]string{"--release-type", "SCHEDULED", "--earliest-release-date", "2099-03-11T13:30:00+05:30"}, "must be a full hour"},
			{[]string{"--release-type", "SCHEDULED", "--earliest-release-date", "2099-03-10T14:00:21Z"}, "must be a full hour"},
			{[]string{"--release-type", "SCHEDULED", "--earliest-release-date", "2020-02-01T08:00:00Z"}, "must be in the future"},
			{[]string{"--phased-release=false"}, "--phased-release does not take false"},
		} {
			cases = append(cases, usageExitCase{name: name + " " + strings.Join(tc.args, " "), args: append(slices.Clone(command), tc.args...), wantErr: tc.wantErr, deps: true})
		}
	}
	runUsageExitCases(t, cases)
}
