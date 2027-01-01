package asc

import (
	"fmt"
	"strings"
)

func offerCodeOneTimeUseCodeRow(id string, numberOfCodes int, expirationDate, createdDate string, active bool, environment string) []string {
	return []string{
		SanitizeTerminalText(id),
		fmt.Sprintf("%d", numberOfCodes),
		SanitizeTerminalText(expirationDate),
		SanitizeTerminalText(createdDate),
		fmt.Sprintf("%t", active),
		SanitizeTerminalText(environment),
	}
}

func offerCodesRows(resp *SubscriptionOfferCodeOneTimeUseCodesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Codes", "Expires", "Created", "Active", "Environment"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		attrs := item.Attributes
		rows = append(rows, offerCodeOneTimeUseCodeRow(item.ID, attrs.NumberOfCodes, attrs.ExpirationDate, attrs.CreatedDate, attrs.Active, attrs.Environment))
	}
	return headers, rows
}

func subscriptionOfferCodesRows(resp *SubscriptionOfferCodesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Name", "Customer Eligibilities", "Offer Eligibility", "Duration", "Mode", "Periods", "Total Codes", "Production Codes", "Sandbox Codes", "Active", "Auto Renew", "Target Plan Type"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		attrs := item.Attributes
		rows = append(rows, []string{
			SanitizeTerminalText(item.ID),
			SanitizeTerminalText(compactWhitespace(attrs.Name)),
			SanitizeTerminalText(formatOfferCodeCustomerEligibilities(attrs.CustomerEligibilities)),
			SanitizeTerminalText(string(attrs.OfferEligibility)),
			SanitizeTerminalText(string(attrs.Duration)),
			SanitizeTerminalText(string(attrs.OfferMode)),
			attributeCell(item, "numberOfPeriods", attrs.NumberOfPeriods),
			attributeCell(item, "totalNumberOfCodes", attrs.TotalNumberOfCodes),
			attributeCell(item, "productionCodeCount", attrs.ProductionCodeCount),
			attributeCell(item, "sandboxCodeCount", attrs.SandboxCodeCount),
			attributeCell(item, "active", attrs.Active),
			formatOptionalBool(attrs.AutoRenewEnabled),
			SanitizeTerminalText(string(attrs.TargetSubscriptionPlanType)),
		})
	}
	return headers, rows
}

func formatOfferCodeCustomerEligibilities(values []SubscriptionCustomerEligibility) string {
	if len(values) == 0 {
		return ""
	}
	labels := make([]string, 0, len(values))
	for _, value := range values {
		labels = append(labels, string(value))
	}
	return strings.Join(labels, ", ")
}
