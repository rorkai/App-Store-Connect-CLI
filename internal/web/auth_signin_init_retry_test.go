package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"
)

type signinInitAttempt struct {
	a         string
	scnt      string
	sessionID string
}

// signinInitRefusal is Apple's answer to a first signin/init that the browser
// sends again straight away and gets past (recorded on idmsa.apple.com).
func signinInitRefusal(status int, body string) func(*testing.T) *http.Response {
	return func(*testing.T) *http.Response {
		header := make(http.Header)
		header.Set("scnt", "scnt-from-refusal")
		header.Set("X-Apple-ID-Session-Id", "session-from-refusal")
		return jsonResponse(status, []byte(body), header)
	}
}

func signinInitAccepted(t *testing.T) *http.Response {
	return jsonResponse(http.StatusOK, signinInitFixtureBody(t), nil)
}

func TestStartSRPSigninSendsARefusedFirstInitOnceMore(t *testing.T) {
	const refusedOnce = `{"iteration":0,"serviceErrors":[{"code":"-900007","suppressDismissal":false}]}`
	for _, tc := range []struct {
		name      string
		responses []func(*testing.T) *http.Response
		accepted  bool
	}{
		{"accepted on the second attempt", []func(*testing.T) *http.Response{signinInitRefusal(http.StatusBadRequest, refusedOnce), signinInitAccepted}, true},
		{"refused twice", []func(*testing.T) *http.Response{signinInitRefusal(http.StatusBadRequest, refusedOnce), signinInitRefusal(http.StatusBadRequest, refusedOnce)}, false},
		{"another code", []func(*testing.T) *http.Response{signinInitRefusal(http.StatusBadRequest, `{"serviceErrors":[{"code":"-20101"}]}`)}, false},
		{"another status", []func(*testing.T) *http.Response{signinInitRefusal(http.StatusForbidden, refusedOnce)}, false},
		{"a body that is not JSON", []func(*testing.T) *http.Response{signinInitRefusal(http.StatusBadRequest, `<html></html>`)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts []signinInitAttempt
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/appleauth/auth/signin/init" {
					t.Fatalf("unexpected request %s %s", req.Method, req.URL.Path)
				}
				body, err := io.ReadAll(req.Body)
				if err != nil {
					t.Fatal(err)
				}
				var payload struct {
					A string `json:"a"`
				}
				if err := json.Unmarshal(body, &payload); err != nil {
					t.Fatal(err)
				}
				attempts = append(attempts, signinInitAttempt{payload.A, req.Header.Get("scnt"), req.Header.Get("X-Apple-ID-Session-Id")})
				if len(attempts) > len(tc.responses) {
					t.Fatalf("unexpected signin/init attempt %d", len(attempts))
				}
				return tc.responses[len(attempts)-1](t), nil
			})}

			_, A, _, err := startSRPSignin(context.Background(), client, "fixture@example.invalid", "service-key")
			if len(attempts) != len(tc.responses) {
				t.Fatalf("expected %d signin/init attempts, got %d", len(tc.responses), len(attempts))
			}
			if !tc.accepted {
				var serviceErr *SigninServiceError
				if !errors.As(err, &serviceErr) {
					t.Fatalf("expected Apple's refusal, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("startSRPSignin: %v", err)
			}
			first, second := attempts[0], attempts[1]
			if first.scnt != "" || first.sessionID != "" {
				t.Fatal("expected the first attempt to carry no continuation headers")
			}
			if second.scnt != "scnt-from-refusal" || second.sessionID != "session-from-refusal" {
				t.Fatalf("expected the second attempt to send the refusal's scnt and session ID, got %+v", second)
			}
			if first.a == second.a || base64.StdEncoding.EncodeToString(A.Bytes()) != second.a {
				t.Fatal("expected a new client key on the second attempt, and that key in the result")
			}
		})
	}
}
