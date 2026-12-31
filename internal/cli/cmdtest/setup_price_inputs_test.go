package cmdtest

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestSetupRejectsExplicitInvalidInputsBeforeRequests(t *testing.T) {
	type setupInput struct {
		name  string
		flags []string
		want  string
	}
	commands := []struct {
		name string
		args []string
	}{
		{"iap", []string{"iap", "setup", "--app", "APP_ID", "--type", "NON_CONSUMABLE", "--reference-name", "Pro", "--product-id", "pro"}},
		{"subscription", []string{"subscriptions", "setup", "--group-id", "GROUP_ID", "--reference-name", "Pro", "--product-id", "pro", "--subscription-period", "ONE_MONTH"}},
	}
	inputs := []setupInput{
		{"zero_tier", []string{"--tier", "0"}, "--tier must be a positive integer"},
		{"negative_tier", []string{"--tier", "-1"}, "--tier must be a positive integer"},
	}
	for _, command := range commands {
		for _, input := range inputs {
			t.Run(command.name+"/"+input.name, func(t *testing.T) {
				requests := 0
				client := stubClient(t, roundTripFunc(func(req *http.Request) (*http.Response, error) {
					requests++
					t.Logf("unexpected request %s %s", req.Method, req.URL.Path)
					if req.Method == http.MethodGet && req.URL.Path == "/v1/subscriptionGroups/GROUP_ID/subscriptions" {
						return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":[],"links":{}}`))}, nil
					}
					return &http.Response{StatusCode: http.StatusBadRequest, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"errors":[{"status":"400","code":"FIXTURE","title":"Unexpected request"}]}`))}, nil
				}))
				args := append(append([]string(nil), command.args...), input.flags...)
				stdout, stderr, code := runWithDeps(t, client, args...)
				if code != 2 || stdout != "" || !strings.Contains(stderr, input.want) || requests != 0 {
					t.Fatalf("want usage error %q before requests, got code=%d requests=%d stdout=%q stderr=%q", input.want, code, requests, stdout, stderr)
				}
			})
		}
	}
}
