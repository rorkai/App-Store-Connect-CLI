package assets

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
)

type screenshotResumeTarget struct {
	AppID          string
	LocalizationID string
	DisplayType    string
}

type screenshotResumeScopeKey struct{}

type screenshotResumeScope struct {
	mu                    sync.Mutex
	config                screenshotUploadConfig[asc.AppScreenshotUploadResult]
	setID                 string
	skipCandidates        []asc.Resource[asc.AppScreenshotAttributes]
	recordedUploads       map[string]bool
	members               map[string]bool
	verifiedOrder         []string
	unobservedReservation string
	// Reservations this run deleted that may still be listed until the
	// delete propagates. Each is dropped once both views stop listing it.
	deletedReservations map[string]bool
}

func prepareScreenshotResumeScope(ctx context.Context, d *shared.Deps, client *asc.Client, artifact screenshotUploadFailureArtifact, target screenshotResumeTarget) (context.Context, error) {
	appID, err := screenshotMutationAppID(d, target.AppID, "--resume")
	if err != nil {
		return ctx, err
	}
	if target.LocalizationID == "" || target.DisplayType == "" {
		return ctx, fmt.Errorf("--resume requires independently selected --version-localization and --device-type")
	}
	artifactDisplay := strings.TrimSpace(artifact.DisplayType)
	if artifactDisplay == "" && strings.TrimSpace(artifact.DeviceType) != "" {
		artifactDisplay, err = normalizeScreenshotDisplayType(artifact.DeviceType)
		if err != nil {
			return ctx, err
		}
		artifactDisplay = asc.CanonicalScreenshotDisplayTypeForAPI(artifactDisplay)
	}
	if artifact.VersionLocalizationID != target.LocalizationID || artifactDisplay != target.DisplayType {
		err := shared.NewValidationError(fmt.Errorf("cannot verify resume receipt against the independently selected localization and device"))
		return ctx, shared.WithDiagnostic(shared.WithJSONRecoveryHint(err, screenshotResumeTargetHint), shared.DiagnosticConflictingInput, "--version-localization")
	}
	scope := &screenshotResumeScope{
		config: screenshotUploadConfig[asc.AppScreenshotUploadResult]{
			Deps: d, Client: client, AppID: appID, LocalizationID: target.LocalizationID,
			DisplayType: target.DisplayType, Access: appStoreVersionScreenshotSetAccess, RequestContext: d.Timeout,
		},
		setID: artifact.SetID, members: make(map[string]bool),
	}
	replace := artifact.Replace || artifact.Replacement != nil
	items, order, err := replacementMembership(ctx, scope.config, scope.setID)
	if err != nil {
		return ctx, screenshotResumeReceiptRecovery(err, replace)
	}
	for _, id := range order {
		scope.members[id] = true
	}
	proposed := make(map[string]bool)
	for _, id := range artifact.OrderedIDs {
		if !scope.members[id] || proposed[id] {
			return ctx, screenshotResumeReceiptRecovery(screenshotStateConflict(errors.New("resume receipt has invalid screenshot order membership")), replace)
		}
		proposed[id] = true
	}
	for _, asset := range append(append([]screenshotPendingAsset{}, artifact.PendingAssets...), artifact.CleanupFailures...) {
		if !scope.members[asset.AssetID] {
			return ctx, screenshotResumeReceiptRecovery(screenshotStateConflict(fmt.Errorf("pending screenshot %q does not belong to the independently selected set", asset.AssetID)), replace)
		}
		proposed[asset.AssetID] = true
	}
	for _, result := range artifact.Results {
		if result.State == "deleted" {
			continue
		}
		if !scope.members[result.AssetID] {
			return ctx, screenshotResumeReceiptRecovery(screenshotStateConflict(fmt.Errorf("recorded screenshot %q does not belong to the independently selected set", result.AssetID)), replace)
		}
		if artifact.SkipExisting || artifact.Replace || artifact.Replacement != nil {
			proposed[result.AssetID] = true
		}
	}
	if !artifact.SkipExisting || len(artifact.Files) == 0 {
		for id := range scope.members {
			if !proposed[id] {
				return ctx, screenshotResumeReceiptRecovery(screenshotStateConflict(errors.New("live screenshot membership differs from the resume receipt; inspect the selected set before continuing")), replace)
			}
		}
	}
	if artifact.SkipExisting && !artifact.Replace && artifact.Replacement == nil && len(artifact.Files) > 0 {
		scope.skipCandidates = items
		scope.recordedUploads = make(map[string]bool)
		for _, asset := range artifact.PendingAssets {
			scope.recordedUploads[asset.AssetID] = true
		}
		for _, result := range artifact.Results {
			if result.State == "UPLOAD_COMPLETE" && !result.Skipped {
				scope.recordedUploads[result.AssetID] = true
			}
		}
	}
	return context.WithValue(ctx, screenshotResumeScopeKey{}, scope), nil
}

// A successful create can precede its appearance in either membership view,
// and a successful delete can precede its disappearance from them.
// All writes hold mu, so only the last reservation may still be propagating.
func (scope *screenshotResumeScope) verifyLiveMembership(ctx context.Context) error {
	const maxChecks = 3
	checks := 0
	_, err := asc.PollUntil(ctx, min(2*time.Second, asc.MediaPollInterval(ctx, 1)), func(ctx context.Context) (bool, bool, error) {
		checks++
		items, order, err := replacementMembership(ctx, scope.config, scope.setID)
		if err != nil && ((scope.unobservedReservation == "" && len(scope.deletedReservations) == 0) || !errors.Is(err, errScreenshotInventoryChanged)) {
			return false, false, err
		}
		// Each view has unique IDs. Every previously observed member must be in both.
		appearances := make(map[string]int, len(scope.members))
		for _, item := range items {
			appearances[item.ID]++
		}
		for _, id := range order {
			appearances[id]++
		}
		for id := range appearances {
			if !scope.members[id] && !scope.deletedReservations[id] {
				return false, false, screenshotStateConflict(errors.New("screenshot membership changed during resume"))
			}
		}
		for id := range scope.members {
			if appearances[id] != 2 && id != scope.unobservedReservation {
				return false, false, screenshotStateConflict(errors.New("screenshot membership changed during resume"))
			}
		}
		if id := scope.unobservedReservation; id != "" && appearances[id] != 2 {
			if checks == maxChecks {
				return false, false, screenshotStateNotReady(fmt.Errorf("screenshot reservation %q is not yet visible in both views of the selected set; retry after it appears", id))
			}
			return false, false, nil
		}
		scope.unobservedReservation = ""
		for id := range scope.deletedReservations {
			if appearances[id] == 0 {
				delete(scope.deletedReservations, id)
			}
		}
		scope.verifiedOrder = slices.DeleteFunc(order, func(id string) bool { return scope.deletedReservations[id] })
		return true, true, nil
	})
	return err
}

func lockScreenshotResumeScope(ctx context.Context, client *asc.Client, setID, assetID string, orderedIDs []string) (*screenshotResumeScope, func(), error) {
	scope, _ := ctx.Value(screenshotResumeScopeKey{}).(*screenshotResumeScope)
	if scope == nil {
		if resumed, _ := ctx.Value(screenshotResumeKey{}).(bool); resumed {
			return nil, nil, fmt.Errorf("screenshot resume requires an independently verified target")
		}
		return nil, func() {}, nil
	}
	scope.mu.Lock()
	reject := func(err error) (*screenshotResumeScope, func(), error) {
		scope.mu.Unlock()
		return nil, nil, err
	}
	if client != scope.config.Client || (setID != "" && setID != scope.setID) {
		return reject(fmt.Errorf("resume request does not match the independently selected screenshot set"))
	}
	if err := scope.verifyLiveMembership(ctx); err != nil {
		return reject(err)
	}
	if assetID != "" && !scope.members[assetID] {
		return reject(screenshotStateConflict(fmt.Errorf("screenshot %q does not belong to the independently selected set", assetID)))
	}
	if orderedIDs != nil {
		proposed := make(map[string]bool, len(orderedIDs))
		for _, id := range orderedIDs {
			if !scope.members[id] || proposed[id] {
				return reject(screenshotStateConflict(errors.New("resume order must contain every current screenshot exactly once")))
			}
			proposed[id] = true
		}
		if len(proposed) != len(scope.members) {
			return reject(screenshotStateConflict(errors.New("resume order must contain every current screenshot exactly once")))
		}
	}
	return scope, scope.mu.Unlock, nil
}

func getScopedAppScreenshot(ctx context.Context, client *asc.Client, assetID string) (*asc.AppScreenshotResponse, error) {
	if strings.TrimSpace(assetID) == "" {
		return nil, fmt.Errorf("screenshot ID is %w", inputerror.ErrRequired)
	}
	_, unlock, err := lockScreenshotResumeScope(ctx, client, "", assetID, nil)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return client.GetAppScreenshot(ctx, assetID)
}

type screenshotDeliveryPollKey struct{}

// screenshotDeliveryPoll lets concurrent uploads to one set share the requests
// that check processing: one read of the set answers a check of every
// screenshot in it.
type screenshotDeliveryPoll struct {
	setID  string
	mu     sync.Mutex
	unread map[string]asc.Resource[asc.AppScreenshotAttributes]
}

func (p *screenshotDeliveryPoll) read(ctx context.Context, client *asc.Client, assetID string) (*asc.AppScreenshotResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Callers check after their commit, so an entry still waiting for the
	// upload was read before it.
	if item, ok := p.unread[assetID]; !ok || screenshotSetState(item) == "AWAITING_UPLOAD" {
		response, err := client.GetAppScreenshots(ctx, p.setID)
		if err != nil {
			return nil, err
		}
		p.unread = make(map[string]asc.Resource[asc.AppScreenshotAttributes], len(response.Data))
		for _, item := range response.Data {
			p.unread[item.ID] = item
		}
	}
	item, ok := p.unread[assetID]
	delete(p.unread, assetID)
	if !ok || screenshotSetState(item) == "COMPLETE" && strings.TrimSpace(item.Attributes.SourceFileChecksum) == "" {
		return client.GetAppScreenshot(ctx, assetID)
	}
	return &asc.AppScreenshotResponse{Data: item}, nil
}

func screenshotSetState(item asc.Resource[asc.AppScreenshotAttributes]) string {
	if item.Attributes.AssetDeliveryState == nil {
		return ""
	}
	return strings.ToUpper(strings.TrimSpace(item.Attributes.AssetDeliveryState.State))
}

// Delivery polls read the asset from its independently selected set. The initial
// pending-asset read and each mutation still verify the full ownership chain.
func getScreenshotDelivery(ctx context.Context, client *asc.Client, assetID string) (*asc.AppScreenshotResponse, error) {
	scope, _ := ctx.Value(screenshotResumeScopeKey{}).(*screenshotResumeScope)
	if scope == nil {
		if poll, _ := ctx.Value(screenshotDeliveryPollKey{}).(*screenshotDeliveryPoll); poll != nil && !screenshotNoWaitFromContext(ctx) {
			return poll.read(ctx, client, assetID)
		}
		return getScopedAppScreenshot(ctx, client, assetID)
	}
	scope.mu.Lock()
	known := client == scope.config.Client && scope.members[assetID]
	scope.mu.Unlock()
	if !known {
		return nil, screenshotStateConflict(fmt.Errorf("screenshot %q does not belong to the independently selected set", assetID))
	}
	response, err := getScopedAppScreenshots(ctx, client, scope.setID, scope.config.RequestContext)
	if err != nil {
		return nil, err
	}
	var found *asc.AppScreenshotResponse
	for _, item := range response.Data {
		if item.ID == assetID {
			if item.Type != asc.ResourceTypeAppScreenshots || found != nil {
				return nil, screenshotUnverifiableResponse(fmt.Errorf("cannot verify screenshot %q in selected set", assetID))
			}
			found = &asc.AppScreenshotResponse{Data: item}
		}
	}
	if found == nil {
		return nil, screenshotStateConflict(fmt.Errorf("screenshot %q is missing from the selected set", assetID))
	}
	if screenshotSetState(found.Data) == "COMPLETE" && strings.TrimSpace(found.Data.Attributes.SourceFileChecksum) == "" {
		read, err := getScopedAppScreenshot(ctx, client, assetID)
		if err == nil && (read.Data.ID != assetID || read.Data.Type != asc.ResourceTypeAppScreenshots) {
			err = screenshotUnverifiableResponse(fmt.Errorf("cannot verify screenshot %q in its own response", assetID))
		}
		return read, err
	}
	return found, nil
}

func createScopedAppScreenshot(ctx context.Context, client *asc.Client, setID, fileName string, fileSize int64) (*asc.AppScreenshotResponse, error) {
	scope, unlock, err := lockScreenshotResumeScope(ctx, client, setID, "", nil)
	if err != nil {
		return nil, err
	}
	defer unlock()
	response, err := client.CreateAppScreenshot(ctx, setID, fileName, fileSize)
	if err == nil && scope != nil {
		if response == nil || strings.TrimSpace(response.Data.ID) == "" {
			return nil, screenshotUnverifiableResponse(errors.New("screenshot reservation response is missing its ID"))
		}
		if response.Data.Type != asc.ResourceTypeAppScreenshots || scope.members[response.Data.ID] {
			return nil, screenshotUnverifiableResponse(errors.New("screenshot reservation response does not identify a new screenshot"))
		}
		scope.members[response.Data.ID] = true
		scope.unobservedReservation = response.Data.ID
	}
	return response, asc.WithUploadPhase(asc.UploadPhaseReserve, err)
}

// deleteScopedAppScreenshotReservation deletes a reservation this run created
// and never committed, and drops it from the resume scope so sibling uploads
// still match the live set.
func deleteScopedAppScreenshotReservation(ctx context.Context, client *asc.Client, assetID string) error {
	scope, _ := ctx.Value(screenshotResumeScopeKey{}).(*screenshotResumeScope)
	if scope == nil {
		return client.DeleteAppScreenshot(ctx, assetID)
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	err := client.DeleteAppScreenshot(ctx, assetID)
	if err == nil || asc.IsNotFound(err) {
		delete(scope.members, assetID)
		if scope.unobservedReservation == assetID {
			scope.unobservedReservation = ""
		}
		if scope.deletedReservations == nil {
			scope.deletedReservations = make(map[string]bool)
		}
		scope.deletedReservations[assetID] = true
	}
	return err
}

func commitScopedAppScreenshot(ctx context.Context, client *asc.Client, assetID, checksum string) (*asc.AppScreenshotResponse, error) {
	if strings.TrimSpace(assetID) == "" {
		return nil, fmt.Errorf("screenshot ID is %w", inputerror.ErrRequired)
	}
	_, unlock, err := lockScreenshotResumeScope(ctx, client, "", assetID, nil)
	if err != nil {
		return nil, err
	}
	defer unlock()
	response, err := client.UpdateAppScreenshot(ctx, assetID, true, checksum)
	return response, asc.WithUploadPhase(asc.UploadPhaseCommit, err)
}

const screenshotResumeTargetHint = "Pass the --version-localization and --device-type that the failed upload used. They are versionLocalizationId and displayType in the --resume file."

// screenshotResumeReceiptRecovery adds the cleanup steps to a resume receipt
// that no longer matches the selected set. Other errors are returned unchanged.
func screenshotResumeReceiptRecovery(err error, replace bool) error {
	if diagnostic, ok := shared.DiagnosticFromError(err); !ok || diagnostic.Code != shared.DiagnosticResourceConflict || shared.JSONRecoveryHint(err) != "" {
		return err
	}
	jsonHint := "The selected screenshot set no longer matches this resume receipt. " + screenshotCleanupJSONHint(replace)
	return shared.WithJSONRecoveryHint(&shared.HintedError{Err: err, Hint: screenshotCleanupHint(replace)}, jsonHint)
}
