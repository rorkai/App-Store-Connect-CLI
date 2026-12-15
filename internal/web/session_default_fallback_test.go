package web

import (
	"errors"
	"net/http"
	"net/http/cookiejar"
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

type failingGetSetKeyring struct {
	keyring.Keyring
	getErr error
	setErr error
}

func (f failingGetSetKeyring) Get(string) (keyring.Item, error) { return keyring.Item{}, f.getErr }
func (f failingGetSetKeyring) Set(keyring.Item) error           { return f.setErr }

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
		source, err := persistSessionBySelectionLocked(resolveWriteSelection(), webSessionCacheKey("ci@example.com"), sess, nil, nil)
		if err != nil {
			t.Fatalf("default-mode save failed on -25308: %v", err)
		}
		if source != CachedSessionSourceFile {
			t.Fatalf("saved source = %v, want CachedSessionSourceFile", source)
		}
		loaded, ok, err := readSessionFromFile(webSessionCacheKey("ci@example.com"))
		if err != nil || !ok || loaded.UserEmail != "ci@example.com" {
			t.Fatalf("expected fallback file session, got ok=%t err=%v email=%q", ok, err, loaded.UserEmail)
		}
	})

	t.Run("explicit keychain mode still fails with access error", func(t *testing.T) {
		t.Setenv(webSessionBackendEnv, "keychain")
		_, err := persistSessionBySelectionLocked(resolveWriteSelection(), webSessionCacheKey("ci@example.com"), sess, nil, nil)
		if !errors.Is(err, auth.ErrKeychainInteractionNotAllowed) {
			t.Fatalf("explicit keychain err = %v, want ErrKeychainInteractionNotAllowed", err)
		}
	})
}

func TestDefaultWebSessionSaveDoesNotFallbackOnExplicitUserDenial(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, dir)

	origOpen := sessionKeyringOpen
	sessionKeyringOpen = func() (keyring.Keyring, error) {
		return failingSetKeyring{
			Keyring: keyring.NewArrayKeyring(nil),
			setErr:  errors.New("SecItemAdd failed (-25293)"),
		}, nil
	}
	t.Cleanup(func() { sessionKeyringOpen = origOpen })

	key := webSessionCacheKey("denied@example.com")
	sess := persistedSession{
		Version:   webSessionCacheVersion,
		UpdatedAt: time.Now(),
		UserEmail: "denied@example.com",
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com": {{Name: "myacinfo", Value: "cookie-denied"}},
		},
	}

	_, err := persistSessionBySelectionLocked(resolveWriteSelection(), key, sess, nil, nil)
	if !errors.Is(err, auth.ErrKeychainAccessDenied) {
		t.Fatalf("explicit denial err = %v, want ErrKeychainAccessDenied", err)
	}
	if _, ok, readErr := readSessionFromFile(key); readErr != nil || ok {
		t.Fatalf("expected no plaintext fallback file after user denial, got ok=%t err=%v", ok, readErr)
	}
}

func TestDefaultWebSessionFallbackMergesFileAndUpdatesCachedSource(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, dir)

	origOpen := sessionKeyringOpen
	sessionKeyringOpen = func() (keyring.Keyring, error) {
		return failingSetKeyring{
			Keyring: keyring.NewArrayKeyring(nil),
			setErr:  errors.New("SecItemAdd failed (-25308)"),
		}, nil
	}
	t.Cleanup(func() { sessionKeyringOpen = origOpen })

	email := "merge@example.com"
	key := webSessionCacheKey(email)
	existingFile := persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  time.Now(),
		Generation: "gen-newer",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {
				{Name: "myacinfo", Value: "rotated-cookie"},
				{Name: "itctx", Value: "untouched-cookie"},
			},
		},
	}
	if err := writeSessionToFile(key, existingFile); err != nil {
		t.Fatalf("writeSessionToFile() error: %v", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse("https://appstoreconnect.apple.com/")
	jar.SetCookies(origin, []*http.Cookie{
		{Name: "myacinfo", Value: "stale-cookie"},
	})
	tracked := newSessionCookieTrackingJarWithCached(jar, &persistedSession{
		Version:    webSessionCacheVersion,
		Generation: "gen-older",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "stale-cookie"}},
		},
	})
	tracked.SetCookies(origin, []*http.Cookie{{Name: "dqsid", Value: "new-dqsid", Path: "/", Expires: time.Now().Add(24 * time.Hour)}})

	authSess := &AuthSession{
		Client:           &http.Client{Jar: tracked},
		UserEmail:        email,
		cachedSource:     CachedSessionSourceKeychain,
		cachedGeneration: "gen-older",
	}
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("PersistSession() error = %v", err)
	}
	if authSess.cachedSource != CachedSessionSourceFile {
		t.Fatalf("authSess.cachedSource = %v, want CachedSessionSourceFile", authSess.cachedSource)
	}
	loaded, ok, err := readSessionFromFile(key)
	if err != nil || !ok {
		t.Fatalf("readSessionFromFile() ok=%t err=%v", ok, err)
	}
	cookies := map[string]string{}
	for _, c := range loaded.Cookies["https://appstoreconnect.apple.com/"] {
		cookies[c.Name] = c.Value
	}
	if cookies["myacinfo"] != "rotated-cookie" || cookies["dqsid"] != "new-dqsid" || cookies["itctx"] != "untouched-cookie" {
		t.Fatalf("expected merged cookies on fallback, got %+v", cookies)
	}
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
	if _, err := persistSessionBySelectionLocked(resolveWriteSelection(), keyB, sessB, nil, nil); err != nil {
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

func TestExplicitKeychainSavePreservesFileLastPointer(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionCacheDirEnv, dir)
	withArraySessionKeyring(t)

	keyA := webSessionCacheKey("file-only@example.com")
	if err := writeSessionToFile(keyA, persistedSession{
		Version:   webSessionCacheVersion,
		UpdatedAt: time.Now(),
		UserEmail: "file-only@example.com",
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com": {{Name: "myacinfo", Value: "cookie-a"}},
		},
	}); err != nil {
		t.Fatalf("writeSessionToFile(A) error: %v", err)
	}

	t.Setenv(webSessionBackendEnv, "keychain")
	keyB := webSessionCacheKey("keychain-explicit@example.com")
	if _, err := persistSessionBySelectionLocked(resolveWriteSelection(), keyB, persistedSession{
		Version:   webSessionCacheVersion,
		UpdatedAt: time.Now(),
		UserEmail: "keychain-explicit@example.com",
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com": {{Name: "myacinfo", Value: "cookie-b"}},
		},
	}, nil, nil); err != nil {
		t.Fatalf("explicit keychain save(B) error: %v", err)
	}

	lastKey, ok, err := readLastKeyFromFile()
	if err != nil || !ok || lastKey != keyA {
		t.Fatalf("explicit keychain save should preserve file last.json=%q, got ok=%t key=%q err=%v", keyA, ok, lastKey, err)
	}
}

func TestDefaultWebSessionImportFallsBackToFileOnLockedKeychain(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, dir)

	origOpen := sessionKeyringOpen
	sessionKeyringOpen = func() (keyring.Keyring, error) {
		return failingGetSetKeyring{
			Keyring: keyring.NewArrayKeyring(nil),
			getErr:  errors.New("SecItemCopyMatching failed (-25308)"),
			setErr:  errors.New("SecItemAdd failed (-25308)"),
		}, nil
	}
	t.Cleanup(func() { sessionKeyringOpen = origOpen })

	key := webSessionCacheKey("import-ci@example.com")
	sess1 := persistedSession{
		Version:   webSessionCacheVersion,
		UpdatedAt: time.Now(),
		UserEmail: "import-ci@example.com",
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com": {{Name: "myacinfo", Value: "v1"}},
		},
	}
	if err := persistImportedSessionBySelection(resolveWriteSelection(), key, sess1, false); err != nil {
		t.Fatalf("default-mode import (!overwrite) failed on -25308: %v", err)
	}
	loaded, ok, err := readSessionFromFile(key)
	if err != nil || !ok || loaded.Cookies["https://appstoreconnect.apple.com"][0].Value != "v1" {
		t.Fatalf("expected imported v1 in file cache, got ok=%t err=%v sess=%+v", ok, err, loaded)
	}

	sess2 := persistedSession{
		Version:   webSessionCacheVersion,
		UpdatedAt: time.Now(),
		UserEmail: "import-ci@example.com",
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com": {{Name: "myacinfo", Value: "v2"}},
		},
	}
	if err := persistImportedSessionBySelection(resolveWriteSelection(), key, sess2, true); err != nil {
		t.Fatalf("default-mode import (overwrite) failed on -25308: %v", err)
	}
	loaded, ok, err = readSessionFromFile(key)
	if err != nil || !ok || loaded.Cookies["https://appstoreconnect.apple.com"][0].Value != "v2" {
		t.Fatalf("expected overwritten v2 in file cache, got ok=%t err=%v sess=%+v", ok, err, loaded)
	}
}
