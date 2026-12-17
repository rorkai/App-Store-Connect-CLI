package shared

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// EncodedPriceID is what Apple encodes into in-app purchase and subscription
// price and price point IDs: base64 of {"s":product,"t":territory,"p":tier},
// with "sd" and "ed" start and end seconds on prices.
type EncodedPriceID struct {
	ProductID        string
	TerritoryID      string
	PricePointID     string
	StartDateSeconds float64
	EndDateSeconds   float64
}

// ErrPriceIDPayload reports a base64 price ID whose content is not Apple's
// price ID JSON.
var ErrPriceIDPayload = errors.New("price ID does not hold Apple's encoded price fields")

// ParsePriceID decodes an Apple-encoded price or price point ID, padded or
// not, in either base64 alphabet. It returns the base64 error when id is not
// base64, and ErrPriceIDPayload when the decoded bytes are not the JSON
// payload.
func ParsePriceID(id string) (EncodedPriceID, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(id), "=")
	decoded, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(trimmed)
		if err != nil {
			return EncodedPriceID{}, err
		}
	}
	var payload struct {
		ProductID        string  `json:"s"`
		TerritoryID      string  `json:"t"`
		PricePointID     string  `json:"p"`
		StartDateSeconds float64 `json:"sd"`
		EndDateSeconds   float64 `json:"ed"`
	}
	if err := json.Unmarshal(decoded, &payload); err != nil {
		return EncodedPriceID{}, ErrPriceIDPayload
	}
	return EncodedPriceID{
		ProductID:        strings.TrimSpace(payload.ProductID),
		TerritoryID:      strings.ToUpper(strings.TrimSpace(payload.TerritoryID)),
		PricePointID:     strings.TrimSpace(payload.PricePointID),
		StartDateSeconds: payload.StartDateSeconds,
		EndDateSeconds:   payload.EndDateSeconds,
	}, nil
}

// DecodePriceID is ParsePriceID for callers that treat any other ID as
// opaque. It reports false for an empty or non-encoded ID.
func DecodePriceID(id string) (EncodedPriceID, bool) {
	if strings.TrimSpace(id) == "" {
		return EncodedPriceID{}, false
	}
	decoded, err := ParsePriceID(id)
	return decoded, err == nil
}

// PricePointKey returns the tier code inside an Apple-encoded price or price
// point ID, so the two compare equal; other IDs compare as given.
func PricePointKey(id string) string {
	if decoded, ok := DecodePriceID(id); ok && decoded.PricePointID != "" {
		return decoded.PricePointID
	}
	return strings.TrimSpace(id)
}

// PricePointTerritoryError rejects, before any request, a --price-point-id
// that Apple encoded for a territory other than the one the command prices.
// listCommand lists the product's price points without its --territory flag.
func (d *Deps) PricePointTerritoryError(pricePointID, territoryFlag, territory, listCommand string) error {
	decoded, ok := DecodePriceID(pricePointID)
	if !ok || decoded.TerritoryID == "" || decoded.TerritoryID == territory {
		return nil
	}
	return WithDiagnostic(d.InvalidUsageErrorf("--price-point-id is a %s price point, but %s is %s; pass a %s price point from %s --territory %s", decoded.TerritoryID, territoryFlag, territory, territory, listCommand, territory), DiagnosticInvalidInput, "--price-point-id")
}

// ForeignProductPricePoint decodes a price point ID that Apple encoded for a
// product other than productID, and reports false for any other ID.
func ForeignProductPricePoint(pricePointID, productID string) (EncodedPriceID, bool) {
	decoded, ok := DecodePriceID(pricePointID)
	if !ok || decoded.ProductID == "" || decoded.ProductID == productID || decoded.PricePointID == "" {
		return EncodedPriceID{}, false
	}
	return decoded, true
}

// MatchForeignProductPricePoint returns productID's price point at the tier of
// foreign, the price point another product's ID names. Apple encodes the
// product into each price point ID, so an ID copied from another product
// names the same price on this one. productKind names the product in the
// error; hint and jsonHint name the command that lists its price points.
func MatchForeignProductPricePoint(tiers []TierEntry, foreign EncodedPriceID, productKind, productID, territory, hint string, jsonHint JSONHint) (string, error) {
	for _, tier := range tiers {
		if PricePointKey(tier.PricePointID) == foreign.PricePointID {
			return tier.PricePointID, nil
		}
	}
	return "", WithJSONRecoveryHint(
		&HintedError{
			Err:  WithDiagnostic(NewValidationError(fmt.Errorf("--price-point-id belongs to %s %s and matches no %s price point of %s %s", productKind, foreign.ProductID, territory, productKind, productID)), DiagnosticInvalidInput, "--price-point-id"),
			Hint: hint,
		},
		jsonHint,
	)
}
