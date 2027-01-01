package publish

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

const (
	publishJournalSchemaVersion = 1

	publishStepDone            = "done"
	publishStepSkippedVerified = "skipped-verified"
	publishStepRedone          = "redone"
	publishStepFailed          = "failed"
)

// publishJournal records the steps `publish appstore` completed for one app,
// version, and platform, with the IDs they produced, so the next run of the
// same publish resumes after them. BuildUploadID is set only while the build
// of a committed upload was not found yet.
type publishJournal struct {
	SchemaVersion int      `json:"schemaVersion"`
	AppID         string   `json:"appId"`
	Version       string   `json:"version"`
	Platform      string   `json:"platform"`
	BuildNumber   string   `json:"buildNumber"`
	BuildUploadID string   `json:"buildUploadId,omitempty"`
	BuildID       string   `json:"buildId,omitempty"`
	VersionID     string   `json:"versionId,omitempty"`
	SubmissionID  string   `json:"submissionId,omitempty"`
	Completed     []string `json:"completed"`
	UpdatedAt     string   `json:"updatedAt,omitempty"`
}

func (j *publishJournal) done(step string) bool {
	if j == nil {
		return false
	}
	return slices.Contains(j.Completed, step) || (step == publishPlanStepUploadBuild && j.BuildUploadID != "")
}

func (j *publishJournal) empty() bool {
	return len(j.Completed) == 0 && j.BuildUploadID == ""
}

func publishJournalPath(appID, version, platform string) string {
	clean := func(value string) string {
		return strings.Map(func(r rune) rune {
			if r == '.' || r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				return r
			}
			return '_'
		}, strings.TrimSpace(value))
	}
	return filepath.Join(".asc", "publish", "journals", fmt.Sprintf("appstore_%s_%s_%s.json", clean(appID), clean(version), clean(platform)))
}

// publishJournalRootOverride replaces the working directory as the journal
// root in tests; publishJournalsDisabled turns journals off.
var publishJournalRootOverride string

const publishJournalsDisabled = "-"

// SetJournalRootForTest roots publish journals at dir, or turns them off when
// dir is "-", until the returned restore function runs.
func SetJournalRootForTest(dir string) func() {
	previous := publishJournalRootOverride
	publishJournalRootOverride = dir
	return func() { publishJournalRootOverride = previous }
}

func publishJournalRoot(d *shared.Deps) (rootfs.Root, error) {
	if publishJournalRootOverride != "" {
		return rootfs.New(publishJournalRootOverride)
	}
	cwd, err := d.Getwd()
	if err != nil {
		return rootfs.Root{}, err
	}
	return rootfs.New(cwd)
}

// loadPublishJournal returns the journal of an earlier run of the same
// publish, or nil when there is none, its location cannot hold one, it was
// written for another build, or restart is set. A journal that exists but
// cannot be read is an error, so its steps are not silently redone. The
// caller still re-verifies every step it records.
func loadPublishJournal(d *shared.Deps, path, buildNumber string, restart bool) (*publishJournal, error) {
	if restart {
		return nil, nil
	}
	root, err := publishJournalRoot(d)
	if err != nil {
		fmt.Fprintf(d.IO.ErrOut, "Warning: read journal %s: %v; starting a new run.\n", path, err)
		return nil, nil
	}
	defer root.Close()
	data, err := root.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if errors.Is(err, os.ErrPermission) && journalFileExists(root, path) {
		return nil, fmt.Errorf("read journal %s: %w; fix its permissions, or rerun with --restart to start over", path, err)
	}
	if err != nil {
		fmt.Fprintf(d.IO.ErrOut, "Warning: read journal %s: %v; starting a new run.\n", path, err)
		return nil, nil
	}
	var journal publishJournal
	if err := json.Unmarshal(data, &journal); err != nil || journal.SchemaVersion != publishJournalSchemaVersion {
		return nil, fmt.Errorf("journal %s is not a publish journal; rerun with --restart to replace it", path)
	}
	if journal.BuildNumber != buildNumber {
		fmt.Fprintf(d.IO.ErrOut, "Journal %s is for build %s; starting a new run for build %s.\n", path, journal.BuildNumber, buildNumber)
		return nil, nil
	}
	return &journal, nil
}

// journalFileExists reports whether the journal file itself is present, so an
// unreadable journal is told apart from an unreadable directory above it.
func journalFileExists(root rootfs.Root, path string) bool {
	osRoot, err := root.OpenRoot()
	if err != nil {
		return false
	}
	defer osRoot.Close()
	_, err = osRoot.Lstat(path)
	return err == nil
}

func savePublishJournal(d *shared.Deps, path string, journal *publishJournal) error {
	journal.UpdatedAt = d.Now().UTC().Format(time.RFC3339)
	data, err := json.MarshalIndent(journal, "", "  ")
	if err != nil {
		return fmt.Errorf("record journal: %w", err)
	}
	root, err := publishJournalRoot(d)
	if err != nil {
		return fmt.Errorf("record journal %s: %w", path, err)
	}
	defer root.Close()
	if err := root.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("record journal %s: %w", path, err)
	}
	return nil
}

// publishRun tracks one `publish appstore` run against its journal: the
// journal from an earlier run (prior), the journal this run writes, and the
// per-step receipts. current is the step in progress, and unrecorded is set
// once the journal could not be written.
type publishRun struct {
	d          *shared.Deps
	path       string
	prior      *publishJournal
	journal    publishJournal
	steps      []asc.AppStorePublishStepReceipt
	current    string
	unrecorded bool
}

func (r *publishRun) start(step string) {
	if r != nil {
		r.current = step
	}
}

// finish records step: skipped-verified when App Store Connect already shows
// it done, redone with redoReason when an earlier run completed it but it no
// longer holds, and done otherwise. A journal that cannot be written warns once
// and leaves the step done.
func (r *publishRun) finish(step string, verified bool, redoReason string) {
	receipt := asc.AppStorePublishStepReceipt{
		Step:         step,
		Status:       publishStepDone,
		BuildID:      r.journal.BuildID,
		VersionID:    r.journal.VersionID,
		SubmissionID: r.journal.SubmissionID,
	}
	switch {
	case verified:
		receipt.Status = publishStepSkippedVerified
	case r.prior.done(step):
		receipt.Status = publishStepRedone
		receipt.Reason = redoReason
	}
	r.steps = append(r.steps, receipt)
	if !slices.Contains(r.journal.Completed, step) {
		r.journal.Completed = append(r.journal.Completed, step)
	}
	r.current = ""
	r.save()
}

// recordCommittedUpload saves the build upload err says was committed, so the
// next run waits for its build instead of uploading it again.
func (r *publishRun) recordCommittedUpload(err error) {
	committed, ok := errors.AsType[*committedUploadError](err)
	if r == nil || !ok {
		return
	}
	r.journal.BuildUploadID = committed.uploadID
	r.save()
}

func (r *publishRun) save() {
	if r.unrecorded {
		return
	}
	if err := savePublishJournal(r.d, r.path, &r.journal); err != nil {
		r.unrecorded = true
		fmt.Fprintf(r.d.IO.ErrOut, "Warning: %v; this run cannot be resumed from a journal.\n", err)
	}
}

// recordedPath is the journal path, or "" when no journal was loaded or
// written, or once the journal could not be written.
func (r *publishRun) recordedPath() string {
	if r.unrecorded || (r.prior.empty() && r.journal.empty()) {
		return ""
	}
	return r.path
}

func (r *publishRun) fail(step, fix string) {
	r.steps = append(r.steps, asc.AppStorePublishStepReceipt{
		Step:         step,
		Status:       publishStepFailed,
		BuildID:      r.journal.BuildID,
		VersionID:    r.journal.VersionID,
		SubmissionID: r.journal.SubmissionID,
		Fix:          fix,
	})
}

func (r *publishRun) priorDone(step string) bool {
	return r != nil && r.prior.done(step)
}

// journaledBuildInclude asks for what journaledBuildMatches compares.
var journaledBuildInclude = asc.WithBuildInclude([]string{"app", "preReleaseVersion"})

// journaledBuildMatches reports whether a journaled build is still the build
// this publish uploads. The build number alone can repeat in another version.
func journaledBuildMatches(build *asc.BuildResponse, appID, version, buildNumber, platform string) bool {
	var relationships struct {
		App asc.Relationship `json:"app"`
	}
	if len(build.Data.Relationships) > 0 && json.Unmarshal(build.Data.Relationships, &relationships) != nil {
		return false
	}
	var included []asc.Resource[asc.PrereleaseVersionAttributes]
	if len(build.Included) > 0 && json.Unmarshal(build.Included, &included) != nil {
		return false
	}
	for _, resource := range included {
		if resource.Type == asc.ResourceTypePreReleaseVersions &&
			!journaledValuesMatch(resource.Attributes.Version, string(resource.Attributes.Platform), version, platform) {
			return false
		}
	}
	return strings.TrimSpace(build.Data.Attributes.Version) == buildNumber && unknownOrEqual(relationships.App.Data.ID, appID)
}

func journaledValuesMatch(gotVersion, gotPlatform, version, platform string) bool {
	return (strings.TrimSpace(gotVersion) == "" || shared.IsEquivalentAppStoreVersion(version, gotVersion)) &&
		unknownOrEqual(gotPlatform, platform)
}

// unknownOrEqual lets a value App Store Connect left out pass.
func unknownOrEqual(got, want string) bool {
	got = strings.TrimSpace(got)
	return got == "" || strings.EqualFold(got, want)
}

// publishAppStoreNextCommand names the command that waits for App Review
// after a submission; publish appstore stops after submitting.
func publishAppStoreNextCommand(d *shared.Deps, appID, platform string) string {
	next := fmt.Sprintf("%s status --app %q --platform %s --until review-done", shared.NextCommandPrefix(), appID, platform)
	fmt.Fprintf(d.IO.ErrOut, "Submitted for review. To wait for App Review, run: %s\n", next)
	return next
}

func publishJournalsEnabled() bool {
	return publishJournalRootOverride != publishJournalsDisabled
}

// publishAppStoreRerunCommand is the command that resumes this publish from
// its journal, or "" when a flag value cannot be rendered.
func publishAppStoreRerunCommand(appID, artifactFlag, artifactPath, version, buildNumber, platform, metadataDir string, wait, submit bool) string {
	rootFlags, ok := shared.RootFlagsForNextCommand()
	if !ok {
		return ""
	}
	args := append(append([]string{"asc"}, rootFlags...), "publish", "appstore")
	values := [][2]string{{"--app", appID}, {"--" + artifactFlag, artifactPath}, {"--version", version}, {"--build-number", buildNumber}, {"--platform", platform}}
	if metadataDir != "" {
		values = append(values, [2]string{"--metadata-dir", metadataDir})
	}
	for _, value := range values {
		quoted, ok := shared.ShellQuote(value[1])
		if !ok {
			return ""
		}
		args = append(args, value[0], quoted)
	}
	command := strings.Join(args, " ")
	if wait {
		command += " --wait"
	}
	if submit {
		command += " --submit --confirm"
	}
	return command
}
