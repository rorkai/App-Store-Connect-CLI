package shared

import (
	"context"
	"errors"
	"net/http"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// CategorySlot is a top-level category value and, in the caller's own
// wording, the input that set it and the first subcategory input under it.
type CategorySlot struct {
	Value            string
	Input            string
	SubcategoryInput string
}

const subcategoryAsCategoryHint JSONHint = "SUBCATEGORY is a subcategory of PARENT; set CATEGORY_INPUT to PARENT and SUBCATEGORY_INPUT to SUBCATEGORY."

// WithSubcategoryParentHint names the parent category when App Store Connect
// refuses an app info category relationship because primary or secondary
// holds a subcategory. A subcategory of the primary category belongs under the
// primary. Any other error, or a value without a parent, is returned unchanged.
func WithSubcategoryParentHint(ctx context.Context, client *asc.Client, err error, primary, secondary CategorySlot) error {
	apiErr, ok := errors.AsType[*asc.APIError](err)
	if !ok || apiErr.StatusCode != http.StatusConflict || apiErr.Code != "ENTITY_ERROR.RELATIONSHIP.INVALID" {
		return err
	}
	for _, slot := range []CategorySlot{primary, secondary} {
		if slot.Value == "" {
			continue
		}
		parent, parentErr := client.GetAppCategoryParent(ctx, slot.Value)
		if parentErr != nil || parent == nil || parent.Data.ID == "" {
			continue
		}
		target := slot
		if slot == secondary && parent.Data.ID == primary.Value {
			target = primary
		}
		return WithDiagnostic(WithRecoveryTemplate(err, subcategoryAsCategoryHint,
			"SUBCATEGORY_INPUT", target.SubcategoryInput,
			"CATEGORY_INPUT", target.Input,
			"SUBCATEGORY", sanitizeAmbiguousText(slot.Value),
			"PARENT", sanitizeAmbiguousText(parent.Data.ID),
		), DiagnosticInvalidInput, slot.Input)
	}
	return err
}
