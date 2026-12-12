package asc

import (
	"net/url"
	"testing"
)

func TestBuildAppStoreVersionLocalizationsQueryEmitsInclude(t *testing.T) {
	query := &appStoreVersionLocalizationsQuery{}
	opts := []AppStoreVersionLocalizationsOption{
		Limit[AppStoreVersionLocalizationsOption](25),
		WithAppStoreVersionLocalizationLocales([]string{"en-US", "ja"}),
		WithAppStoreVersionLocalizationsInclude([]string{"appScreenshotSets", "appPreviewSets"}),
	}
	for _, opt := range opts {
		opt(query)
	}

	values, err := url.ParseQuery(buildAppStoreVersionLocalizationsQuery(query))
	if err != nil {
		t.Fatalf("failed to parse query: %v", err)
	}
	if got := values.Get("include"); got != "appScreenshotSets,appPreviewSets" {
		t.Fatalf("expected include=appScreenshotSets,appPreviewSets, got %q", got)
	}
	if got := values.Get("filter[locale]"); got != "en-US,ja" {
		t.Fatalf("expected filter[locale]=en-US,ja, got %q", got)
	}
	if got := values.Get("limit"); got != "25" {
		t.Fatalf("expected limit=25, got %q", got)
	}
}

func TestBuildAppStoreVersionLocalizationsQueryOmitsEmptyInclude(t *testing.T) {
	query := &appStoreVersionLocalizationsQuery{}
	WithAppStoreVersionLocalizationsInclude(nil)(query)

	values, err := url.ParseQuery(buildAppStoreVersionLocalizationsQuery(query))
	if err != nil {
		t.Fatalf("failed to parse query: %v", err)
	}
	if _, ok := values["include"]; ok {
		t.Fatalf("expected no include parameter, got %q", values.Get("include"))
	}
}

func TestBuildAppStoreVersionLocalizationsQueryEmitsRelationshipLimits(t *testing.T) {
	query := &appStoreVersionLocalizationsQuery{}
	opts := []AppStoreVersionLocalizationsOption{
		WithAppStoreVersionLocalizationsInclude([]string{"appScreenshotSets", "appPreviewSets", "placements"}),
		WithAppStoreVersionLocalizationsScreenshotSetsLimit(50),
		WithAppStoreVersionLocalizationsPreviewSetsLimit(50),
		WithAppStoreVersionLocalizationsPlacementsLimit(50),
	}
	for _, opt := range opts {
		opt(query)
	}

	values, err := url.ParseQuery(buildAppStoreVersionLocalizationsQuery(query))
	if err != nil {
		t.Fatalf("failed to parse query: %v", err)
	}
	for key, want := range map[string]string{
		"include":                  "appScreenshotSets,appPreviewSets,placements",
		"limit[appScreenshotSets]": "50",
		"limit[appPreviewSets]":    "50",
		"limit[placements]":        "50",
	} {
		if got := values.Get(key); got != want {
			t.Fatalf("%s = %q, want %q", key, got, want)
		}
	}
}
