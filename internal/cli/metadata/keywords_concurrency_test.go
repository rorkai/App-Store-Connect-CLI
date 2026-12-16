package metadata

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

func TestApplyMetadataKeywordChangesOverlapsLocaleWritesInOrder(t *testing.T) {
	locales := []string{"de-DE", "en-US", "es-ES", "fr-FR", "it", "ja"}
	var mu sync.Mutex
	inFlight, maxInFlight, arrivals := 0, 0, 0
	release := make(chan struct{})
	metadataConcurrencyTransport(t, func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPatch {
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
		mu.Lock()
		inFlight++
		arrivals++
		maxInFlight = max(maxInFlight, inFlight)
		if arrivals == metadataWriteConcurrency {
			close(release)
		}
		mu.Unlock()
		select {
		case <-release:
		case <-time.After(2 * time.Second):
			t.Errorf("fewer than %d writes overlapped before timeout", metadataWriteConcurrency)
		}
		mu.Lock()
		inFlight--
		mu.Unlock()
		id := path.Base(req.URL.Path)
		return metadataFetchJSONResponse(fmt.Sprintf(`{"data":{"type":"appStoreVersionLocalizations","id":%q,"attributes":{}}}`, id)), nil
	})

	local := make(map[string]versionLocalPatch, len(locales))
	remote := make([]asc.Resource[asc.AppStoreVersionLocalizationAttributes], 0, len(locales))
	for _, locale := range locales {
		local[locale] = versionLocalPatch{
			localization: VersionLocalization{Keywords: "new," + locale},
			setFields:    map[string]string{"keywords": "new," + locale},
		}
		remote = append(remote, asc.Resource[asc.AppStoreVersionLocalizationAttributes]{
			ID:         "loc-" + locale,
			Attributes: asc.AppStoreVersionLocalizationAttributes{Locale: locale, Keywords: "old," + locale},
		})
	}

	summary := applyMetadataKeywordChanges(context.Background(), metadataTestDeps(), newMetadataFetchClient(t), "version-1", "1.0", local, remote)
	if summary.Failed != 0 || summary.Total != len(locales) || summary.Succeeded != len(locales) {
		t.Fatalf("unexpected summary counts: %+v", summary)
	}
	if maxInFlight != metadataWriteConcurrency {
		t.Fatalf("max in-flight writes = %d, want %d", maxInFlight, metadataWriteConcurrency)
	}

	want := make([]string, 0, len(locales))
	for _, locale := range locales {
		want = append(want, locale+"=loc-"+locale)
	}
	gotActions := make([]string, 0, len(summary.Actions))
	for _, action := range summary.Actions {
		gotActions = append(gotActions, action.Locale+"="+action.LocalizationID)
	}
	if !slices.Equal(gotActions, want) {
		t.Fatalf("actions = %v, want %v", gotActions, want)
	}
	gotResults := make([]string, 0, len(summary.Results))
	for _, result := range summary.Results {
		gotResults = append(gotResults, result.Locale+"="+result.LocalizationID)
	}
	if !slices.Equal(gotResults, want) {
		t.Fatalf("results = %v, want %v", gotResults, want)
	}
}

func TestExecuteMetadataKeywordsPushOverlapsWhenContinueOnError(t *testing.T) {
	locales := []string{"de-DE", "en-US", "es-ES", "fr-FR", "it", "ja"}
	var mu sync.Mutex
	inFlight, maxInFlight, arrivals := 0, 0, 0
	release := make(chan struct{})
	metadataConcurrencyTransport(t, func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPatch {
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
		}
		mu.Lock()
		inFlight++
		arrivals++
		maxInFlight = max(maxInFlight, inFlight)
		if arrivals == metadataWriteConcurrency {
			close(release)
		}
		mu.Unlock()
		select {
		case <-release:
		case <-time.After(2 * time.Second):
			t.Errorf("fewer than %d writes overlapped before timeout", metadataWriteConcurrency)
		}
		mu.Lock()
		inFlight--
		mu.Unlock()
		id := path.Base(req.URL.Path)
		return metadataFetchJSONResponse(fmt.Sprintf(`{"data":{"type":"appStoreVersionLocalizations","id":%q,"attributes":{}}}`, id)), nil
	})

	entries := make([]metadataKeywordsPushEntry, 0, len(locales))
	existingByLower := make(map[string]asc.Resource[asc.AppStoreVersionLocalizationAttributes], len(locales))
	for _, locale := range locales {
		entries = append(entries, metadataKeywordsPushEntry{Locale: locale, Keywords: "kw," + locale})
		existingByLower[strings.ToLower(locale)] = asc.Resource[asc.AppStoreVersionLocalizationAttributes]{
			ID:         "loc-" + locale,
			Attributes: asc.AppStoreVersionLocalizationAttributes{Locale: locale},
		}
	}

	summary := &metadataKeywordsPushSummary{
		VersionID:       "version-1",
		ContinueOnError: true,
		Total:           len(entries),
		Results:         make([]metadataKeywordsPushResultItem, 0, len(entries)),
	}
	refused := executeMetadataKeywordsPush(context.Background(), metadataTestDeps(), newMetadataFetchClient(t), "version-1", entries, existingByLower, true, summary)
	if refused != nil {
		t.Fatalf("unexpected refused error: %v", refused)
	}
	if summary.Failed != 0 || summary.Updated != len(locales) || summary.Succeeded != len(locales) {
		t.Fatalf("unexpected summary counts: %+v", summary)
	}
	if maxInFlight != metadataWriteConcurrency {
		t.Fatalf("max in-flight writes = %d, want %d", maxInFlight, metadataWriteConcurrency)
	}

	got := make([]string, 0, len(summary.Results))
	want := make([]string, 0, len(locales))
	for _, result := range summary.Results {
		got = append(got, result.Locale+"="+result.LocalizationID)
	}
	for _, locale := range locales {
		want = append(want, locale+"=loc-"+locale)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("results = %v, want %v", got, want)
	}
}

func TestExecuteMetadataKeywordsPushFailFastWhenContinueOnErrorFalse(t *testing.T) {
	locales := []string{"de-DE", "en-US", "es-ES", "fr-FR", "it", "ja"}
	var mu sync.Mutex
	inFlight, maxInFlight := 0, 0
	var requested []string
	metadataConcurrencyTransport(t, func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		inFlight++
		maxInFlight = max(maxInFlight, inFlight)
		id := path.Base(req.URL.Path)
		requested = append(requested, id)
		mu.Unlock()
		defer func() {
			mu.Lock()
			inFlight--
			mu.Unlock()
		}()
		if id == "loc-en-US" {
			return nil, errors.New("rejected en-US")
		}
		return metadataFetchJSONResponse(fmt.Sprintf(`{"data":{"type":"appStoreVersionLocalizations","id":%q,"attributes":{}}}`, id)), nil
	})

	entries := make([]metadataKeywordsPushEntry, 0, len(locales))
	existingByLower := make(map[string]asc.Resource[asc.AppStoreVersionLocalizationAttributes], len(locales))
	for _, locale := range locales {
		entries = append(entries, metadataKeywordsPushEntry{Locale: locale, Keywords: "kw," + locale})
		existingByLower[strings.ToLower(locale)] = asc.Resource[asc.AppStoreVersionLocalizationAttributes]{
			ID:         "loc-" + locale,
			Attributes: asc.AppStoreVersionLocalizationAttributes{Locale: locale},
		}
	}

	summary := &metadataKeywordsPushSummary{
		VersionID:       "version-1",
		ContinueOnError: false,
		Total:           len(entries),
		Results:         make([]metadataKeywordsPushResultItem, 0, len(entries)),
	}
	_ = executeMetadataKeywordsPush(context.Background(), metadataTestDeps(), newMetadataFetchClient(t), "version-1", entries, existingByLower, false, summary)
	if maxInFlight != 1 {
		t.Fatalf("max in-flight writes = %d, want 1", maxInFlight)
	}
	if !slices.Equal(requested, []string{"loc-de-DE", "loc-en-US"}) {
		t.Fatalf("requested = %v, want [loc-de-DE loc-en-US]", requested)
	}
	if summary.Updated != 1 || summary.Succeeded != 1 || summary.Failed != 1 || len(summary.Results) != 2 {
		t.Fatalf("unexpected fail-fast summary: %+v", summary)
	}
	if summary.Results[0].Locale != "de-DE" || summary.Results[0].Status != "succeeded" {
		t.Fatalf("unexpected first result: %+v", summary.Results[0])
	}
	if summary.Results[1].Locale != "en-US" || summary.Results[1].Status != "failed" {
		t.Fatalf("unexpected second result: %+v", summary.Results[1])
	}
}
