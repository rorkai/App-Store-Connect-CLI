package asc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func FuzzValidateAPIPathAndNextURL(f *testing.F) {
	f.Add("")
	f.Add("/v1/apps")
	f.Add("/v1/apps/1/builds?limit=10")
	f.Add("v1/apps")
	f.Add("//evil.example/v1/apps")
	f.Add("/v1/apps/../users")
	f.Add("/v1/apps/1%2f2")
	f.Add("https://api.appstoreconnect.apple.com/v1/apps/1/builds?cursor=abc")
	f.Add("http://api.appstoreconnect.apple.com/v1/apps/1/builds")
	f.Add("https://user:pass@api.appstoreconnect.apple.com/v1/apps/1/builds")
	f.Add("https://api.appstoreconnect.apple.com/v1/apps/1/builds#frag")
	f.Add("https://evil.example/v1/apps/1/builds")

	const expectedPath = "/v1/apps/1/builds"

	f.Fuzz(func(t *testing.T, input string) {
		if err := validateAPIPath(input); err == nil && input != "" && !strings.HasPrefix(input, "http://") && !strings.HasPrefix(input, "https://") {
			if !strings.HasPrefix(input, "/") {
				t.Fatalf("validateAPIPath accepted relative path without leading slash: %q", input)
			}
			pathOnly, _, _ := strings.Cut(input, "?")
			for _, r := range pathOnly {
				if r < 0x20 || r == 0x7f {
					t.Fatalf("validateAPIPath accepted control rune %U in %q", r, input)
				}
			}
			if strings.ContainsAny(pathOnly, "#%\\") || strings.Contains(pathOnly, "//") {
				t.Fatalf("validateAPIPath accepted unsafe sequence in %q", input)
			}
			for _, seg := range strings.Split(pathOnly, "/") {
				if seg == ".." {
					t.Fatalf("validateAPIPath accepted traversal segment in %q", input)
				}
			}
		}

		if err := validateNextURL(input); err == nil && input != "" {
			parsed, parseErr := url.Parse(input)
			if parseErr != nil {
				t.Fatalf("validateNextURL accepted unparseable URL %q: %v", input, parseErr)
			}
			if parsed.User != nil {
				t.Fatalf("validateNextURL accepted userinfo in %q", input)
			}
			if parsed.Fragment != "" || parsed.RawFragment != "" {
				t.Fatalf("validateNextURL accepted fragment in %q", input)
			}
			if strings.HasPrefix(input, "http://") || strings.HasPrefix(input, "https://") {
				if parsed.Scheme != "https" {
					t.Fatalf("validateNextURL accepted non-https scheme %q in %q", parsed.Scheme, input)
				}
				if !IsAPIHost(parsed.Host) {
					t.Fatalf("validateNextURL accepted untrusted host %q in %q", parsed.Host, input)
				}
			} else if !strings.HasPrefix(input, "/") || strings.HasPrefix(input, "//") {
				t.Fatalf("validateNextURL accepted non-root-relative path %q", input)
			}
		}

		if canonical, err := ScopedContinuationURL(input, expectedPath); err == nil {
			parsed, parseErr := url.Parse(canonical)
			if parseErr != nil {
				t.Fatalf("ScopedContinuationURL returned unparseable URL %q: %v", canonical, parseErr)
			}
			if parsed.User != nil || parsed.Fragment != "" {
				t.Fatalf("ScopedContinuationURL accepted userinfo or fragment: %q -> %q", input, canonical)
			}
			if parsed.Path != expectedPath {
				t.Fatalf("ScopedContinuationURL escaped expected path: got %q want %q (input=%q)", parsed.Path, expectedPath, input)
			}
			if parsed.Scheme != "" {
				if parsed.Scheme != "https" || !IsAPIHost(parsed.Host) {
					t.Fatalf("ScopedContinuationURL accepted untrusted origin %q (input=%q)", canonical, input)
				}
			}
		}
	})
}

type propPageResponse struct {
	Data     []string        `json:"data"`
	Included json.RawMessage `json:"included,omitempty"`
	Links    Links           `json:"links"`
}

func (r *propPageResponse) GetLinks() *Links { return &r.Links }
func (r *propPageResponse) GetData() any     { return r.Data }

func TestPaginateAllProperties(t *testing.T) {
	t.Parallel()

	var typedNil *propPageResponse
	emptyFromNil, err := PaginateAll(context.Background(), typedNil, nil)
	if err != nil {
		t.Fatalf("PaginateAll(typedNil) error = %v", err)
	}
	if emptyFromNil == nil {
		t.Fatal("PaginateAll(typedNil) returned nil interface")
	}

	rng := rand.New(rand.NewPCG(101, 202))
	for iter := range 40 {
		numPages := 1 + rng.IntN(8)
		pages := make([]*propPageResponse, numPages)
		var wantData []string
		for p := range numPages {
			count := rng.IntN(4)
			items := make([]string, count)
			for i := range count {
				item := fmt.Sprintf("p%d-i%d", p, i)
				items[i] = item
				wantData = append(wantData, item)
			}
			inc, _ := json.Marshal([]map[string]string{{"type": "apps", "id": fmt.Sprintf("inc-%d", p)}})
			next := ""
			if p+1 < numPages {
				next = fmt.Sprintf("https://api.appstoreconnect.apple.com/v1/apps?cursor=%d&limit=10", p+1)
			}
			pages[p] = &propPageResponse{
				Data:     items,
				Included: inc,
				Links:    Links{Next: next},
			}
		}

		byURL := make(map[string]*propPageResponse, numPages)
		for p := 1; p < numPages; p++ {
			byURL[pages[p-1].Links.Next] = pages[p]
		}

		res, err := PaginateAll(context.Background(), pages[0], func(_ context.Context, nextURL string) (PaginatedResponse, error) {
			next, ok := byURL[nextURL]
			if !ok {
				return nil, fmt.Errorf("unexpected nextURL %q", nextURL)
			}
			return next, nil
		})
		if err != nil {
			t.Fatalf("iter %d acyclic PaginateAll error: %v", iter, err)
		}
		got := res.(*propPageResponse)
		if len(got.Data) != len(wantData) {
			t.Fatalf("iter %d data len = %d, want %d", iter, len(got.Data), len(wantData))
		}
		for i := range wantData {
			if got.Data[i] != wantData[i] {
				t.Fatalf("iter %d data[%d] = %q, want %q", iter, i, got.Data[i], wantData[i])
			}
		}

		var gotIncluded []map[string]string
		if err := json.Unmarshal(got.Included, &gotIncluded); err != nil {
			t.Fatalf("iter %d unmarshal merged included: %v", iter, err)
		}
		if len(gotIncluded) != numPages {
			t.Fatalf("iter %d merged included len = %d, want %d", iter, len(gotIncluded), numPages)
		}
	}

	p1 := &propPageResponse{
		Data:  []string{"a"},
		Links: Links{Next: "https://api.appstoreconnect.apple.com/v1/apps?a=1&b=2"},
	}
	p2 := &propPageResponse{
		Data:  []string{"b"},
		Links: Links{Next: "https://api.appstoreconnect.apple.com/v1/apps?b=2&a=1"},
	}
	_, cycleErr := PaginateAll(context.Background(), p1, func(_ context.Context, _ string) (PaginatedResponse, error) {
		return p2, nil
	})
	if !errors.Is(cycleErr, ErrRepeatedPaginationURL) {
		t.Fatalf("PaginateAll cycle err = %v, want ErrRepeatedPaginationURL", cycleErr)
	}
}

func TestWithRetryScheduleProperties(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(303, 404))
	for iter := range 50 {
		maxRetries := rng.IntN(5)
		opts := RetryOptions{
			MaxRetries: maxRetries,
			BaseDelay:  time.Microsecond,
			MaxDelay:   5 * time.Millisecond,
		}

		failMode := rng.IntN(4)
		var calls atomic.Int32
		_, err := WithRetry(context.Background(), func() (struct{}, error) {
			c := int(calls.Add(1))
			switch failMode {
			case 0:
				return struct{}{}, errors.New("non-retryable")
			case 1:
				return struct{}{}, retryableHTTPError(http.StatusTooManyRequests, 10*time.Millisecond)
			case 2:
				if c <= maxRetries {
					return struct{}{}, retryableHTTPError(http.StatusServiceUnavailable, 0)
				}
				return struct{}{}, nil
			default:
				return struct{}{}, retryableHTTPError(http.StatusTooManyRequests, 0)
			}
		}, opts)

		gotCalls := int(calls.Load())
		if gotCalls > 1+maxRetries {
			t.Fatalf("iter %d mode %d: calls=%d exceeded 1+MaxRetries (%d)", iter, failMode, gotCalls, 1+maxRetries)
		}
		switch failMode {
		case 0:
			if gotCalls != 1 || err == nil {
				t.Fatalf("iter %d non-retryable: calls=%d err=%v, want 1 call and error", iter, gotCalls, err)
			}
		case 1:
			if maxRetries > 0 && (gotCalls != 1 || !IsRetryDelayExceeded(err)) {
				t.Fatalf("iter %d over-cap Retry-After: calls=%d err=%v, want 1 call and IsRetryDelayExceeded", iter, gotCalls, err)
			}
		case 2:
			if err != nil || gotCalls != maxRetries+1 {
				t.Fatalf("iter %d eventual success: calls=%d err=%v, want %d calls and nil", iter, gotCalls, err, maxRetries+1)
			}
		case 3:
			if err == nil || gotCalls != 1+maxRetries {
				t.Fatalf("iter %d exhausted retries: calls=%d err=%v, want %d calls and err", iter, gotCalls, err, 1+maxRetries)
			}
		}
	}
}
