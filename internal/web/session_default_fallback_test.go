package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/99designs/keyring"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
)

type failingSetKeyring struct {
	keyring.Keyring
	setErr error
}

func (f failingSetKeyring) Set(keyring.Item) error { return f.setErr }

func newTestPersistedSession(email, generation string, updatedAt time.Time, cookies ...pCookie) persistedSession {
	return persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  updatedAt,
		Generation: generation,
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": cookies,
		},
	}
}

func TestDefaultWebSessionKeychainFallbackAndAccessErrors(t *testing.T) {
	now := time.Now().UTC()
	email := "ci@example.com"
	key := webSessionCacheKey(email)
	sess := newTestPersistedSession(email, "gen-1", now, pCookie{
		Name: "myacinfo", Value: "cookie-ci", Path: "/", Expires: now.Add(24 * time.Hour),
	})

	tests := []struct {
		name         string
		backend      string
		setErr       error
		wantErr      error
		wantFileSave bool
	}{
		{
			name:         "default mode falls back to file on -25308",
			backend:      "",
			setErr:       errors.New("SecItemAdd failed (-25308)"),
			wantFileSave: true,
		},
		{
			name:         "explicit keychain fails on -25308",
			backend:      "keychain",
			setErr:       errors.New("SecItemAdd failed (-25308)"),
			wantErr:      auth.ErrKeychainInteractionNotAllowed,
			wantFileSave: false,
		},
		{
			name:         "default mode fails closed on explicit user denial -25293",
			backend:      "",
			setErr:       errors.New("SecItemAdd failed (-25293)"),
			wantErr:      auth.ErrKeychainAccessDenied,
			wantFileSave: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			withStubbedSessionSharedLockRoot(t, t.TempDir())
			t.Setenv("ASC_BYPASS_KEYCHAIN", "")
			t.Setenv(webSessionBackendEnv, tc.backend)
			t.Setenv(webSessionCacheDirEnv, t.TempDir())

			origOpen := sessionKeyringOpen
			sessionKeyringOpen = func() (keyring.Keyring, error) {
				return failingSetKeyring{Keyring: keyring.NewArrayKeyring(nil), setErr: tc.setErr}, nil
			}
			t.Cleanup(func() { sessionKeyringOpen = origOpen })

			sessCopy := sess
			err := persistSessionBySelectionLocked(resolveWriteSelection(), key, &sessCopy, nil)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatalf("unexpected err = %v", err)
			}
			_, ok, readErr := readSessionFromFile(key)
			if readErr != nil || ok != tc.wantFileSave {
				t.Fatalf("readSessionFromFile() ok=%t err=%v, want ok=%t", ok, readErr, tc.wantFileSave)
			}
		})
	}
}

func TestDefaultWebSessionLastPointerCleanupByMode(t *testing.T) {
	now := time.Now().UTC()
	keyA := webSessionCacheKey("account-a@example.com")
	keyB := webSessionCacheKey("account-b@example.com")
	sessA := newTestPersistedSession("account-a@example.com", "gen-a", now.Add(-time.Hour), pCookie{
		Name: "myacinfo", Value: "cookie-a", Path: "/", Expires: now.Add(24 * time.Hour),
	})
	sessB := newTestPersistedSession("account-b@example.com", "gen-b", now, pCookie{
		Name: "myacinfo", Value: "cookie-b", Path: "/", Expires: now.Add(24 * time.Hour),
	})

	t.Run("default mode clears stale file last pointer on keychain save", func(t *testing.T) {
		withStubbedSessionSharedLockRoot(t, t.TempDir())
		t.Setenv("ASC_BYPASS_KEYCHAIN", "")
		t.Setenv(webSessionBackendEnv, "")
		t.Setenv(webSessionCacheDirEnv, t.TempDir())
		withArraySessionKeyring(t)

		if err := writeSessionToFile(keyA, sessA); err != nil {
			t.Fatal(err)
		}
		copyB := sessB
		if err := persistSessionBySelectionLocked(resolveWriteSelection(), keyB, &copyB, nil); err != nil {
			t.Fatal(err)
		}
		loaded, _, _, ok, err := readLastSessionBySelection(resolveBackendSelection())
		if err != nil || !ok || loaded.UserEmail != "account-b@example.com" {
			t.Fatalf("resumed last = (%q, ok=%t, err=%v), want account-b@example.com", loaded.UserEmail, ok, err)
		}
	})

	t.Run("explicit keychain mode preserves file last pointer", func(t *testing.T) {
		withStubbedSessionSharedLockRoot(t, t.TempDir())
		t.Setenv("ASC_BYPASS_KEYCHAIN", "")
		t.Setenv(webSessionCacheDirEnv, t.TempDir())
		withArraySessionKeyring(t)

		if err := writeSessionToFile(keyA, sessA); err != nil {
			t.Fatal(err)
		}
		t.Setenv(webSessionBackendEnv, "keychain")
		copyB := sessB
		if err := persistSessionBySelectionLocked(resolveWriteSelection(), keyB, &copyB, nil); err != nil {
			t.Fatal(err)
		}
		lastKey, ok, err := readLastKeyFromFile()
		if err != nil || !ok || lastKey != keyA {
			t.Fatalf("readLastKeyFromFile() = (%q, ok=%t, err=%v), want %q", lastKey, ok, err, keyA)
		}
	})
}

func TestResumeIgnoresKeychainSessionWhenFileSessionExpired(t *testing.T) {
	const email = "ci@example.com"
	withArraySessionKeyring(t)
	withStubbedSessionSharedLockRoot(t, t.TempDir())
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionCacheEnabledEnv, "1")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, t.TempDir())
	previous := sessionInfoFetcher
	sessionInfoFetcher = func(context.Context, *http.Client) (*sessionInfo, error) {
		info := &sessionInfo{}
		info.User.EmailAddress = email
		return info, nil
	}
	t.Cleanup(func() { sessionInfoFetcher = previous })

	now := time.Now().UTC()
	key := webSessionCacheKey(email)
	older := newTestPersistedSession(email, "gen-1", now.Add(-2*time.Hour), pCookie{Name: "myacinfo", Value: "older", Path: "/", Expires: now.Add(time.Hour)})
	older.ProviderID = 222
	if err := writeSessionToKeychainUnlocked(key, older, keychainSessionWrite{}); err != nil {
		t.Fatal(err)
	}
	expired := newTestPersistedSession(email, "gen-2", now.Add(-time.Hour), pCookie{Name: "myacinfo", Value: "expired", Path: "/", Expires: now.Add(-time.Minute)})
	expired.ProviderID = 111
	if err := writeSessionToFile(key, expired); err != nil {
		t.Fatal(err)
	}
	session, ok, err := TryResumeSession(context.Background(), email)
	if err != nil || ok || session == nil || session.ProviderID != 111 {
		t.Fatalf("TryResumeSession() = %+v, %t, %v, want no session but the saved provider 111", session, ok, err)
	}
}

func TestResumeKeepsTheProviderAndTeamOfARejectedFileSession(t *testing.T) {
	const email = "ci@example.com"
	withArraySessionKeyring(t)
	withStubbedSessionSharedLockRoot(t, t.TempDir())
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionCacheEnabledEnv, "1")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, t.TempDir())
	now := time.Now().UTC()
	key := webSessionCacheKey(email)
	mirror := newTestPersistedSession(email, "gen-1", now.Add(-time.Hour), pCookie{Name: "myacinfo", Value: "accepted", Path: "/", Expires: now.Add(time.Hour)})
	mirror.ProviderID, mirror.DeveloperTeamID = 222, "TEAM222222"
	if err := writeSessionToKeychainUnlocked(key, mirror, keychainSessionWrite{}); err != nil {
		t.Fatal(err)
	}
	rejected := newTestPersistedSession(email, "gen-2", now, pCookie{Name: "myacinfo", Value: "rejected", Path: "/", Expires: now.Add(time.Hour)})
	rejected.ProviderID, rejected.DeveloperTeamID = 111, "TEAM111111"
	if err := writeSessionToFile(key, rejected); err != nil {
		t.Fatal(err)
	}
	previous := sessionInfoFetcher
	sessionInfoFetcher = func(_ context.Context, client *http.Client) (*sessionInfo, error) {
		target, _ := url.Parse(olympusSessionURL)
		if cookies := client.Jar.Cookies(target); len(cookies) != 1 || cookies[0].Value != "accepted" {
			return nil, &sessionInfoStatusError{Status: http.StatusUnauthorized}
		}
		info := &sessionInfo{Provider: sessionProviderInfo{ProviderID: 222}}
		info.User.EmailAddress = email
		return info, nil
	}
	t.Cleanup(func() { sessionInfoFetcher = previous })

	session, ok, err := TryResumeSession(context.Background(), email)
	if err != nil || !ok || session.ProviderID != 222 || session.CachedProviderID() != 111 || session.DeveloperTeamID != "TEAM111111" {
		t.Fatalf("TryResumeSession() = %+v, %t, %v, want a session to be switched to the saved provider 111", session, ok, err)
	}
}
