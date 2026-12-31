package shared

import (
	"context"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// LandedBuildUpload identifies a build upload that App Store Connect accepted
// for an app, marketing version, build number, and platform. State is
// PROCESSING or COMPLETE. BuildID is empty until App Store Connect links the
// build it created from the upload.
type LandedBuildUpload struct {
	UploadID string
	State    string
	BuildID  string
}

// FindLandedBuildUpload returns the newest upload of version and buildNumber
// for appID and platform that reached PROCESSING or COMPLETE. App Store
// Connect rejects another upload with that identity, so a match means the
// artifact is already uploaded. It returns nil when no such upload is visible.
func FindLandedBuildUpload(ctx context.Context, client *asc.Client, appID, version, buildNumber string, platform asc.Platform) (*LandedBuildUpload, error) {
	buildNumber = strings.TrimSpace(buildNumber)
	uploads, err := client.GetBuildUploads(
		ctx, appID,
		asc.WithBuildUploadsCFBundleVersions([]string{buildNumber}),
		asc.WithBuildUploadsCFBundleShortVersionStrings(EquivalentAppStoreVersions(version)),
		asc.WithBuildUploadsPlatforms([]string{string(platform)}),
		asc.WithBuildUploadsStates([]string{"PROCESSING", "COMPLETE"}),
		asc.WithBuildUploadsSort("-uploadedDate"),
		asc.Limit[asc.BuildUploadsOption](200),
	)
	if err != nil {
		return nil, err
	}
	for _, upload := range uploads.Data {
		uploadID := strings.TrimSpace(upload.ID)
		if uploadID == "" ||
			strings.TrimSpace(upload.Attributes.CFBundleVersion) != buildNumber ||
			!IsEquivalentAppStoreVersion(version, upload.Attributes.CFBundleShortVersionString) ||
			!strings.EqualFold(strings.TrimSpace(string(upload.Attributes.Platform)), string(platform)) {
			continue
		}
		state := buildUploadState(&asc.BuildUploadResponse{Data: upload})
		if state != "PROCESSING" && state != "COMPLETE" {
			continue
		}
		landed := &LandedBuildUpload{UploadID: uploadID, State: state}
		if linked, err := getBuildUploadWithLinkedBuild(ctx, client, uploadID); err == nil {
			landed.BuildID, _ = buildIDForUpload(linked)
		}
		return landed, nil
	}
	return nil, nil
}
