package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// CloudKitConsoleAPIBaseURL is the host the CloudKit Console calls with the
// Apple sign-in cookie.
const CloudKitConsoleAPIBaseURL = "https://api.icloud.apple.com"

// ErrCloudKitConsoleSessionRejected reports an Apple sign-in CloudKit
// Console no longer accepts.
var ErrCloudKitConsoleSessionRejected = errors.New("CloudKit Console session expired")

var cloudKitConsoleAPIBase = CloudKitConsoleAPIBaseURL

type cloudKitConsoleCheckKey struct{}

// WithCloudKitConsoleSessionCheck makes a web sign-in, its 2FA, and the check
// of a cached web session ask CloudKit Console whether Apple accepts the
// sign-in, in place of App Store Connect's session endpoint, so an Apple
// Account without App Store Connect access signs in too. Such a session
// carries no provider.
func WithCloudKitConsoleSessionCheck(ctx context.Context) context.Context {
	return context.WithValue(ctx, cloudKitConsoleCheckKey{}, true)
}

// ChecksCloudKitConsoleSession reports whether ctx came from
// WithCloudKitConsoleSessionCheck.
func ChecksCloudKitConsoleSession(ctx context.Context) bool {
	checked, _ := ctx.Value(cloudKitConsoleCheckKey{}).(bool)
	return checked
}

// CloudKitConsoleJar sends the Apple sign-in cookie of a web session's jar to
// the CloudKit Console API, and keeps none of the cookies the Console sets.
func CloudKitConsoleJar(web http.CookieJar) http.CookieJar {
	return cloudKitConsoleJar{web: web}
}

type cloudKitConsoleJar struct{ web http.CookieJar }

func (j cloudKitConsoleJar) Cookies(u *url.URL) []*http.Cookie {
	api, err := url.Parse(cloudKitConsoleAPIBase)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, api.Host) {
		return nil
	}
	for _, cookie := range j.web.Cookies(&url.URL{Scheme: "https", Host: "idmsa.apple.com", Path: "/"}) {
		if cookie.Name == "myacinfo" {
			return []*http.Cookie{cookie}
		}
	}
	return nil
}

func (cloudKitConsoleJar) SetCookies(*url.URL, []*http.Cookie) {}

// ProbeCloudKitConsoleSession reports whether CloudKit Console accepts the
// Apple sign-in in the client's jar, with ErrCloudKitConsoleSessionRejected
// for 401, 421 and a redirect to Apple sign-in. It asks for the setup info
// the Console loads first: unlike /users/current, Apple checks the sign-in
// for it.
func ProbeCloudKitConsoleSession(ctx context.Context, client *http.Client) error {
	ctx, cancel := requestContext(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cloudKitConsoleAPIBase+"/users/current/setup", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", "https://icloud.developer.apple.com")
	req.Header.Set("Referer", "https://icloud.developer.apple.com/dashboard/")
	probe := *client
	probe.Jar = CloudKitConsoleJar(client.Jar)
	probe.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := probe.Do(req)
	if err != nil {
		logWebAuthHTTP("cloudkit_console_probe", req, nil, nil, err)
		return fmt.Errorf("CloudKit Console request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	logWebAuthHTTP("cloudkit_console_probe", req, resp, nil, nil)
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == 421 || (resp.StatusCode >= 300 && resp.StatusCode < 400):
		return ErrCloudKitConsoleSessionRejected
	}
	return &signinStatusError{
		err:    fmt.Errorf("CloudKit Console session check failed with status %d", resp.StatusCode),
		status: resp.StatusCode,
	}
}
