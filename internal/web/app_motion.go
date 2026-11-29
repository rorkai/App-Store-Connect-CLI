package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const appStoreVersionHighMotionLabelAttribute = "hasHighMotionLabel"

// AppStoreVersionMotion is the App Motion Information of one App Store
// version. HasHighMotionLabel is nil when Apple's response explicitly carries
// a null value. JSON output emits Raw verbatim; the typed fields feed
// validation and human output.
type AppStoreVersionMotion struct {
	VersionID          string
	Platform           string
	HasHighMotionLabel *bool
	Raw                json.RawMessage `json:"-"`
}

// MarshalJSON preserves Apple's raw App Store version envelope.
func (m AppStoreVersionMotion) MarshalJSON() ([]byte, error) {
	if len(m.Raw) == 0 {
		return nil, fmt.Errorf("app store version motion response is empty")
	}
	return append([]byte(nil), m.Raw...), nil
}

// GetAppStoreVersionMotion reads a version's platform and its App Motion
// Information answer. The public API rejects hasHighMotionLabel as a field
// name, so this reads App Store Connect's web resource.
func (c *Client) GetAppStoreVersionMotion(ctx context.Context, versionID string) (*AppStoreVersionMotion, error) {
	versionID = strings.TrimSpace(versionID)
	if versionID == "" {
		return nil, fmt.Errorf("version id is required")
	}
	query := url.Values{}
	query.Set("fields["+appStoreVersionResourceType+"]", "platform,"+appStoreVersionHighMotionLabelAttribute)
	path := queryPath("/"+appStoreVersionResourceType+"/"+url.PathEscape(versionID), query)
	body, err := c.doAppMotionRequest(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	resource, err := parseAppStoreVersionMotionResource(body, versionID)
	if err != nil {
		return nil, err
	}
	motion := &AppStoreVersionMotion{
		VersionID: versionID,
		Platform:  stringAttr(resource.Attributes, "platform"),
		Raw:       append(json.RawMessage(nil), body...),
	}
	value, present := resource.Attributes[appStoreVersionHighMotionLabelAttribute]
	if !present {
		return nil, fmt.Errorf("app store version %q response is missing %s", versionID, appStoreVersionHighMotionLabelAttribute)
	}
	if value != nil {
		label, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("app store version %q has a %s value that is not a boolean: %v", versionID, appStoreVersionHighMotionLabelAttribute, value)
		}
		motion.HasHighMotionLabel = &label
	}
	return motion, nil
}

// UpdateAppStoreVersionHighMotionLabel answers the App Motion Information
// question of one version with the request App Store Connect's web client
// sends from its Edit App Motion Information dialog.
func (c *Client) UpdateAppStoreVersionHighMotionLabel(ctx context.Context, versionID string, hasHighMotionLabel bool) error {
	versionID = strings.TrimSpace(versionID)
	if versionID == "" {
		return fmt.Errorf("version id is required")
	}
	payload := map[string]any{
		"data": map[string]any{
			"type": appStoreVersionResourceType,
			"id":   versionID,
			"attributes": map[string]bool{
				appStoreVersionHighMotionLabelAttribute: hasHighMotionLabel,
			},
		},
	}
	body, err := c.doAppMotionRequest(ctx, http.MethodPatch, "/"+appStoreVersionResourceType+"/"+url.PathEscape(versionID), payload)
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil
	}
	_, err = parseAppStoreVersionMotionResource(body, versionID)
	return err
}

// doAppMotionRequest sends the headers App Store Connect's own web client
// adds to every JSON:API request, including its CSRF marker.
func (c *Client) doAppMotionRequest(ctx context.Context, method, path string, body any) ([]byte, error) {
	headers := irisRequestHeaders()
	headers.Set("X-CSRF-ITC", "[asc-ui]")
	return c.doRequestBase(ctx, c.baseURL, method, path, body, headers)
}

func parseAppStoreVersionMotionResource(body []byte, versionID string) (*jsonAPIResource, error) {
	var payload struct {
		Data *jsonAPIResource `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("failed to parse app store version response: %w", err)
	}
	if payload.Data == nil || payload.Data.Type != appStoreVersionResourceType || strings.TrimSpace(payload.Data.ID) != versionID {
		return nil, fmt.Errorf("app store version response does not identify version %q", versionID)
	}
	return payload.Data, nil
}
