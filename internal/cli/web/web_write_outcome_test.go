package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared/errfmt"
	webcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/web"
)

func TestWebWritesReportUnknownOutcome(t *testing.T) {
	t.Setenv("ASC_WEB_MIN_REQUEST_INTERVAL", "0")
	bundle := []string{"app-bundles", "create", "--name", "Bundle", "--sku", "SKU", "--apps", "3", "--confirm"}
	agreement := []string{"agreements", "accept", "--agreement-id", "AGREEMENT", "--confirm"}
	const listBundles, agreementStatus = "asc web app-bundles list", "asc web agreements status"
	const cutOff = "answer cut off"

	tests := []struct {
		name, failing, answer string
		status                int // 0 cancels the command after the request is sent
		args                  []string
		wantHint              string // empty when Apple refused or the write was never sent
	}{
		{"bundle server error", "createOrUpdate", `{}`, http.StatusBadGateway, bundle, listBundles},
		{"bundle unreadable answer", "createOrUpdate", `<html>`, http.StatusOK, bundle, listBundles},
		{"bundle answer without an ID", "createOrUpdate", `{"data":{},"statusCode":"SUCCESS"}`, http.StatusOK, bundle, listBundles},
		{"bundle canceled after sending", "createOrUpdate", "", 0, bundle, listBundles},
		{"bundle read canceled first", "metareference", "", 0, bundle, ""},
		{"bundle refused", "createOrUpdate", `{"messages":{"error":["SKU in use"]},"statusCode":"ERROR"}`, http.StatusOK, bundle, ""},
		{"bundle read fails first", "metareference", `{}`, http.StatusBadGateway, bundle, ""},
		{"agreement server error", "acceptAgreements", `{}`, http.StatusBadGateway, agreement, agreementStatus},
		{"agreement unreadable answer", "acceptAgreements", `<html>`, http.StatusOK, agreement, agreementStatus},
		{"agreement answer cut off", "acceptAgreements", cutOff, http.StatusOK, agreement, agreementStatus},
		{"agreement server error cut off", "acceptAgreements", cutOff, http.StatusBadGateway, agreement, agreementStatus},
		{"agreement refusal cut off", "acceptAgreements", cutOff, http.StatusConflict, agreement, ""},
		{"agreement canceled after sending", "acceptAgreements", "", 0, agreement, agreementStatus},
		{"agreement team read cut off", "listTeams.action", cutOff, http.StatusOK, agreement, ""},
		{"agreement refused", "acceptAgreements", `{"resultCode":2200,"userString":"Not allowed."}`, http.StatusOK, agreement, ""},
		{"agreement team read fails first", "listTeams.action", `{}`, http.StatusBadGateway, agreement, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			stubWebAgreementsSession(t)
			newWebClientFn = webcore.NewClient
			transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				status, body := http.StatusOK, ""
				switch endpoint := path.Base(req.URL.Path); endpoint {
				case test.failing:
					status, body = test.status, test.answer
				case "approvedForBundles":
					body = `{"data":[{"adamId":3,"name":"Three"}],"statusCode":"SUCCESS"}`
				case "metareference":
					body = `{"data":{"primaryLocaleCode":"en-US","locales":[{"code":"en-US"}],"validPriceTiers":[{"tierStem":"1"}]},"statusCode":"SUCCESS"}`
				case "listTeams.action":
					body = `{"teams":[{"teamId":"TEAM123456","name":"Example Team","status":"active"}]}`
				default:
					t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
				}
				if status == 0 {
					return nil, context.Canceled
				}
				var answer io.Reader = strings.NewReader(body)
				if body == cutOff {
					answer = iotest.ErrReader(io.ErrUnexpectedEOF)
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(answer), Request: req}, nil
			})
			resolveSessionFn = func(context.Context, string, string, string) (*webcore.AuthSession, string, error) {
				return &webcore.AuthSession{Client: &http.Client{Transport: transport}}, "cache", nil
			}

			d, _, _ := newWebTestDeps()
			err := NewWebCommand(d).ParseAndRun(context.Background(), test.args)
			if err == nil {
				t.Fatal("error = nil, want a failure")
			}
			_, unknown := errors.AsType[*shared.MutationOutcomeUnknownError](err)
			if unknown != (test.wantHint != "") {
				t.Fatalf("error = %v, unknown outcome = %t", err, unknown)
			}
			if apiErr, ok := errors.AsType[*webcore.APIError](err); test.status >= 300 && (!ok || apiErr.Status != test.status) {
				t.Fatalf("error = %v, want Apple's status %d", err, test.status)
			}
			if hint := errfmt.Classify(err).Hint; !strings.Contains(hint, test.wantHint) {
				t.Fatalf("hint = %q, want %q", hint, test.wantHint)
			}
		})
	}
}
