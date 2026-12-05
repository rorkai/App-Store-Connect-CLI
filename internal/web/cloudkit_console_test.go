package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/99designs/keyring"
)

func newCloudKitConsoleTestSession(t *testing.T, email string) *AuthSession {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	api, _ := url.Parse(CloudKitConsoleAPIBaseURL + "/")
	jar.SetCookies(api, []*http.Cookie{{Name: "myacinfo", Value: "console-cookie", Path: "/"}})
	return &AuthSession{Client: &http.Client{Jar: jar}, UserEmail: email}
}

func cloudKitConsoleFiles(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, cloudKitConsoleSessionFilePrefix+"*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestCloudKitConsoleSessionUsesTheKeychainBackend(t *testing.T) {
	kr := withArraySessionKeyring(t)
	dir := filepath.Join(t.TempDir(), "web")
	t.Setenv(webSessionCacheEnabledEnv, "1")
	t.Setenv(webSessionBackendEnv, "keychain")
	t.Setenv(webSessionCacheDirEnv, dir)
	const email = "dev@example.com"

	if err := PersistCloudKitConsoleSession(newCloudKitConsoleTestSession(t, email)); err != nil {
		t.Fatalf("PersistCloudKitConsoleSession() error = %v", err)
	}
	if files := cloudKitConsoleFiles(t, dir); len(files) != 0 {
		t.Fatalf("keychain backend wrote cookie files %v", files)
	}
	if _, err := kr.Get(cloudKitConsoleKeyringItem(email)); err != nil {
		t.Fatalf("keychain item missing: %v", err)
	}
	if _, err := LoadCloudKitConsoleSession(email); err != nil {
		t.Fatalf("LoadCloudKitConsoleSession() error = %v", err)
	}
	if ids, err := CloudKitConsoleAppleIDs(); err != nil || len(ids) != 1 || ids[0] != email {
		t.Fatalf("CloudKitConsoleAppleIDs() = %v, %v; want [%s]", ids, err, email)
	}
	if removed, err := DeleteCloudKitConsoleSession(email); err != nil || !removed {
		t.Fatalf("DeleteCloudKitConsoleSession() = %v, %v; want removed", removed, err)
	}
	if _, err := LoadCloudKitConsoleSession(email); !errors.Is(err, ErrCloudKitConsoleSessionMissing) {
		t.Fatalf("LoadCloudKitConsoleSession() after delete error = %v, want missing", err)
	}
}

func TestCloudKitConsoleSessionLeavesNoStaleCopyInTheOtherBackend(t *testing.T) {
	kr := withArraySessionKeyring(t)
	dir := filepath.Join(t.TempDir(), "web")
	t.Setenv(webSessionCacheEnabledEnv, "1")
	t.Setenv(webSessionCacheDirEnv, dir)
	const email = "dev@example.com"
	persist := func(backend string) {
		t.Helper()
		t.Setenv(webSessionBackendEnv, backend)
		if err := PersistCloudKitConsoleSession(newCloudKitConsoleTestSession(t, email)); err != nil {
			t.Fatalf("PersistCloudKitConsoleSession(%s) error = %v", backend, err)
		}
	}

	persist("keychain")
	persist("file")
	if _, err := kr.Get(cloudKitConsoleKeyringItem(email)); !errors.Is(err, keyring.ErrKeyNotFound) {
		t.Fatalf("keychain item after a file write: %v, want removed", err)
	}

	for _, deleteAll := range []bool{false, true} {
		persist("keychain")
		persist("file")
		if err := kr.Set(keyring.Item{Key: cloudKitConsoleKeyringItem(email), Data: []byte(`{}`)}); err != nil {
			t.Fatal(err)
		}
		if deleteAll {
			if err := DeleteAllSessions(); err != nil {
				t.Fatalf("DeleteAllSessions() error = %v", err)
			}
		} else if removed, err := DeleteCloudKitConsoleSession(email); err != nil || !removed {
			t.Fatalf("DeleteCloudKitConsoleSession() = %v, %v", removed, err)
		}
		if _, err := kr.Get(cloudKitConsoleKeyringItem(email)); !errors.Is(err, keyring.ErrKeyNotFound) {
			t.Fatalf("deleteAll=%v left the keychain item: %v", deleteAll, err)
		}
		if files := cloudKitConsoleFiles(t, dir); len(files) != 0 {
			t.Fatalf("deleteAll=%v left %v", deleteAll, files)
		}
	}
}

func TestDeleteAllSessionsRemovesCloudKitConsoleSessions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "web")
	t.Setenv("ASC_BYPASS_KEYCHAIN", "1")
	t.Setenv(webSessionCacheEnabledEnv, "1")
	t.Setenv(webSessionBackendEnv, "file")
	t.Setenv(webSessionCacheDirEnv, dir)

	if err := PersistCloudKitConsoleSession(newCloudKitConsoleTestSession(t, "dev@example.com")); err != nil {
		t.Fatalf("PersistCloudKitConsoleSession() error = %v", err)
	}
	if files := cloudKitConsoleFiles(t, dir); len(files) != 1 {
		t.Fatalf("files = %v, want one CloudKit Console session", files)
	}
	if err := DeleteAllSessions(); err != nil {
		t.Fatalf("DeleteAllSessions() error = %v", err)
	}
	if files := cloudKitConsoleFiles(t, dir); len(files) != 0 {
		t.Fatalf("DeleteAllSessions() left %v", files)
	}
}

func TestProbeCloudKitConsoleSessionTreatsARedirectAsExpired(t *testing.T) {
	signIn := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/signin" {
			signIn = true
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/signin", http.StatusFound)
	}))
	defer server.Close()
	prev := cloudKitConsoleAPIBase
	cloudKitConsoleAPIBase = server.URL
	t.Cleanup(func() { cloudKitConsoleAPIBase = prev })

	err := ProbeCloudKitConsoleSession(context.Background(), server.Client())
	if !errors.Is(err, ErrCloudKitConsoleSessionRejected) {
		t.Fatalf("ProbeCloudKitConsoleSession() error = %v, want rejected", err)
	}
	if signIn {
		t.Fatal("probe followed the redirect to sign-in")
	}
}
