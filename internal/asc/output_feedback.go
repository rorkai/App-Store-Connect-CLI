package asc

import (
	"strconv"
	"strings"
)

func feedbackHasScreenshots(resp *FeedbackResponse) bool {
	for _, item := range resp.Data {
		if len(item.Attributes.Screenshots) > 0 {
			return true
		}
	}
	return false
}

func formatScreenshotURLs(images []FeedbackScreenshotImage) string {
	if len(images) == 0 {
		return ""
	}
	urls := make([]string, 0, len(images))
	for _, image := range images {
		if strings.TrimSpace(image.URL) == "" {
			continue
		}
		urls = append(urls, image.URL)
	}
	return strings.Join(urls, ", ")
}

func feedbackRows(resp *FeedbackResponse) ([]string, [][]string) {
	hasScreenshots := feedbackHasScreenshots(resp)
	var headers []string
	if hasScreenshots {
		headers = []string{"Created", "Email", "Comment", "Screenshots"}
	} else {
		headers = []string{"Created", "Email", "Comment"}
	}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		if hasScreenshots {
			rows = append(rows, []string{
				SanitizeTerminalText(item.Attributes.CreatedDate),
				SanitizeTerminalText(item.Attributes.Email),
				compactWhitespace(item.Attributes.Comment),
				SanitizeTerminalText(formatScreenshotURLs(item.Attributes.Screenshots)),
			})
			continue
		}
		rows = append(rows, []string{
			SanitizeTerminalText(item.Attributes.CreatedDate),
			SanitizeTerminalText(item.Attributes.Email),
			compactWhitespace(item.Attributes.Comment),
		})
	}
	return headers, rows
}

func crashesRows(resp *CrashesResponse) ([]string, [][]string) {
	headers := []string{"Created", "Email", "Device", "OS", "Comment"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			SanitizeTerminalText(item.Attributes.CreatedDate),
			SanitizeTerminalText(item.Attributes.Email),
			SanitizeTerminalText(item.Attributes.DeviceModel),
			SanitizeTerminalText(item.Attributes.OSVersion),
			compactWhitespace(item.Attributes.Comment),
		})
	}
	return headers, rows
}

func reviewsRows(resp *ReviewsResponse) ([]string, [][]string) {
	headers := []string{"Created", "Rating", "Territory", "Title"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rating := "" // Ratings start at 1, so 0 means Apple did not send one.
		if item.Attributes.Rating != 0 {
			rating = strconv.Itoa(item.Attributes.Rating)
		}
		rows = append(rows, []string{
			SanitizeTerminalText(item.Attributes.CreatedDate),
			rating,
			SanitizeTerminalText(item.Attributes.Territory),
			compactWhitespace(item.Attributes.Title),
		})
	}
	return headers, rows
}

func betaCrashLogRows(resp *BetaCrashLogResponse) ([]string, [][]string) {
	return []string{"ID", "Log"}, [][]string{{resp.Data.ID, resp.Data.Attributes.LogText}}
}
