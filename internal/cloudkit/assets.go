package cloudkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/urlsanitize"
)

// MaxAssetBytes is the largest asset file asc uploads.
const MaxAssetBytes = 250 << 20

// AssetOpener opens the asset file at path for upload and returns its size.
type AssetOpener func(path string) (io.ReadCloser, int64, error)

// AssetFilePath returns the file of an asset field given as
// {"type": "ASSETID" or "assetType", "file": PATH}.
func AssetFilePath(raw json.RawMessage) (string, bool) {
	var dict struct {
		Type string  `json:"type"`
		File *string `json:"file"`
	}
	if json.Unmarshal(raw, &dict) != nil || dict.File == nil {
		return "", false
	}
	return *dict.File, dict.Type == "ASSETID" || dict.Type == "assetType" || dict.Type == ""
}

// uploadAssetFields uploads the asset files among fields with upload and
// returns the fields with each asset file replaced by Apple's asset
// dictionary, typed assetType.
func uploadAssetFields(ctx context.Context, fields map[string]json.RawMessage, open AssetOpener, assetType string, upload func(ctx context.Context, field string, body io.Reader, size int64) (json.RawMessage, error)) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(fields))
	for name, raw := range fields {
		path, ok := AssetFilePath(raw)
		if !ok {
			out[name] = raw
			continue
		}
		if open == nil {
			return nil, fmt.Errorf("field %q: asset files are not supported here", name)
		}
		file, size, err := open(path)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", name, err)
		}
		asset, err := upload(ctx, name, file, size)
		_ = file.Close()
		if err != nil {
			return nil, fmt.Errorf("upload asset field %q: %w", name, err)
		}
		encoded, err := json.Marshal(map[string]any{"type": assetType, "value": asset})
		if err != nil {
			return nil, err
		}
		out[name] = encoded
	}
	return out, nil
}

// putAssetBytes sends size bytes of body to Apple's signed upload URL with no
// credentials and returns the singleFile dictionary Apple answers with.
func putAssetBytes(ctx context.Context, client *http.Client, uploadURL string, body io.Reader, size int64) (json.RawMessage, error) {
	parsed, err := url.Parse(uploadURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, fmt.Errorf("CloudKit returned an invalid asset upload URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, body)
	if err != nil {
		return nil, fmt.Errorf("create asset upload request: %w", err)
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := client.Do(req)
	if err != nil {
		return nil, urlsanitize.NewTransportError("asset upload", urlsanitize.RedactURLForError(uploadURL), err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read asset upload response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("asset upload failed: HTTP %d: %s", resp.StatusCode, sanitize(string(data)))
	}
	var out struct {
		SingleFile json.RawMessage `json:"singleFile"`
	}
	if err := json.Unmarshal(data, &out); err != nil || len(out.SingleFile) == 0 || bytes.Equal(out.SingleFile, []byte("null")) {
		return nil, errors.New("asset upload response has no singleFile receipt")
	}
	return out.SingleFile, nil
}

// RecordAsset is an asset field of a fetched record.
type RecordAsset struct {
	RecordName  string
	Field       string
	DownloadURL string
}

// RecordAssets lists the asset fields of records that carry a download URL:
// downloadURL on Web Services, with its ${f} placeholder filled with the
// field name, and downloadUrl with a user token.
func RecordAssets(records []json.RawMessage) ([]RecordAsset, error) {
	var assets []RecordAsset
	for _, raw := range records {
		var rec struct {
			RecordName string `json:"recordName"`
			Fields     map[string]struct {
				Value json.RawMessage `json:"value"`
			} `json:"fields"`
		}
		if err := json.Unmarshal(raw, &rec); err != nil {
			return nil, fmt.Errorf("decode CloudKit record: %w", err)
		}
		for field, value := range rec.Fields {
			var asset struct {
				DownloadURL string `json:"downloadURL"`
				DownloadUrl string `json:"downloadUrl"` //nolint:revive // Apple's database API spelling.
			}
			if json.Unmarshal(value.Value, &asset) != nil {
				continue
			}
			link := asset.DownloadURL
			if link == "" {
				link = asset.DownloadUrl
			}
			if link == "" {
				continue
			}
			link = strings.ReplaceAll(link, "${f}", url.PathEscape(field))
			assets = append(assets, RecordAsset{RecordName: rec.RecordName, Field: field, DownloadURL: link})
		}
	}
	return assets, nil
}

// httpsOnlyRedirect lets an asset download follow a redirect only to https.
func httpsOnlyRedirect(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return errors.New("asset download redirected away from https")
	}
	if len(via) >= 10 {
		return errors.New("asset download stopped after 10 redirects")
	}
	return nil
}

// DownloadAsset fetches an asset's signed download URL with no credentials.
// The caller closes the body.
func DownloadAsset(ctx context.Context, transport http.RoundTripper, downloadURL string) (*http.Response, error) {
	parsed, err := url.Parse(downloadURL)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, fmt.Errorf("CloudKit returned an invalid asset download URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Transport: transport, Timeout: asc.ResolveUploadTimeout(), CheckRedirect: httpsOnlyRedirect}
	resp, err := client.Do(req)
	if err != nil {
		return nil, urlsanitize.NewTransportError("asset download", urlsanitize.RedactURLForError(downloadURL), err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("asset download failed: HTTP %d", resp.StatusCode)
	}
	return resp, nil
}
