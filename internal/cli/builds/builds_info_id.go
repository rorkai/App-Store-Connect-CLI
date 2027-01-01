package builds

import (
	"context"
	"sync"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// buildIDLookupTimeout bounds the reads that find out what a wrong --build-id
// names, so they do not hold back the error.
const buildIDLookupTimeout = 5 * time.Second

// withBuildInfoIDRecovery says what a --build-id that names no build is, when
// its shape or a read of another resource with that ID shows it. app is the
// value of --app, or "" when the caller did not pass it. An error that is
// already classified, such as an app that was not found, stays as it is.
func withBuildInfoIDRecovery(ctx context.Context, client *asc.Client, app, buildID string, err error) error {
	if buildID == "" || !asc.IsNotFound(err) {
		return err
	}
	if _, ok := shared.DiagnosticFromError(err); ok {
		return err
	}
	hint, placeholder := describeWrongBuildID(ctx, client, app, buildID)
	quoted, ok := shared.ShellQuote(buildID)
	if hint == "" || !ok {
		return withBuildIDNotFoundRecovery(err)
	}
	replacements := []string{placeholder, quoted}
	if app != "" {
		quotedApp, ok := shared.ShellQuote(app)
		if !ok {
			return withBuildIDNotFoundRecovery(err)
		}
		replacements = append(replacements, "APP_ID", quotedApp)
	}
	return shared.WithDiagnostic(shared.WithRecoveryTemplate(err, hint, replacements...), shared.DiagnosticResourceNotFound, "--build-id")
}

// describeWrongBuildID returns the hint for buildID, or "" when nothing shows
// what it is, and the placeholder that stands for buildID in the hint.
// A command that checks the app of what it selects keeps --app when app is set.
func describeWrongBuildID(ctx context.Context, client *asc.Client, app, buildID string) (shared.JSONHint, string) {
	if shared.IsAppStoreVersionString(buildID) {
		return "This is a number, and --build-id takes the build's ID. If it is a build number, use asc builds info --app APP_ID --build-number BUILD_NUMBER --platform PLATFORM.", "BUILD_NUMBER"
	}

	ctx, cancel := context.WithTimeout(ctx, buildIDLookupTimeout)
	defer cancel()
	var upload *asc.BuildUploadResponse
	var preRelease, version bool
	var reads sync.WaitGroup
	reads.Go(func() {
		if resp, err := client.GetBuildUpload(ctx, buildID); err == nil {
			upload = resp
		}
	})
	reads.Go(func() {
		_, err := client.GetPreReleaseVersion(ctx, buildID)
		preRelease = err == nil
	})
	reads.Go(func() {
		_, err := client.GetAppStoreVersion(ctx, buildID)
		version = err == nil
	})
	reads.Wait()

	switch {
	case shared.BuildUploadFailureError(upload) != nil:
		return "This is the ID of a build upload that failed, so it has no build. Read the reason with asc builds uploads view --id UPLOAD_ID --output json.", "UPLOAD_ID"
	case upload != nil && app != "":
		return "This is the ID of a build upload. Get its build with asc builds wait --app APP_ID --build-id UPLOAD_ID, which also waits for a build that is not ready yet, or read the state of the upload with asc builds uploads view --id UPLOAD_ID.", "UPLOAD_ID"
	case upload != nil:
		return "This is the ID of a build upload. Get its build with asc builds wait --build-id UPLOAD_ID, which also waits for a build that is not ready yet, or read the state of the upload with asc builds uploads view --id UPLOAD_ID.", "UPLOAD_ID"
	case preRelease:
		return "This is the ID of a pre-release version. List its builds with asc testflight pre-release builds list --id PRE_RELEASE_VERSION_ID.", "PRE_RELEASE_VERSION_ID"
	case version:
		return "This is the ID of an App Store version. See its build with asc versions view --version-id VERSION_ID --include-build.", "VERSION_ID"
	}
	return "", ""
}
