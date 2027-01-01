package asc

import (
	"context"
	"testing"
)

// GetBuilds is given the app as typed when a page is requested, so its name can
// hold characters that end a URL path.
func TestValidateNextPageAcceptsAnUnescapedAppName(t *testing.T) {
	const next = "https://api.appstoreconnect.apple.com/v1/builds?cursor=AQ"
	if err := ValidateNextPage(WithRequestedNextURL(context.Background(), next), next, "/v1/apps/Where Am I?/builds"); err != nil {
		t.Fatal(err)
	}
}
