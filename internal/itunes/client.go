package itunes

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const (
	defaultBaseURL                 = "https://itunes.apple.com"
	defaultStorefrontSearchBaseURL = "https://search.itunes.apple.com"
)

// Client is an iTunes public API client.
type Client struct {
	HTTPClient              *http.Client
	BaseURL                 string
	StorefrontSearchBaseURL string
}

// NewClient creates a new iTunes API client.
func NewClient() *Client {
	return &Client{
		HTTPClient:              &http.Client{Timeout: asc.ResolveTimeout()},
		BaseURL:                 defaultBaseURL,
		StorefrontSearchBaseURL: defaultStorefrontSearchBaseURL,
	}
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c *Client) baseURL() string {
	if c == nil {
		return defaultBaseURL
	}
	base := strings.TrimSpace(c.BaseURL)
	if base == "" {
		return defaultBaseURL
	}
	return strings.TrimRight(base, "/")
}

func (c *Client) storefrontSearchBaseURL() string {
	if c == nil {
		return defaultStorefrontSearchBaseURL
	}
	base := strings.TrimSpace(c.StorefrontSearchBaseURL)
	if base == "" {
		return defaultStorefrontSearchBaseURL
	}
	return strings.TrimRight(base, "/")
}

func (c *Client) newRequest(ctx context.Context, path string, query url.Values) (*http.Request, error) {
	base, err := url.Parse(c.baseURL())
	if err != nil {
		return nil, fmt.Errorf("invalid iTunes base URL: %w", err)
	}

	reqURL := *base
	reqURL.Path = strings.TrimRight(reqURL.Path, "/") + path
	if len(query) > 0 {
		reqURL.RawQuery = query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	return req, nil
}
