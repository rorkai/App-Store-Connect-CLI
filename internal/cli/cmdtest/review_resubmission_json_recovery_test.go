package cmdtest

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/rudrankriyam/App-Store-Connect-CLI/cmd"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asctest"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/submit"
)

func TestReviewSubmitJSONRecoveryRunsExactRejectedItemUpdate(t *testing.T) {
	reg := asctest.NewRegistry(t)
	reg.Register(asctest.GET("/v1/apps/app-fixture/reviewSubmissions", "filter[platform]=IOS", "filter[state]=UNRESOLVED_ISSUES,WAITING_FOR_REVIEW,IN_REVIEW", "include=appStoreVersionForReview", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"reviewSubmissions","id":"submission-fixture","attributes":{"state":"UNRESOLVED_ISSUES","platform":"IOS"},"relationships":{"appStoreVersionForReview":{"data":{"type":"appStoreVersions","id":"version-fixture"}}}}],"links":{"self":"/v1/apps/app-fixture/reviewSubmissions"}}`))
	reg.Register(asctest.GET("/v1/reviewSubmissions/submission-fixture/items", "include=appStoreVersion", "limit=200"),
		asctest.JSON(http.StatusOK, `{"data":[{"type":"reviewSubmissionItems","id":"item-fixture","attributes":{"state":"REJECTED"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"version-fixture"}}}}],"links":{"self":"/v1/reviewSubmissions/submission-fixture/items"}}`))
	client, err := stubClient(t, reg)()
	if err != nil {
		t.Fatal(err)
	}
	_, err = submit.SubmitResolvedVersionWith(context.Background(), shared.DefaultDeps(), client, submit.SubmitResolvedVersionOptions{
		AppID: "app-fixture", VersionID: "version-fixture", Platform: "IOS",
	})
	if err == nil || len(reg.Requests()) != 2 {
		t.Fatalf("expected a stopped submit after two reads, got %v and %v", err, reg.Requests())
	}
	hint := shared.JSONRecoveryHint(err)
	if !strings.Contains(hint, "asc review submissions-list --app APP_ID --platform PLATFORM --state UNRESOLVED_ISSUES") {
		t.Fatalf("missing submission lookup: %q", hint)
	}
	_, quoted, found := strings.Cut(hint, "`")
	example, _, closed := strings.Cut(quoted, "`")
	if !found || !closed || !strings.HasPrefix(example, "asc review items update ") || strings.Contains(hint, "attach-build") {
		t.Fatalf("expected a rejected-item update with no build step, got %q", hint)
	}

	reg.Register(asctest.PATCH("/v1/reviewSubmissionItems/item-fixture").JSONBody(`{"data":{"type":"reviewSubmissionItems","id":"item-fixture","attributes":{"resolved":true}}}`),
		asctest.JSON(http.StatusOK, `{"data":{"type":"reviewSubmissionItems","id":"item-fixture","attributes":{"resolved":true}}}`))
	args := strings.Fields(strings.ReplaceAll(strings.TrimPrefix(example, "asc "), "ITEM_ID", "item-fixture"))
	stdout, stderr, code := runWithDeps(t, stubClient(t, reg), append(args, "--output", "json")...)
	if code != cmd.ExitSuccess || !strings.Contains(stdout, `"resolved":true`) || len(reg.Requests()) != 3 {
		t.Fatalf("exit %d, stdout %q, stderr %q, requests %v", code, stdout, stderr, reg.Requests())
	}
}
