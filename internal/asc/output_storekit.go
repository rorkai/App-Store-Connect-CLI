package asc

import (
	"encoding/json"
	"strconv"
)

// StoreKitAccountTokenResult acknowledges a successful account association.
type StoreKitAccountTokenResult struct {
	OriginalTransactionID string `json:"originalTransactionId"`
	AppAccountToken       string `json:"appAccountToken"`
	Updated               bool   `json:"updated"`
}

// StoreKitConsumptionResult acknowledges accepted consumption data, not a
// refund decision.
type StoreKitConsumptionResult struct {
	TransactionID string `json:"transactionId"`
	Submitted     bool   `json:"submitted"`
}

// StoreKitFinishResult acknowledges that Apple accepted transaction finishing.
type StoreKitFinishResult struct {
	TransactionID string `json:"transactionId"`
	Finished      bool   `json:"finished"`
}

// StoreKitSeatUnclaimResult acknowledges a released seat claim.
type StoreKitSeatUnclaimResult struct {
	OriginalTransactionID string `json:"originalTransactionId"`
	SeatClaimID           string `json:"seatClaimId"`
	Unclaimed             bool   `json:"unclaimed"`
}

// StoreKitSeatAssociateResult acknowledges the customer named for a seat claim.
type StoreKitSeatAssociateResult struct {
	OriginalTransactionID string `json:"originalTransactionId"`
	SeatClaimID           string `json:"seatClaimId"`
	AppTransactionID      string `json:"appTransactionId"`
	Associated            bool   `json:"associated"`
}

// StoreKitNotification is a decoded App Store Server Notifications V2
// signedPayload. Verified is false when signatures were not checked.
type StoreKitNotification struct {
	Verified         bool            `json:"verified"`
	NotificationType string          `json:"notificationType"`
	Subtype          string          `json:"subtype,omitempty"`
	NotificationUUID string          `json:"notificationUUID,omitempty"`
	Environment      string          `json:"environment,omitempty"`
	BundleID         string          `json:"bundleId,omitempty"`
	Payload          json.RawMessage `json:"payload"`
	Transaction      json.RawMessage `json:"transaction,omitempty"`
	RenewalInfo      json.RawMessage `json:"renewalInfo,omitempty"`
	AppTransaction   json.RawMessage `json:"appTransaction,omitempty"`
}

func storeKitNotificationRows(result *StoreKitNotification) ([]string, [][]string) {
	return []string{"Verified", "Notification Type", "Subtype", "Environment", "Bundle ID", "Notification UUID"},
		[][]string{{strconv.FormatBool(result.Verified), result.NotificationType, result.Subtype, result.Environment, result.BundleID, result.NotificationUUID}}
}

func storeKitAccountTokenRows(result *StoreKitAccountTokenResult) ([]string, [][]string) {
	return []string{"Original Transaction ID", "App Account Token", "Updated"}, [][]string{{result.OriginalTransactionID, result.AppAccountToken, strconv.FormatBool(result.Updated)}}
}

func storeKitConsumptionRows(result *StoreKitConsumptionResult) ([]string, [][]string) {
	return []string{"Transaction ID", "Submitted"}, [][]string{{result.TransactionID, strconv.FormatBool(result.Submitted)}}
}

func storeKitFinishRows(result *StoreKitFinishResult) ([]string, [][]string) {
	return []string{"Transaction ID", "Finished"}, [][]string{{result.TransactionID, strconv.FormatBool(result.Finished)}}
}

func storeKitSeatUnclaimRows(result *StoreKitSeatUnclaimResult) ([]string, [][]string) {
	return []string{"Original Transaction ID", "Seat Claim ID", "Unclaimed"}, [][]string{{result.OriginalTransactionID, result.SeatClaimID, strconv.FormatBool(result.Unclaimed)}}
}

func storeKitSeatAssociateRows(result *StoreKitSeatAssociateResult) ([]string, [][]string) {
	return []string{"Original Transaction ID", "Seat Claim ID", "App Transaction ID", "Associated"}, [][]string{{result.OriginalTransactionID, result.SeatClaimID, result.AppTransactionID, strconv.FormatBool(result.Associated)}}
}
