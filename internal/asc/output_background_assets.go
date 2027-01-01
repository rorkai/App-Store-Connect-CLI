package asc

import (
	"encoding/json"
	"fmt"
	"strings"
)

func backgroundAssetsRows(resp *BackgroundAssetsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Asset Pack Identifier", "Archived", "Used Bytes", "Created Date"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.AssetPackIdentifier),
			attributeCell(item, "archived", item.Attributes.Archived),
			formatOptionalInt64(item.Attributes.UsedBytes),
			item.Attributes.CreatedDate,
		})
	}
	return headers, rows
}

func backgroundAssetVersionsRows(resp *BackgroundAssetVersionsResponse) ([]string, [][]string) {
	headers := []string{"ID", "Version", "Locale", "State", "Platforms", "Created Date"}
	releaseStates, releaseColumns := backgroundAssetVersionReleaseStates(resp.Included)
	for _, column := range releaseColumns {
		headers = append(headers, column.header)
	}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		row := []string{
			item.ID,
			compactWhitespace(item.Attributes.Version),
			compactWhitespace(item.Attributes.Locale),
			compactWhitespace(item.Attributes.State),
			formatPlatforms(item.Attributes.Platforms),
			item.Attributes.CreatedDate,
		}
		if len(releaseColumns) > 0 {
			linked := backgroundAssetVersionReleaseLinks(item.Relationships)
			for _, column := range releaseColumns {
				row = append(row, releaseStates[linked[column.relationship]])
			}
		}
		rows = append(rows, row)
	}
	return headers, rows
}

// backgroundAssetVersionReleaseColumn is one release of a background asset
// version that a table shows as a state column when Apple includes it.
type backgroundAssetVersionReleaseColumn struct {
	header       string
	resourceType string
	relationship string
}

var backgroundAssetVersionReleaseColumns = []backgroundAssetVersionReleaseColumn{
	{header: "Internal Beta", resourceType: "backgroundAssetVersionInternalBetaReleases", relationship: "internalBetaRelease"},
	{header: "External Beta", resourceType: "backgroundAssetVersionExternalBetaReleases", relationship: "externalBetaRelease"},
	{header: "App Store", resourceType: "backgroundAssetVersionAppStoreReleases", relationship: "appStoreRelease"},
}

// backgroundAssetVersionReleaseStates maps each included release, keyed by
// type and ID, to its state, and returns the release columns present.
func backgroundAssetVersionReleaseStates(included json.RawMessage) (map[ResourceData]string, []backgroundAssetVersionReleaseColumn) {
	if len(included) == 0 {
		return nil, nil
	}
	var items []struct {
		Type       ResourceType `json:"type"`
		ID         string       `json:"id"`
		Attributes struct {
			State string `json:"state"`
		} `json:"attributes"`
	}
	if err := json.Unmarshal(included, &items); err != nil {
		return nil, nil
	}
	states := make(map[ResourceData]string, len(items))
	present := make(map[ResourceType]bool, len(items))
	for _, item := range items {
		states[ResourceData{Type: item.Type, ID: item.ID}] = compactWhitespace(item.Attributes.State)
		present[item.Type] = true
	}
	var columns []backgroundAssetVersionReleaseColumn
	for _, column := range backgroundAssetVersionReleaseColumns {
		if present[ResourceType(column.resourceType)] {
			columns = append(columns, column)
		}
	}
	return states, columns
}

// backgroundAssetVersionReleaseLinks reads the to-one release linkages of a
// version, keyed by relationship name.
func backgroundAssetVersionReleaseLinks(relationships json.RawMessage) map[string]ResourceData {
	if len(relationships) == 0 {
		return nil
	}
	var rels map[string]struct {
		Data *ResourceData `json:"data"`
	}
	if err := json.Unmarshal(relationships, &rels); err != nil {
		return nil
	}
	links := make(map[string]ResourceData, len(backgroundAssetVersionReleaseColumns))
	for _, column := range backgroundAssetVersionReleaseColumns {
		if rel, ok := rels[column.relationship]; ok && rel.Data != nil {
			links[column.relationship] = *rel.Data
		}
	}
	return links
}

func backgroundAssetUploadFilesRows(resp *BackgroundAssetUploadFilesResponse) ([]string, [][]string) {
	headers := []string{"ID", "File Name", "Asset Type", "File Size", "State"}
	rows := make([][]string, 0, len(resp.Data))
	for _, item := range resp.Data {
		state := ""
		if item.Attributes.AssetDeliveryState != nil && item.Attributes.AssetDeliveryState.State != nil {
			state = strings.TrimSpace(*item.Attributes.AssetDeliveryState.State)
		}
		rows = append(rows, []string{
			item.ID,
			compactWhitespace(item.Attributes.FileName),
			string(item.Attributes.AssetType),
			attributeCell(item, "fileSize", item.Attributes.FileSize),
			state,
		})
	}
	return headers, rows
}

func backgroundAssetVersionStateRows(id string, state string) ([]string, [][]string) {
	headers := []string{"ID", "State"}
	rows := [][]string{{id, state}}
	return headers, rows
}

func formatOptionalInt64(value *int64) string {
	if value == nil {
		return ""
	}
	return fmt.Sprintf("%d", *value)
}

// BackgroundAssetVersionExternalBetaRelease returns the external beta
// release a version read with include=externalBetaRelease links to, and its
// state. found is false when the version links none or Apple did not
// include it.
func BackgroundAssetVersionExternalBetaRelease(resp *BackgroundAssetVersionResponse) (id string, state string, found bool) {
	if resp == nil {
		return "", "", false
	}
	link, ok := backgroundAssetVersionReleaseLinks(resp.Data.Relationships)["externalBetaRelease"]
	if !ok {
		return "", "", false
	}
	states, _ := backgroundAssetVersionReleaseStates(resp.Included)
	state, found = states[link]
	return link.ID, state, found
}
