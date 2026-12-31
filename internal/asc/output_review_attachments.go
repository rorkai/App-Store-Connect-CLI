package asc

import (
	"fmt"
	"strings"
)

type appStoreReviewAttachmentField struct {
	Name  string
	Value string
}

func appStoreReviewAttachmentsRows(resp *AppStoreReviewAttachmentsResponse) ([]string, [][]string) {
	headers := []string{"ID", "File Name", "File Size", "Checksum", "Delivery State"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		attrs := item.Attributes
		rows = append(rows, []string{
			SanitizeTerminalText(item.ID),
			SanitizeTerminalText(fallbackValue(attrs.FileName)),
			formatAttachmentFileSize(attrs.FileSize),
			SanitizeTerminalText(fallbackValue(attrs.SourceFileChecksum)),
			SanitizeTerminalText(formatAppMediaAssetState(attrs.AssetDeliveryState)),
		})
	}
	return headers, rows
}

func appStoreReviewAttachmentRows(resp *AppStoreReviewAttachmentResponse) ([]string, [][]string) {
	fields := appStoreReviewAttachmentFields(resp)
	headers := []string{"Field", "Value"}
	rows := make([][]string, 0, len(fields))
	for _, field := range fields {
		rows = append(rows, []string{field.Name, field.Value})
	}
	return headers, rows
}

// AppStoreReviewAttachmentReplaceResult is an uploaded review attachment and
// the attachments that were deleted to make room for it.
type AppStoreReviewAttachmentReplaceResult struct {
	*AppStoreReviewAttachmentResponse
	ReplacedAttachmentIDs []string `json:"replacedAttachmentIds"`
}

func appStoreReviewAttachmentReplaceRows(result *AppStoreReviewAttachmentReplaceResult) ([]string, [][]string) {
	headers, rows := appStoreReviewAttachmentRows(result.AppStoreReviewAttachmentResponse)
	return headers, append(rows, []string{"Replaced Attachments", SanitizeTerminalText(strings.Join(result.ReplacedAttachmentIDs, ", "))})
}

func appStoreReviewAttachmentFields(resp *AppStoreReviewAttachmentResponse) []appStoreReviewAttachmentField {
	if resp == nil {
		return nil
	}
	attrs := resp.Data.Attributes
	return []appStoreReviewAttachmentField{
		{Name: "ID", Value: fallbackValue(resp.Data.ID)},
		{Name: "Type", Value: fallbackValue(string(resp.Data.Type))},
		{Name: "File Name", Value: fallbackValue(attrs.FileName)},
		{Name: "File Size", Value: formatAttachmentFileSize(attrs.FileSize)},
		{Name: "Source File Checksum", Value: fallbackValue(attrs.SourceFileChecksum)},
		{Name: "Delivery State", Value: formatAppMediaAssetState(attrs.AssetDeliveryState)},
	}
}

func formatAttachmentFileSize(size int64) string {
	if size <= 0 {
		return ""
	}
	return fmt.Sprintf("%d", size)
}
