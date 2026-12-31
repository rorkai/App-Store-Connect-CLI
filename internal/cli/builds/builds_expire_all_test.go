package builds

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
)

func TestParseOlderThanDuration(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    time.Duration
		wantErr bool
	}{
		{name: "days", input: "90d", want: 90 * 24 * time.Hour},
		{name: "weeks", input: "2w", want: 14 * 24 * time.Hour},
		{name: "months", input: "3m", want: 90 * 24 * time.Hour},
		{name: "uppercase unit", input: "10D", want: 10 * 24 * time.Hour},
		{name: "empty", input: "", wantErr: true},
		{name: "missing unit", input: "10", wantErr: true},
		{name: "zero", input: "0d", wantErr: true},
		{name: "bad unit", input: "10y", wantErr: true},
		{name: "bad number", input: "xd", wantErr: true},
		{name: "largest days", input: "106751d", want: 106751 * 24 * time.Hour},
		{name: "days overflow", input: "110000d", wantErr: true},
		{name: "weeks overflow", input: "16000w", wantErr: true},
		{name: "months overflow", input: "4000m", wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseOlderThanDuration(test.input)
			if test.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != test.want {
				t.Fatalf("expected %v, got %v", test.want, got)
			}
		})
	}
}

func TestParseOlderThanThreshold(t *testing.T) {
	now := time.Date(2026, time.February, 10, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		input   string
		want    time.Time
		wantErr bool
	}{
		{
			name:  "date only",
			input: "2026-01-01",
			want:  time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			name:  "rfc3339",
			input: "2026-01-01T08:30:00Z",
			want:  time.Date(2026, time.January, 1, 8, 30, 0, 0, time.UTC),
		},
		{
			name:  "duration",
			input: "7d",
			want:  now.Add(-(7 * 24 * time.Hour)),
		},
		{
			name:    "invalid",
			input:   "not-a-threshold",
			wantErr: true,
		},
		{
			// An overflowing duration used to wrap negative and put the
			// threshold in the future, which matched every build.
			name:    "overflowing duration",
			input:   "110000d",
			wantErr: true,
		},
		{
			// time.Parse reads this offset, which moves the threshold a day later.
			name:    "offset of 24 hours",
			input:   "2026-02-10T00:00:00-24:00",
			wantErr: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseOlderThanThreshold(test.input, now)
			if test.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !got.Equal(test.want) {
				t.Fatalf("expected %s, got %s", test.want, got)
			}
		})
	}
}

func TestBuildExpireAllItem(t *testing.T) {
	item := buildExpireAllItem(buildExpireCandidate{
		resource: asc.Resource[asc.BuildAttributes]{
			ID: "build-1",
			Attributes: asc.BuildAttributes{
				Version:      "1.2.3",
				UploadedDate: "2026-01-01T00:00:00Z",
			},
		},
		ageDays: 40,
	})

	if item.ID != "build-1" || item.Version != "1.2.3" || item.AgeDays != 40 {
		t.Fatalf("unexpected expire-all item: %+v", item)
	}
}

func TestBuildsExpireAllPreservesReadOnlyRefusalAndFirstError(t *testing.T) {
	t.Run("preserves readonly refusal in batch write error", func(t *testing.T) {
		var patchOrder []string
		client := newBuildsWaitTestClient(t, func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && req.URL.Path == "/v1/builds" {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"data":[{"type":"builds","id":"b-1","attributes":{"version":"2","uploadedDate":"2025-01-02T00:00:00Z"}},{"type":"builds","id":"b-2","attributes":{"version":"1","uploadedDate":"2025-01-01T00:00:00Z"}}]}`)),
				}, nil
			}
			if req.Method == http.MethodPatch && req.URL.Path == "/v1/builds/b-1" {
				patchOrder = append(patchOrder, req.URL.Path)
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"errors":[{"status":"500","code":"INTERNAL_ERROR","title":"Internal Error"}]}`)),
				}, nil
			}
			if req.Method == http.MethodPatch && req.URL.Path == "/v1/builds/b-2" {
				patchOrder = append(patchOrder, req.URL.Path)
				return nil, readonly.ErrRefused
			}
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		})
		d, _ := newBuildsTestDeps(func() (*asc.Client, error) { return client, nil })
		cmd := newBuildsExpireAllCommand(d)
		if err := cmd.FlagSet.Parse([]string{"--app", "app-1", "--older-than", "1d", "--confirm", "--output", "json"}); err != nil {
			t.Fatalf("parse flags: %v", err)
		}
		err := cmd.Exec(context.Background(), nil)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if len(patchOrder) != 2 || patchOrder[0] != "/v1/builds/b-1" || patchOrder[1] != "/v1/builds/b-2" {
			t.Fatalf("expected HTTP 500 before readonly refusal, got patch order %v", patchOrder)
		}
		var batchErr *shared.BatchWriteError
		if !errors.As(err, &batchErr) {
			t.Fatalf("expected *shared.BatchWriteError, got %T (%v)", err, err)
		}
		if !errors.Is(err, readonly.ErrRefused) {
			t.Fatalf("expected readonly.ErrRefused in cause chain, got %v", err)
		}
	})

	t.Run("preserves first failure when no readonly refusal", func(t *testing.T) {
		client := newBuildsWaitTestClient(t, func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && req.URL.Path == "/v1/builds" {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"data":[{"type":"builds","id":"b-1","attributes":{"version":"1","uploadedDate":"2025-01-01T00:00:00Z"}}]}`)),
				}, nil
			}
			if req.Method == http.MethodPatch && req.URL.Path == "/v1/builds/b-1" {
				return &http.Response{
					StatusCode: http.StatusForbidden,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"errors":[{"status":"403","code":"FORBIDDEN","title":"Forbidden"}]}`)),
				}, nil
			}
			t.Fatalf("unexpected request: %s %s", req.Method, req.URL.String())
			return nil, nil
		})
		d, _ := newBuildsTestDeps(func() (*asc.Client, error) { return client, nil })
		cmd := newBuildsExpireAllCommand(d)
		if err := cmd.FlagSet.Parse([]string{"--app", "app-1", "--older-than", "1d", "--confirm", "--output", "json"}); err != nil {
			t.Fatalf("parse flags: %v", err)
		}
		err := cmd.Exec(context.Background(), nil)
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		var batchErr *shared.BatchWriteError
		if !errors.As(err, &batchErr) {
			t.Fatalf("expected *shared.BatchWriteError, got %T (%v)", err, err)
		}
		if !errors.Is(err, asc.ErrForbidden) {
			t.Fatalf("expected asc.ErrForbidden in cause chain, got %v", err)
		}
	})
}
