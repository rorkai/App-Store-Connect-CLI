package submit

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

// NotReviewableCode is Apple's 409 code on POST
// /v1/reviewSubmissionItems when the item itself cannot be reviewed; the
// reasons arrive as meta.associatedErrors keyed by the resource that blocks it.
const NotReviewableCode = "STATE_ERROR.ENTITY_STATE_INVALID"

var reviewItemOnAnotherSubmissionPattern = &lazyregexp.Regexp{Expr: `already (?:added to|in) another reviewSubmission with id ([0-9A-Za-z-]+)`}

// NotReviewableHints points at the associated errors Apple already listed
// and the read that explains the common ones; retry names the step to repeat
// once they are fixed.
func NotReviewableHints(apiErr *asc.APIError, itemType asc.ReviewSubmissionItemType, itemID, retry string) (string, shared.JSONHint) {
	var hint string
	recovery := shared.JSONHint("Inspect the item's review requirements in App Store Connect and fix any blockers, then " + retry + ".")
	if AssociatedErrorsMention(apiErr, reviewItemEmbeddedAssetText) {
		// Fixing the errors and adding the asset again cannot work, so this
		// replaces the generic advice; the additions below still apply.
		hint = reviewItemEmbeddedAssetHint
		recovery = "This asset is reviewed with the app version where it is placed. Verify that version and build, then use asc review submit --app APP_ID --version-id VERSION_ID --build-id BUILD_ID --confirm when ready."
	} else {
		hint = "App Store Connect cannot review this item yet: fix the associated errors listed above, then " + retry + "."
		if itemType == asc.ReviewSubmissionItemTypeAppStoreVersion {
			hint += fmt.Sprintf(" `asc validate --app APP_ID --version-id %s` lists what the version is missing.", itemID)
			recovery = shared.JSONHint("Run asc validate --app APP_ID --version-id VERSION_ID and address any failed requirements, then " + retry + ".")
		}
	}
	onAnotherSubmission := false
	for _, resource := range slices.Sorted(maps.Keys(apiErr.AssociatedErrors)) {
		for _, entry := range apiErr.AssociatedErrors[resource] {
			if match := reviewItemOnAnotherSubmissionPattern.FindStringSubmatch(entry.Detail); match != nil {
				onAnotherSubmission = true
				hint += fmt.Sprintf(" The item is already on submission %s: inspect it with `asc review submissions-get --id %s --include items`, and submit that one or remove the item from it with `asc review items remove`.", match[1], match[1])
			}
		}
	}
	if onAnotherSubmission {
		recovery = "The item is already on another submission. Find it with asc review submissions-list --app APP_ID --include items --paginate and inspect that submission before moving or resubmitting the item."
	}
	if AssociatedErrorsMention(apiErr, ComplianceRequirementText) {
		hint += " " + ComplianceRequirementHint
		recovery = ComplianceRequirementHint + " " + recovery
	}
	return hint, recovery
}

// reviewItemEmbeddedAssetText is in the associated error Apple lists for an
// Asset Library image that is locked to another review submission: "Asset is
// locked by an embedded review submission." It was reported for images placed
// on a version that went into review; submitting that version took them with
// it. There is nothing to fix on the asset, and adding it again cannot work.
const reviewItemEmbeddedAssetText = "locked by an embedded review submission"

const reviewItemEmbeddedAssetHint = "App Store Connect locks an asset that is placed on an app version (`asc asset-library placements create`) while that version is in, or goes into, a review submission; the asset is then reviewed with the version, not as its own item. Submit the version with `asc review submit --app APP_ID --version-id VERSION_ID --build-id BUILD_ID --confirm`, and the assets placed on it go with it."

// ComplianceRequirementText is in the associated error Apple lists on
// the app's appInfos, once per open requirement: "Cannot submit version due to
// unfulfilled compliance requirement."
const ComplianceRequirementText = "compliance requirement"

// ComplianceRequirementHint names the reads for both kinds of
// requirement App Store Connect can hold a submission on; they live on two
// separate web-session services and neither appears in the public API.
const ComplianceRequirementHint = "App Store Connect does not review the app until every compliance requirement has an answer. List the App Compliance requirements, such as the China mainland Security Assessment and AI Generated or Synthetic Content declarations, with `asc web apps compliance list --app APP_ID` and answer them with `asc web apps compliance set`; list the App Store Regulations & Permits declarations with `asc web apps declarations list --app APP_ID`."

// AssociatedErrorsMention reports whether an associated error of apiErr
// contains text, which must be lower case.
func AssociatedErrorsMention(apiErr *asc.APIError, text string) bool {
	for _, associated := range apiErr.AssociatedErrors {
		for _, entry := range associated {
			if strings.Contains(strings.ToLower(entry.Detail), text) {
				return true
			}
		}
	}
	return false
}

// withVersionNotReviewableHint explains Apple's 409 when the version cannot
// be added to a review submission: rerunning fails the same way until the
// associated errors are fixed.
func withVersionNotReviewableHint(err error, versionID string) error {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.StatusCode != http.StatusConflict || apiErr.Code != NotReviewableCode {
		return err
	}
	hint, recovery := NotReviewableHints(apiErr, asc.ReviewSubmissionItemTypeAppStoreVersion, versionID, "rerun the command")
	return shared.WithRecoveryHints(shared.WithDiagnostic(err, shared.DiagnosticStateNotReady, ""), hint, recovery)
}
