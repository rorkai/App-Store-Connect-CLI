package asc

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestUploadOperationBoundsRejectOverflowAndOutOfRange(t *testing.T) {
	t.Parallel()

	tmpPath := filepath.Join(t.TempDir(), "asset.bin")
	if err := os.WriteFile(tmpPath, make([]byte, 1024), 0o600); err != nil {
		t.Fatalf("write temp asset: %v", err)
	}
	f, err := os.Open(tmpPath)
	if err != nil {
		t.Fatalf("open temp asset: %v", err)
	}
	defer f.Close()

	var httpCalls atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			httpCalls.Add(1)
			return nil, errors.New("unexpected HTTP call for invalid upload bounds")
		}),
	}

	cases := []struct {
		name string
		op   UploadOperation
	}{
		{"neg_offset", UploadOperation{Method: "PUT", URL: "https://example.com/u", Offset: -1, Length: 10}},
		{"zero_length", UploadOperation{Method: "PUT", URL: "https://example.com/u", Offset: 0, Length: 0}},
		{"neg_length", UploadOperation{Method: "PUT", URL: "https://example.com/u", Offset: 0, Length: -5}},
		{"past_eof", UploadOperation{Method: "PUT", URL: "https://example.com/u", Offset: 1000, Length: 25}},
		{"offset_overflow", UploadOperation{Method: "PUT", URL: "https://example.com/u", Offset: math.MaxInt64 - 5, Length: 10}},
		{"length_overflow", UploadOperation{Method: "PUT", URL: "https://example.com/u", Offset: 10, Length: math.MaxInt64 - 5}},
		{"max_both", UploadOperation{Method: "PUT", URL: "https://example.com/u", Offset: math.MaxInt64, Length: math.MaxInt64}},
	}

	rng := rand.New(rand.NewPCG(505, 606))
	for i := range 20 {
		offset := rng.Int64N(1536)
		length := 1024 - offset + 1 + rng.Int64N(256)
		if length <= 0 {
			length = 1
		}
		cases = append(cases, struct {
			name string
			op   UploadOperation
		}{
			name: fmt.Sprintf("rand_past_eof_%d", i),
			op:   UploadOperation{Method: "PUT", URL: "https://example.com/u", Offset: offset, Length: length},
		})
	}

	for _, tc := range cases {
		t.Run("uploadAssetFromFile/"+tc.name, func(t *testing.T) {
			before := httpCalls.Load()
			err := uploadAssetFromFile(context.Background(), f, 1024, []UploadOperation{tc.op}, func() *http.Client { return client })
			if err == nil {
				t.Fatalf("uploadAssetFromFile(%s) succeeded, want bounds error", tc.name)
			}
			if httpCalls.Load() != before {
				t.Fatalf("uploadAssetFromFile(%s) sent HTTP request despite invalid bounds (err=%v)", tc.name, err)
			}
		})

		t.Run("ExecuteUploadOperationsFromFile/"+tc.name, func(t *testing.T) {
			before := httpCalls.Load()
			err := ExecuteUploadOperationsFromFile(context.Background(), f, []UploadOperation{tc.op}, WithUploadHTTPClient(client))
			if err == nil {
				t.Fatalf("ExecuteUploadOperationsFromFile(%s) succeeded, want bounds error", tc.name)
			}
			if httpCalls.Load() != before {
				t.Fatalf("ExecuteUploadOperationsFromFile(%s) sent HTTP request despite invalid bounds (err=%v)", tc.name, err)
			}
		})
	}
}
