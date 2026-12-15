package web

import (
	"errors"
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

func TestDefaultWebSessionSaveFallsBackToFileOnKeychainInteractionError(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionCacheDirEnv, dir)

	origOpen := sessionKeyringOpen
	sessionKeyringOpen = func() (keyring.Keyring, error) {
		return failingSetKeyring{
			Keyring: keyring.NewArrayKeyring(nil),
			setErr:  errors.New("SecItemAdd failed (-25308)"),
		}, nil
	}
	t.Cleanup(func() { sessionKeyringOpen = origOpen })

	sess := persistedSession{
		Version:   webSessionCacheVersion,
		UpdatedAt: time.Now(),
		UserEmail: "ci@example.com",
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com": {{Name: "myacinfo", Value: "cookie-ci"}},
		},
	}

	t.Run("default mode falls back to file cache", func(t *testing.T) {
		t.Setenv(webSessionBackendEnv, "")
		if err := persistSessionBySelectionLocked(resolveWriteSelection(), webSessionCacheKey("ci@example.com"), sess, nil); err != nil {
			t.Fatalf("default-mode save failed on -25308: %v", err)
		}
		loaded, ok, err := readSessionFromFile(webSessionCacheKey("ci@example.com"))
		if err != nil || !ok || loaded.UserEmail != "ci@example.com" {
			t.Fatalf("expected fallback file session, got ok=%t err=%v email=%q", ok, err, loaded.UserEmail)
		}
	})

	t.Run("explicit keychain mode still fails with access error", func(t *testing.T) {
		t.Setenv(webSessionBackendEnv, "keychain")
		err := persistSessionBySelectionLocked(resolveWriteSelection(), webSessionCacheKey("ci@example.com"), sess, nil)
		if !errors.Is(err, auth.ErrKeychainInteractionNotAllowed) {
			t.Fatalf("explicit keychain err = %v, want ErrKeychainInteractionNotAllowed", err)
		}
	})
}

func TestDefaultWebSessionKeychainSaveClearsStaleFileLastPointer(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, dir)
	withArraySessionKeyring(t)

	keyA := webSessionCacheKey("account-a@example.com")
	sessA := persistedSession{
		Version:   webSessionCacheVersion,
		UpdatedAt: time.Now().Add(-time.Hour),
		UserEmail: "account-a@example.com",
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com": {{Name: "myacinfo", Value: "cookie-a"}},
		},
	}
	if err := writeSessionToFile(keyA, sessA); err != nil {
		t.Fatalf("writeSessionToFile(A) error: %v", err)
	}

	keyB := webSessionCacheKey("account-b@example.com")
	sessB := persistedSession{
		Version:   webSessionCacheVersion,
		UpdatedAt: time.Now(),
		UserEmail: "account-b@example.com",
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com": {{Name: "myacinfo", Value: "cookie-b"}},
		},
	}
	if err := persistSessionBySelectionLocked(resolveWriteSelection(), keyB, sessB, nil); err != nil {
		t.Fatalf("default-mode keychain save(B) error: %v", err)
	}

	loaded, _, _, ok, err := readLastSessionBySelection(resolveBackendSelection())
	if err != nil || !ok {
		t.Fatalf("readLastSessionBySelection() ok=%t err=%v", ok, err)
	}
	if loaded.UserEmail != "account-b@example.com" {
		t.Fatalf("resumed last session %q, want account-b@example.com (stale file last.json should be cleared)", loaded.UserEmail)
	}
}
