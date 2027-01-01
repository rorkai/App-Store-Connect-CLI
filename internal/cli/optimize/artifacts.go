package optimize

import (
	"bytes"
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

const (
	searchPlanReportArtifact           = "report.json"
	searchPlanMetadataArtifact         = "metadata-candidates.csv"
	searchPlanExactKeywordsArtifact    = "exact-keywords.json"
	searchPlanNegativeKeywordsArtifact = "negative-keywords.json"
)

func writeSearchPlanArtifacts(directory string, report SearchPlanReport) ([]string, error) {
	root, err := rootfs.New(strings.TrimSpace(directory))
	if err != nil {
		return nil, fmt.Errorf("prepare --out-dir: %w", err)
	}
	defer root.Close()
	artifactNames := []string{
		searchPlanReportArtifact,
		searchPlanMetadataArtifact,
		searchPlanExactKeywordsArtifact,
		searchPlanNegativeKeywordsArtifact,
	}
	report.Artifacts = make([]string, 0, len(artifactNames))
	for _, name := range artifactNames {
		report.Artifacts = append(report.Artifacts, filepath.Join(strings.TrimSpace(directory), name))
	}

	reportData, err := canonicalSearchPlanJSON(report)
	if err != nil {
		return nil, err
	}
	metadataData, err := buildMetadataCandidatesCSV(report)
	if err != nil {
		return nil, err
	}
	exactData, err := buildExactKeywordArtifact(report.Rows)
	if err != nil {
		return nil, err
	}
	negativeData, err := buildNegativeKeywordArtifact(report.Rows)
	if err != nil {
		return nil, err
	}

	// The report names the other files, so it comes last.
	files := []searchPlanFile{
		{name: searchPlanMetadataArtifact, data: metadataData},
		{name: searchPlanExactKeywordsArtifact, data: exactData},
		{name: searchPlanNegativeKeywordsArtifact, data: negativeData},
		{name: searchPlanReportArtifact, data: reportData},
	}
	// A file that cannot be replaced must not leave the others half new.
	for _, file := range files {
		if err := root.CheckWriteFilePreservingMode(file.name); err != nil {
			return nil, fmt.Errorf("write optimization artifact %q: %w", filepath.Join(directory, file.name), err)
		}
	}
	if err := replaceSearchPlanFiles(root, files); err != nil {
		return nil, fmt.Errorf("write optimization artifacts in %q: %w", directory, err)
	}
	return report.Artifacts, nil
}

type searchPlanFile struct {
	name string
	data []byte
}

// replaceSearchPlanFiles first writes every file under a temporary name. A
// folder that has no space for the whole plan then keeps its previous plan,
// not a mix of both. If a file cannot be replaced after that, the files before
// it are put back, except an old file that could not be read.
func replaceSearchPlanFiles(root rootfs.Root, files []searchPlanFile) (resultErr error) {
	if err := root.MkdirAll(".", 0o755); err != nil {
		return err
	}
	opened, err := root.OpenRoot()
	if err != nil {
		return err
	}
	defer opened.Close()
	reserved := make([]string, len(files))
	defer func() {
		for _, name := range reserved {
			if name != "" {
				_ = opened.Remove(name)
			}
		}
	}()
	for i, file := range files {
		reserved[i] = ".asc-search-plan-" + rand.Text() + ".tmp"
		if err := root.CreateNewFile(reserved[i], file.data, 0o600); err != nil {
			return fmt.Errorf("%s: %w", file.name, err)
		}
	}
	var undo []func() error
	defer func() {
		if resultErr == nil {
			return
		}
		for _, restore := range undo {
			resultErr = errors.Join(resultErr, restore())
		}
	}()
	for i, file := range files {
		var old []byte
		var existed bool
		var readErr error
		// Nothing can fail after the last file, so its old content is not needed.
		if i < len(files)-1 {
			old, existed, readErr = root.ReadFileOptional(file.name)
			if readErr != nil && !errors.Is(readErr, os.ErrPermission) {
				return fmt.Errorf("%s: %w", file.name, readErr)
			}
		}
		// Its space goes to the final file, which keeps the mode of the old one.
		if err := opened.Remove(reserved[i]); err != nil {
			return fmt.Errorf("%s: %w", file.name, err)
		}
		reserved[i] = ""
		if err := root.WriteFilePreservingMode(file.name, file.data, 0o644); err != nil {
			return fmt.Errorf("%s: %w", file.name, err)
		}
		undo = append(undo, func() error {
			if readErr != nil {
				return fmt.Errorf("%s was replaced and its old content is lost: %w", file.name, readErr)
			}
			if existed {
				return root.WriteFilePreservingMode(file.name, old, 0o644)
			}
			return opened.Remove(file.name)
		})
	}
	return nil
}

func canonicalSearchPlanJSON(value any) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func buildMetadataCandidatesCSV(report SearchPlanReport) ([]byte, error) {
	keywords := splitMetadataKeywords(report.Metadata.Keywords)
	seen := make(map[string]struct{}, len(keywords))
	for _, keyword := range keywords {
		seen[normalizeSearchTerm(keyword)] = struct{}{}
	}
	for _, row := range report.Rows {
		if !slices.Contains(row.Actions, "metadata_candidate") {
			continue
		}
		term := strings.TrimSpace(row.Term)
		key := normalizeSearchTerm(term)
		if key == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		candidate := strings.Join(append(append([]string(nil), keywords...), term), ",")
		if utf8.RuneCountInString(candidate) > 100 {
			continue
		}
		keywords = append(keywords, term)
		seen[key] = struct{}{}
	}

	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write([]string{"locale", "keywords"}); err != nil {
		return nil, err
	}
	if err := writer.Write([]string{report.Locale, strings.Join(keywords, ",")}); err != nil {
		return nil, err
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func splitMetadataKeywords(value string) []string {
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	seen := map[string]struct{}{}
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		key := strings.ToLower(trimmed)
		if key == "" {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, trimmed)
	}
	return result
}

type bulkKeywordArtifact struct {
	Items []bulkKeywordArtifactItem `json:"items"`
}

type bulkKeywordArtifactItem struct {
	CorrelationID int                     `json:"correlationId"`
	Data          bulkKeywordArtifactData `json:"data"`
}

type bulkKeywordArtifactData struct {
	CampaignID int64  `json:"campaignId,omitempty"`
	AdGroupID  int64  `json:"adGroupId,omitempty"`
	Text       string `json:"text"`
	MatchType  string `json:"matchType"`
	Status     string `json:"status,omitempty"`
}

func buildExactKeywordArtifact(rows []SearchPlanRow) ([]byte, error) {
	payload := bulkKeywordArtifact{Items: []bulkKeywordArtifactItem{}}
	for _, row := range rows {
		if !slices.Contains(row.Actions, "promote_exact") || row.AdGroupID == nil {
			continue
		}
		payload.Items = append(payload.Items, bulkKeywordArtifactItem{
			CorrelationID: len(payload.Items),
			Data: bulkKeywordArtifactData{
				AdGroupID: *row.AdGroupID,
				Text:      row.Term,
				MatchType: "EXACT",
			},
		})
	}
	return canonicalSearchPlanJSON(payload)
}

func buildNegativeKeywordArtifact(rows []SearchPlanRow) ([]byte, error) {
	payload := bulkKeywordArtifact{Items: []bulkKeywordArtifactItem{}}
	for _, row := range rows {
		if !slices.Contains(row.Actions, "negative_candidate") || row.CampaignID == nil {
			continue
		}
		item := bulkKeywordArtifactItem{
			CorrelationID: len(payload.Items),
			Data: bulkKeywordArtifactData{
				CampaignID: *row.CampaignID,
				Text:       row.Term,
				MatchType:  "EXACT",
				Status:     "ENABLED",
			},
		}
		if row.AdGroupID != nil {
			item.Data.AdGroupID = *row.AdGroupID
		}
		payload.Items = append(payload.Items, item)
	}
	return canonicalSearchPlanJSON(payload)
}
