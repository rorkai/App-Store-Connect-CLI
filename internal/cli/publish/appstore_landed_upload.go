package publish

import (
	"errors"
	"flag"
	"fmt"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const (
	appStoreCreateTemplate   = "asc versions create --app APP_ID --version VERSION --platform PLATFORM --if-exists skip"
	appStoreAttachTemplate   = "asc versions attach-build --app APP_ID --version VERSION --build-number BUILD_NUMBER --platform PLATFORM --wait"
	appStoreSubmitTemplate   = "asc review submit --app APP_ID --version VERSION --build-number BUILD_NUMBER --platform PLATFORM --wait --confirm"
	appStoreMetadataTemplate = "asc metadata push --app APP_ID --version VERSION --platform PLATFORM --dir METADATA_DIR --dry-run"

	appStoreStepsJSONHint = "Make sure the version exists with " + appStoreCreateTemplate + ", then attach the build with " + appStoreAttachTemplate + ", or submit it with " + appStoreSubmitTemplate + ". If the metadata was not applied yet, do that before you submit; preview it with " + appStoreMetadataTemplate + ", which also shows app info changes when the folder has them."
)

// appStoreContinuation is the publish appstore run whose build App Store
// Connect already has, so that the remaining steps can be named.
type appStoreContinuation struct {
	appID       string
	version     string
	buildNumber string
	platform    string
	metadataDir string
	submit      bool
}

// explain adds the commands that finish the publish to err when running it
// again would be refused or upload a second build. localBuildUploaded reports
// that a local-build run already found the build it uploaded.
func (c appStoreContinuation) explain(err error, localBuild, localBuildUploaded bool) error {
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return err
	}
	if refused, ok := errors.AsType[*landedUploadError](err); ok {
		c.version, c.buildNumber = refused.version, refused.buildNumber
		return shared.WithRecoveryHints(err, landedUploadLead+c.steps(), landedUploadLead+appStoreStepsJSONHint)
	}
	if !localBuild || asc.IsBuildProcessingFailure(err) {
		return err
	}
	if committed, ok := errors.AsType[*committedUploadError](err); ok {
		if buildUploadRejected(err) {
			return err
		}
		c.version, c.buildNumber = committed.version, committed.buildNumber
		err = fmt.Errorf("build upload %q for version %s build %s is committed, but its build was not found yet: %w", committed.uploadID, committed.version, committed.buildNumber, err)
	} else if !localBuildUploaded {
		return err
	}
	if _, hinted := errors.AsType[*shared.HintedError](err); hinted {
		return withUploadedBuildSteps(err, c.steps(), appStoreStepsJSONHint)
	}
	return shared.WithRecoveryHints(err, committedUploadLead+c.steps(), committedUploadLead+appStoreStepsJSONHint)
}

// withUploadedBuildSteps adds steps to an err with a next step of its own,
// which may say to run the command again. A local-build run archives and
// uploads a second build then. The refusal of an opposite export compliance
// answer already names what to do after a local build.
func withUploadedBuildSteps(err error, steps string, jsonSteps shared.JSONHint) error {
	hinted, ok := errors.AsType[*shared.HintedError](err)
	if _, opposite := errors.AsType[*oppositeComplianceAnswerError](err); !ok || opposite {
		return err
	}
	jsonHint := uploadedBuildLead + jsonSteps
	if carried := shared.CarriedJSONHint(err); carried != "" {
		jsonHint = carried + " " + jsonHint
	}
	return shared.WithRecoveryHints(err, hinted.Hint+" "+uploadedBuildLead+steps, jsonHint)
}

func (c appStoreContinuation) steps() string {
	render := func(template string, args ...string) string {
		return "`" + renderPublishCommand(template, args) + "`"
	}
	create := render(appStoreCreateTemplate, "versions", "create", "--app", c.appID, "--version", c.version, "--platform", c.platform, "--if-exists", "skip")
	finish := render(appStoreAttachTemplate, "versions", "attach-build", "--app", c.appID, "--version", c.version, "--build-number", c.buildNumber, "--platform", c.platform, "--wait")
	if c.submit {
		finish = render(appStoreSubmitTemplate, "review", "submit", "--app", c.appID, "--version", c.version, "--build-number", c.buildNumber, "--platform", c.platform, "--wait", "--confirm")
	}
	steps := "Continue with " + create + ", then " + finish + "."
	if c.metadataDir != "" {
		steps += " If the metadata was not applied yet, do that before the last step; preview it with " + render(appStoreMetadataTemplate, "metadata", "push", "--app", c.appID, "--version", c.version, "--platform", c.platform, "--dir", c.metadataDir, "--dry-run") + ", which also shows app info changes when the folder has them."
	}
	return steps
}
