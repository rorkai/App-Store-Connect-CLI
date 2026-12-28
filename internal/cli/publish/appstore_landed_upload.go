package publish

import (
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const (
	appStoreAttachTemplate = "asc versions attach-build --app APP_ID --version VERSION --build-number BUILD_NUMBER --platform PLATFORM"
	appStoreSubmitTemplate = "asc review submit --app APP_ID --version VERSION --build-number BUILD_NUMBER --platform PLATFORM --confirm"
	appStoreStageTemplate  = "asc release stage --app APP_ID --version VERSION --build-id BUILD_ID --platform PLATFORM --metadata-dir METADATA_DIR --confirm"

	appStoreStepsJSONHint = "Once the build is processed, attach it with " + appStoreAttachTemplate + ". To apply metadata too, use " + appStoreStageTemplate + ". To submit it for review, run " + appStoreSubmitTemplate + "."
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
// again would be refused or upload a second build. uploadedBuildID is the
// build a local-build run already uploaded, or "".
func (c appStoreContinuation) explain(err error, localBuild bool, uploadedBuildID string) error {
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return err
	}
	if refused, ok := errors.AsType[*landedUploadError](err); ok {
		return shared.WithRecoveryHints(err, landedUploadLead+c.steps(refused.landed.BuildID), landedUploadLead+appStoreStepsJSONHint)
	}
	if !localBuild {
		return err
	}
	if committed, ok := errors.AsType[*committedUploadError](err); ok {
		if diagnostic, ok := shared.DiagnosticFromError(err); ok && diagnostic.Code == shared.DiagnosticStateNotReady {
			return err
		}
		err = fmt.Errorf("build upload %q for version %s build %s is committed, but its build was not found yet: %w", committed.uploadID, committed.version, committed.buildNumber, err)
	} else if uploadedBuildID == "" {
		return err
	}
	if _, hinted := errors.AsType[*shared.HintedError](err); hinted {
		return err
	}
	return shared.WithRecoveryHints(err, committedUploadLead+c.steps(uploadedBuildID), committedUploadLead+appStoreStepsJSONHint)
}

func (c appStoreContinuation) steps(buildID string) string {
	selector := []string{"--app", c.appID, "--version", c.version, "--build-number", c.buildNumber, "--platform", c.platform}
	render := func(template string, args ...string) string {
		return "`" + renderPublishCommand(template, shared.RootFlagsForNextCommand, args) + "`"
	}
	var commands []string
	if buildID == "" {
		commands = append(commands, render(testFlightWaitTemplate, append([]string{"builds", "wait"}, selector...)...))
		buildID = "BUILD_ID"
	}
	if c.metadataDir != "" {
		commands = append(commands, render(appStoreStageTemplate, "release", "stage", "--app", c.appID, "--version", c.version, "--build-id", buildID, "--platform", c.platform, "--metadata-dir", c.metadataDir, "--confirm"))
	} else if !c.submit {
		commands = append(commands, render(appStoreAttachTemplate, append([]string{"versions", "attach-build"}, selector...)...))
	}
	if c.submit {
		commands = append(commands, render(appStoreSubmitTemplate, append(append([]string{"review", "submit"}, selector...), "--confirm")...))
	}
	return "Continue with " + strings.Join(commands, ", then ") + "."
}
