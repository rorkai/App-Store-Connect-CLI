package builds

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// buildIDLookupTimeout bounds the reads that find out what a wrong --build-id
// names, so they do not hold back the error.
const buildIDLookupTimeout = 5 * time.Second

// withBuildInfoIDRecovery says what a --build-id that names no build is, when
// its shape or a read of another resource with that ID shows it.
func withBuildInfoIDRecovery(ctx context.Context, client *asc.Client, buildID string, err error) error {
	if buildID == "" || !asc.IsNotFound(err) {
		return err
	}
	hint, id := describeWrongBuildID(ctx, client, buildID)
	if hint == "" {
		return withBuildIDNotFoundRecovery(err)
	}
	quoted, ok := shared.ShellQuote(id)
	if !ok {
		return withBuildIDNotFoundRecovery(err)
	}
	return shared.WithDiagnostic(shared.WithRecoveryTemplate(err, hint, "FOUND_ID", quoted), shared.DiagnosticResourceNotFound, "--build-id")
}

// describeWrongBuildID returns the hint for buildID, or "" when nothing shows
// what it is, and the ID that replaces FOUND_ID in the hint.
func describeWrongBuildID(ctx context.Context, client *asc.Client, buildID string) (shared.JSONHint, string) {
	if strings.Trim(buildID, "0123456789.") == "" {
		return "This is a number, and --build-id takes the build's ID. If it is a build number, use asc builds info --app APP_ID --build-number FOUND_ID --platform PLATFORM.", buildID
	}

	ctx, cancel := context.WithTimeout(ctx, buildIDLookupTimeout)
	defer cancel()
	var upload *asc.BuildUploadResponse
	var preRelease, version bool
	var reads sync.WaitGroup
	reads.Go(func() {
		if resp, err := client.GetBuildUpload(ctx, buildID, asc.WithBuildUploadInclude([]string{"build"})); err == nil {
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
	case upload != nil:
		if linked, err := shared.BuildIDForUpload(upload); err == nil && linked != "" {
			return "This is the ID of a build upload. Its build is asc builds info --build-id FOUND_ID.", linked
		}
		return "This is the ID of a build upload that has no build yet. Read its state with asc builds uploads view --id FOUND_ID, or wait for its build with asc builds wait --build-id FOUND_ID.", buildID
	case preRelease:
		return "This is the ID of a pre-release version. List its builds with asc testflight pre-release builds list --id FOUND_ID.", buildID
	case version:
		return "This is the ID of an App Store version. See its build with asc versions view --version-id FOUND_ID --include-build.", buildID
	}
	return "", ""
}
