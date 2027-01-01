package asc

import "fmt"

// SalesReportResult represents CLI output for sales report downloads.
type SalesReportResult struct {
	VendorNumber     string `json:"vendorNumber"`
	ReportType       string `json:"reportType"`
	ReportSubType    string `json:"reportSubType"`
	Frequency        string `json:"frequency"`
	ReportDate       string `json:"reportDate"`
	Version          string `json:"version,omitempty"`
	Available        *bool  `json:"available,omitempty"`
	FilePath         string `json:"filePath"`
	FileSize         int64  `json:"fileSize"`
	Decompressed     bool   `json:"decompressed"`
	DecompressedPath string `json:"decompressedPath,omitempty"`
	DecompressedSize int64  `json:"decompressedSize,omitempty"`
}

// Statuses of a report in a SalesReportRangeResult.
const (
	SalesReportRangeDownloaded = "downloaded"
	// SalesReportRangeExisting marks a report an earlier run had saved.
	SalesReportRangeExisting = "existing"
	// SalesReportRangeNoSales marks a published period that had no sales.
	SalesReportRangeNoSales = "noSales"
	// SalesReportRangeUnavailable marks a period that Apple has not published,
	// or whose answer does not tell that apart from a period without sales.
	SalesReportRangeUnavailable = "unavailable"
	// SalesReportRangeMissing marks a report that the run stopped before saving.
	SalesReportRangeMissing = "missing"
)

// SalesReportRangeResult lists every period of a sales report range.
type SalesReportRangeResult struct {
	VendorNumber  string                   `json:"vendorNumber"`
	ReportType    string                   `json:"reportType"`
	ReportSubType string                   `json:"reportSubType"`
	Frequency     string                   `json:"frequency"`
	Version       string                   `json:"version"`
	Since         string                   `json:"since"`
	Until         string                   `json:"until"`
	OutputDir     string                   `json:"outputDir"`
	Reports       []SalesReportRangeReport `json:"reports"`
}

// SalesReportRangeReport is one period of a range and its files, if any.
type SalesReportRangeReport struct {
	ReportDate       string `json:"reportDate"`
	Status           string `json:"status"`
	FilePath         string `json:"filePath,omitempty"`
	FileSize         int64  `json:"fileSize,omitempty"`
	DecompressedPath string `json:"decompressedPath,omitempty"`
	DecompressedSize int64  `json:"decompressedSize,omitempty"`
}

// AnalyticsReportRequestResult represents CLI output for created requests.
type AnalyticsReportRequestResult struct {
	RequestID              string `json:"requestId"`
	AppID                  string `json:"appId"`
	AccessType             string `json:"accessType"`
	StoppedDueToInactivity *bool  `json:"stoppedDueToInactivity,omitempty"`
}

// AnalyticsReportRequestReuseResult represents CLI output for reused or created requests.
type AnalyticsReportRequestReuseResult struct {
	RequestID              string `json:"requestId"`
	AppID                  string `json:"appId"`
	AccessType             string `json:"accessType"`
	StoppedDueToInactivity *bool  `json:"stoppedDueToInactivity,omitempty"`
	Created                bool   `json:"created"`
}

// AnalyticsReportRequestDeleteResult represents CLI output for deleted requests.
type AnalyticsReportRequestDeleteResult struct {
	RequestID string `json:"requestId"`
	Deleted   bool   `json:"deleted"`
}

// AnalyticsReportDownloadResult represents CLI output for analytics downloads.
type AnalyticsReportDownloadResult struct {
	RequestID        string `json:"requestId"`
	InstanceID       string `json:"instanceId"`
	SegmentID        string `json:"segmentId,omitempty"`
	FilePath         string `json:"filePath"`
	FileSize         int64  `json:"fileSize"`
	Decompressed     bool   `json:"decompressed"`
	DecompressedPath string `json:"decompressedPath,omitempty"`
	DecompressedSize int64  `json:"decompressedSize,omitempty"`
}

// AnalyticsReportInstanceDownloadResult lists the artifacts for a complete instance.
type AnalyticsReportInstanceDownloadResult struct {
	RequestID  string                           `json:"requestId"`
	InstanceID string                           `json:"instanceId"`
	OutputDir  string                           `json:"outputDir"`
	Segments   []AnalyticsReportSegmentDownload `json:"segments"`
}

// AnalyticsReportResolvedDownloadResult lists the instances saved for a report
// resolved from an app, report name, and date window.
type AnalyticsReportResolvedDownloadResult struct {
	AppID       string                            `json:"appId"`
	RequestID   string                            `json:"requestId"`
	AccessType  string                            `json:"accessType"`
	ReportID    string                            `json:"reportId"`
	ReportName  string                            `json:"reportName"`
	Category    string                            `json:"category,omitempty"`
	Granularity string                            `json:"granularity"`
	Since       string                            `json:"since"`
	OutputDir   string                            `json:"outputDir"`
	Instances   []AnalyticsReportInstanceDownload `json:"instances"`
}

// AnalyticsReportInstanceDownload lists the files saved for one instance.
type AnalyticsReportInstanceDownload struct {
	InstanceID     string                           `json:"instanceId"`
	ProcessingDate string                           `json:"processingDate"`
	OutputDir      string                           `json:"outputDir"`
	Segments       []AnalyticsReportSegmentDownload `json:"segments"`
}

// AnalyticsReportSegmentDownload identifies the files saved for one segment.
type AnalyticsReportSegmentDownload struct {
	SegmentID        string `json:"segmentId"`
	FilePath         string `json:"filePath"`
	FileSize         int64  `json:"fileSize"`
	DecompressedPath string `json:"decompressedPath,omitempty"`
	DecompressedSize int64  `json:"decompressedSize,omitempty"`
}

// AnalyticsReportGetResult represents CLI output for report metadata with instances.
type AnalyticsReportGetResult struct {
	RequestID string                     `json:"requestId"`
	Data      []AnalyticsReportGetReport `json:"data"`
	Links     Links                      `json:"links"`
}

// GetLinks returns pagination links for shared truncation warnings.
func (r *AnalyticsReportGetResult) GetLinks() *Links {
	return &r.Links
}

// GetData returns report data for shared pagination helpers.
func (r *AnalyticsReportGetResult) GetData() any {
	return r.Data
}

// AnalyticsReportGetReport represents an analytics report with instances.
type AnalyticsReportGetReport struct {
	ID          string                       `json:"id"`
	ReportType  string                       `json:"reportType,omitempty"`
	Name        string                       `json:"name,omitempty"`
	Category    string                       `json:"category,omitempty"`
	Granularity string                       `json:"granularity,omitempty"`
	Instances   []AnalyticsReportGetInstance `json:"instances,omitempty"`
}

// AnalyticsReportGetInstance represents a report instance with segments.
type AnalyticsReportGetInstance struct {
	ID             string                      `json:"id"`
	ReportDate     string                      `json:"reportDate,omitempty"`
	ProcessingDate string                      `json:"processingDate,omitempty"`
	Granularity    string                      `json:"granularity,omitempty"`
	Version        string                      `json:"version,omitempty"`
	Segments       []AnalyticsReportGetSegment `json:"segments,omitempty"`
}

// AnalyticsReportGetSegment represents a report segment with download URL.
type AnalyticsReportGetSegment struct {
	ID                string `json:"id"`
	DownloadURL       string `json:"downloadUrl,omitempty"`
	Checksum          string `json:"checksum,omitempty"`
	SizeInBytes       int64  `json:"sizeInBytes,omitempty"`
	URLExpirationDate string `json:"urlExpirationDate,omitempty"`
}

func salesReportResultRows(result *SalesReportResult) ([]string, [][]string) {
	if result.Available != nil {
		headers := []string{"Vendor", "Type", "Subtype", "Frequency", "Date", "Version", "Available"}
		rows := [][]string{{
			result.VendorNumber,
			result.ReportType,
			result.ReportSubType,
			result.Frequency,
			result.ReportDate,
			result.Version,
			fmt.Sprintf("%t", *result.Available),
		}}
		return headers, rows
	}
	headers := []string{"Vendor", "Type", "Subtype", "Frequency", "Date", "Version", "Compressed File", "Compressed Size", "Decompressed File", "Decompressed Size"}
	rows := [][]string{{
		result.VendorNumber,
		result.ReportType,
		result.ReportSubType,
		result.Frequency,
		result.ReportDate,
		result.Version,
		result.FilePath,
		fmt.Sprintf("%d", result.FileSize),
		result.DecompressedPath,
		fmt.Sprintf("%d", result.DecompressedSize),
	}}
	return headers, rows
}

func analyticsReportRequestResultRows(result *AnalyticsReportRequestResult) ([]string, [][]string) {
	headers := []string{"Request ID", "App ID", "Access Type", "Stopped Due To Inactivity"}
	rows := [][]string{{result.RequestID, result.AppID, result.AccessType, boolValue(result.StoppedDueToInactivity)}}
	return headers, rows
}

func analyticsReportRequestReuseResultRows(result *AnalyticsReportRequestReuseResult) ([]string, [][]string) {
	headers := []string{"Request ID", "App ID", "Access Type", "Stopped Due To Inactivity", "Created"}
	rows := [][]string{{
		result.RequestID,
		result.AppID,
		result.AccessType,
		boolValue(result.StoppedDueToInactivity),
		fmt.Sprintf("%t", result.Created),
	}}
	return headers, rows
}

func salesReportRangeResultRows(result *SalesReportRangeResult) ([]string, [][]string) {
	headers := []string{"Date", "Status", "Compressed File", "Compressed Size", "Decompressed File", "Decompressed Size"}
	size := func(path string, bytes int64) string {
		if path == "" {
			return ""
		}
		return fmt.Sprintf("%d", bytes)
	}
	rows := make([][]string, 0, len(result.Reports))
	for _, report := range result.Reports {
		rows = append(rows, []string{
			report.ReportDate, report.Status, report.FilePath, size(report.FilePath, report.FileSize),
			report.DecompressedPath, size(report.DecompressedPath, report.DecompressedSize),
		})
	}
	return headers, rows
}

func analyticsReportRequestDeleteResultRows(result *AnalyticsReportRequestDeleteResult) ([]string, [][]string) {
	headers := []string{"Request ID", "Deleted"}
	rows := [][]string{{result.RequestID, fmt.Sprintf("%t", result.Deleted)}}
	return headers, rows
}

func analyticsReportRequestsRows(resp *AnalyticsReportRequestsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Access Type", "Stopped Due To Inactivity", "App ID"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		appID := ""
		if item.Relationships != nil && item.Relationships.App != nil {
			appID = item.Relationships.App.Data.ID
		}
		rows = append(rows, []string{
			item.ID,
			string(item.Attributes.AccessType),
			boolValue(item.Attributes.StoppedDueToInactivity),
			appID,
		})
	}
	return headers, rows
}

func analyticsReportDownloadResultRows(result *AnalyticsReportDownloadResult) ([]string, [][]string) {
	headers := []string{"Request ID", "Instance ID", "Segment ID", "Compressed File", "Compressed Size", "Decompressed File", "Decompressed Size"}
	rows := [][]string{{
		result.RequestID,
		result.InstanceID,
		result.SegmentID,
		result.FilePath,
		fmt.Sprintf("%d", result.FileSize),
		result.DecompressedPath,
		fmt.Sprintf("%d", result.DecompressedSize),
	}}
	return headers, rows
}

func analyticsReportInstanceDownloadResultRows(result *AnalyticsReportInstanceDownloadResult) ([]string, [][]string) {
	headers := []string{"Request ID", "Instance ID", "Segment ID", "Compressed File", "Compressed Size", "Decompressed File", "Decompressed Size"}
	rows := make([][]string, 0, len(result.Segments))
	for _, segment := range result.Segments {
		decompressedSize := ""
		if segment.DecompressedPath != "" {
			decompressedSize = fmt.Sprintf("%d", segment.DecompressedSize)
		}
		rows = append(rows, []string{
			result.RequestID, result.InstanceID, segment.SegmentID, segment.FilePath,
			fmt.Sprintf("%d", segment.FileSize), segment.DecompressedPath, decompressedSize,
		})
	}
	return headers, rows
}

func analyticsReportResolvedDownloadResultRows(result *AnalyticsReportResolvedDownloadResult) ([]string, [][]string) {
	headers := []string{"Instance ID", "Processing Date", "Segment ID", "Compressed File", "Compressed Size", "Decompressed File", "Decompressed Size"}
	var rows [][]string
	for _, instance := range result.Instances {
		for _, segment := range instance.Segments {
			decompressedSize := ""
			if segment.DecompressedPath != "" {
				decompressedSize = fmt.Sprintf("%d", segment.DecompressedSize)
			}
			rows = append(rows, []string{
				instance.InstanceID, instance.ProcessingDate, segment.SegmentID, segment.FilePath,
				fmt.Sprintf("%d", segment.FileSize), segment.DecompressedPath, decompressedSize,
			})
		}
	}
	return headers, rows
}

func analyticsReportGetResultRows(result *AnalyticsReportGetResult) ([]string, [][]string) {
	headers := []string{"Report ID", "Name", "Category", "Granularity", "Instances", "Segments"}
	rows := make([][]string, 0, len(result.Data))
	for _, report := range result.Data {
		name := report.Name
		if name == "" {
			name = report.ReportType
		}
		segments := countSegments(report.Instances)
		rows = append(rows, []string{
			report.ID,
			name,
			report.Category,
			report.Granularity,
			fmt.Sprintf("%d", len(report.Instances)),
			fmt.Sprintf("%d", segments),
		})
	}
	return headers, rows
}

func analyticsReportsRows(resp *AnalyticsReportsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Name", "Report Type", "Category", "Subcategory", "Granularity"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			item.Attributes.Name,
			item.Attributes.ReportType,
			item.Attributes.Category,
			item.Attributes.SubCategory,
			item.Attributes.Granularity,
		})
	}
	return headers, rows
}

func analyticsReportInstancesRows(resp *AnalyticsReportInstancesResponse) ([]string, [][]string) {
	headers := []string{"ID", "Report Date", "Processing Date", "Granularity", "Version"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			item.Attributes.ReportDate,
			item.Attributes.ProcessingDate,
			item.Attributes.Granularity,
			item.Attributes.Version,
		})
	}
	return headers, rows
}

func analyticsReportSegmentsRows(resp *AnalyticsReportSegmentsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Download URL", "Checksum", "Size (bytes)", "URL Expires"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			item.Attributes.URL,
			item.Attributes.Checksum,
			attributeCell(item, "sizeInBytes", item.Attributes.SizeInBytes),
			item.Attributes.URLExpirationDate,
		})
	}
	return headers, rows
}

func countSegments(instances []AnalyticsReportGetInstance) int {
	total := 0
	for _, instance := range instances {
		total += len(instance.Segments)
	}
	return total
}
