package web

import (
	"context"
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

func TestDefaultWebSessionSaveFallsBackToFileOnKeychainInteractionError(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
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
		sessCopy := sess
		source, err := persistSessionBySelectionLocked(resolveWriteSelection(), webSessionCacheKey("ci@example.com"), &sessCopy, nil)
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
		sessCopy := sess
		_, err := persistSessionBySelectionLocked(resolveWriteSelection(), webSessionCacheKey("ci@example.com"), &sessCopy, nil)
		if !errors.Is(err, auth.ErrKeychainInteractionNotAllowed) {
			t.Fatalf("explicit keychain err = %v, want ErrKeychainInteractionNotAllowed", err)
		}
	})
}

func TestDefaultWebSessionSaveDoesNotFallbackOnExplicitUserDenial(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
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

	_, err := persistSessionBySelectionLocked(resolveWriteSelection(), key, &sess, nil)
	if !errors.Is(err, auth.ErrKeychainAccessDenied) {
		t.Fatalf("explicit denial err = %v, want ErrKeychainAccessDenied", err)
	}
	if _, ok, readErr := readSessionFromFile(key); readErr != nil || ok {
		t.Fatalf("expected no plaintext fallback file after user denial, got ok=%t err=%v", ok, readErr)
	}
}

func TestDefaultWebSessionFallbackMergesFileAndUpdatesCachedSource(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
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
	now := time.Now().UTC()
	existingFile := persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  now,
		Generation: "gen-newer",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {
				{Name: "myacinfo", Value: "rotated-cookie", Path: "/", Expires: now.Add(24 * time.Hour)},
				{Name: "itctx", Value: "untouched-cookie", Path: "/", Expires: now.Add(24 * time.Hour)},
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
		{Name: "myacinfo", Value: "stale-cookie", Path: "/", Expires: now.Add(24 * time.Hour)},
	})
	tracked := newSessionCookieTrackingJarWithCached(jar, &persistedSession{
		Version:    webSessionCacheVersion,
		Generation: "gen-older",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "stale-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	})
	tracked.SetCookies(origin, []*http.Cookie{{Name: "dqsid", Value: "new-dqsid", Path: "/", Expires: now.Add(24 * time.Hour)}})

	authSess := &AuthSession{
		Client:           &http.Client{Jar: tracked},
		UserEmail:        email,
		cachedSource:     CachedSessionSourceKeychain,
		cachedGeneration: "gen-older",
		cachedUpdatedAt:  now.Add(-time.Minute),
	}
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("PersistSession() error = %v", err)
	}
	if authSess.persistedSource != CachedSessionSourceFile {
		t.Fatalf("authSess.persistedSource = %v, want CachedSessionSourceFile", authSess.persistedSource)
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
	withStubbedSessionSharedLockRoot(t, t.TempDir())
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
	if _, err := persistSessionBySelectionLocked(resolveWriteSelection(), keyB, &sessB, nil); err != nil {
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
	withStubbedSessionSharedLockRoot(t, t.TempDir())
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
	sessExplicit := persistedSession{
		Version:   webSessionCacheVersion,
		UpdatedAt: time.Now(),
		UserEmail: "keychain-explicit@example.com",
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com": {{Name: "myacinfo", Value: "cookie-b"}},
		},
	}
	if _, err := persistSessionBySelectionLocked(resolveWriteSelection(), keyB, &sessExplicit, nil); err != nil {
		t.Fatalf("explicit keychain save(B) error: %v", err)
	}

	lastKey, ok, err := readLastKeyFromFile()
	if err != nil || !ok || lastKey != keyA {
		t.Fatalf("explicit keychain save should preserve file last.json=%q, got ok=%t key=%q err=%v", keyA, ok, lastKey, err)
	}
}

func TestFileSessionPreservesNewerFileCookiesDuringKeychainMigration(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, dir)
	withArraySessionKeyring(t)

	email := "migrate@example.com"
	key := webSessionCacheKey(email)
	if err := writeSessionToFile(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  time.Now(),
		Generation: "gen-newer",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {
				{Name: "myacinfo", Value: "rotated-cookie"},
				{Name: "itctx", Value: "concurrent-cookie"},
			},
		},
	}); err != nil {
		t.Fatalf("writeSessionToFile() error: %v", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse("https://appstoreconnect.apple.com/")
	jar.SetCookies(origin, []*http.Cookie{{Name: "myacinfo", Value: "stale-cookie", Path: "/", Expires: time.Now().Add(24 * time.Hour)}})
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
		cachedSource:     CachedSessionSourceFile,
		cachedGeneration: "gen-older",
	}
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("PersistSession() error = %v", err)
	}

	loaded, ok, err := readSessionFromKeychain(key)
	if err != nil || !ok {
		t.Fatalf("readSessionFromKeychain() ok=%t err=%v", ok, err)
	}
	cookies := map[string]string{}
	for _, c := range loaded.Cookies["https://appstoreconnect.apple.com/"] {
		cookies[c.Name] = c.Value
	}
	if cookies["myacinfo"] != "rotated-cookie" || cookies["itctx"] != "concurrent-cookie" || cookies["dqsid"] != "new-dqsid" {
		t.Fatalf("expected merged cookies in migrated keychain session, got %+v", cookies)
	}
}

func TestDefaultWebSessionFallbackSkipsRejectedGenerationlessFileOnResume(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionCacheEnabledEnv, "1")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, dir)

	baseKeyring := keyring.NewArrayKeyring(nil)
	origOpen := sessionKeyringOpen
	allowSet := true
	sessionKeyringOpen = func() (keyring.Keyring, error) {
		if allowSet {
			return baseKeyring, nil
		}
		return failingSetKeyring{
			Keyring: baseKeyring,
			setErr:  errors.New("SecItemAdd failed (-25308)"),
		}, nil
	}
	t.Cleanup(func() { sessionKeyringOpen = origOpen })

	email := "rejected@example.com"
	key := webSessionCacheKey(email)
	now := time.Now().UTC()
	if err := writeSessionToKeychain(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  now.Add(-time.Minute),
		Generation: "gen-keychain",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "valid-keychain-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	}); err != nil {
		t.Fatalf("writeSessionToKeychain() error: %v", err)
	}
	if err := writeSessionToFile(key, persistedSession{
		Version:   webSessionCacheVersion,
		UpdatedAt: now,
		UserEmail: email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "expired-imported-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	}); err != nil {
		t.Fatalf("writeSessionToFile() error: %v", err)
	}

	origFetcher := sessionInfoFetcher
	sessionInfoFetcher = func(ctx context.Context, client *http.Client) (*sessionInfo, error) {
		target, _ := url.Parse(olympusSessionURL)
		for _, c := range client.Jar.Cookies(target) {
			if c.Name == "myacinfo" && c.Value == "valid-keychain-cookie" {
				return &sessionInfo{
					User: struct {
						EmailAddress string `json:"emailAddress"`
					}{EmailAddress: email},
				}, nil
			}
		}
		return nil, &sessionInfoStatusError{Status: http.StatusUnauthorized}
	}
	t.Cleanup(func() { sessionInfoFetcher = origFetcher })

	allowSet = false
	resumed, ok, err := TryResumeSession(context.Background(), email)
	if err != nil || !ok || resumed == nil {
		t.Fatalf("TryResumeSession() ok=%t err=%v", ok, err)
	}

	loaded, ok, err := readSessionFromFile(key)
	if err != nil || !ok {
		t.Fatalf("readSessionFromFile() ok=%t err=%v", ok, err)
	}
	cookies := map[string]string{}
	for _, c := range loaded.Cookies["https://appstoreconnect.apple.com/"] {
		cookies[c.Name] = c.Value
	}
	if cookies["myacinfo"] != "valid-keychain-cookie" {
		t.Fatalf("expected validated keychain cookie to replace rejected generationless file cookie, got %+v", cookies)
	}
}

func TestDefaultWebSessionFallbackSkipsExpiredFileAndMergesLaterKeychainMigration(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, dir)

	baseKeyring := keyring.NewArrayKeyring(nil)
	origOpen := sessionKeyringOpen
	allowSet := false
	sessionKeyringOpen = func() (keyring.Keyring, error) {
		if allowSet {
			return baseKeyring, nil
		}
		return failingSetKeyring{
			Keyring: baseKeyring,
			setErr:  errors.New("SecItemAdd failed (-25308)"),
		}, nil
	}
	t.Cleanup(func() { sessionKeyringOpen = origOpen })

	email := "roundtrip@example.com"
	key := webSessionCacheKey(email)
	now := time.Now().UTC()
	if err := writeSessionToFile(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  now,
		Generation: "gen-expired-file",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "dead-cookie", Path: "/", Expires: now.Add(-time.Hour)}},
		},
	}); err != nil {
		t.Fatalf("writeSessionToFile() error: %v", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse("https://appstoreconnect.apple.com/")
	jar.SetCookies(origin, []*http.Cookie{{Name: "myacinfo", Value: "live-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}})
	tracked := newSessionCookieTrackingJarWithCached(jar, &persistedSession{
		Version:    webSessionCacheVersion,
		Generation: "gen-live",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "live-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	})

	tracked.SetCookies(origin, []*http.Cookie{{Name: "dqsid", Value: "local-update-during-fallback", Path: "/", Expires: now.Add(24 * time.Hour)}})
	authSess := &AuthSession{
		Client:           &http.Client{Jar: tracked},
		UserEmail:        email,
		cachedSource:     CachedSessionSourceKeychain,
		cachedGeneration: "gen-live",
		cachedUpdatedAt:  now.Add(-time.Minute),
	}
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("fallback PersistSession() error = %v", err)
	}

	loaded, ok, err := readSessionFromFile(key)
	if err != nil || !ok {
		t.Fatalf("readSessionFromFile() ok=%t err=%v", ok, err)
	}
	fallbackCookies := map[string]string{}
	for _, c := range loaded.Cookies["https://appstoreconnect.apple.com/"] {
		fallbackCookies[c.Name] = c.Value
	}
	if fallbackCookies["myacinfo"] != "live-cookie" || fallbackCookies["dqsid"] != "local-update-during-fallback" {
		t.Fatalf("expired file entry should not wipe validated cookies on fallback, got %+v", fallbackCookies)
	}

	// Simulate another process migrating the fallback file to keychain with rotated cookies and deleting the file.
	allowSet = true
	if err := deleteMirroredSessionFromFile(key); err != nil {
		t.Fatalf("deleteMirroredSessionFromFile() error: %v", err)
	}
	if err := writeSessionToKeychain(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  time.Now().UTC().Add(time.Minute),
		Generation: "gen-migrated-newer",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {
				{Name: "myacinfo", Value: "peer-rotated-cookie", Path: "/", Expires: now.Add(24 * time.Hour)},
				{Name: "itctx", Value: "peer-itctx", Path: "/", Expires: now.Add(24 * time.Hour)},
			},
		},
	}); err != nil {
		t.Fatalf("writeSessionToKeychain() error: %v", err)
	}

	tracked.SetCookies(origin, []*http.Cookie{{Name: "dqsid", Value: "local-dqsid", Path: "/", Expires: now.Add(24 * time.Hour)}})
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("post-fallback keychain PersistSession() error = %v", err)
	}
	migrated, ok, err := readSessionFromKeychain(key)
	if err != nil || !ok {
		t.Fatalf("readSessionFromKeychain() ok=%t err=%v", ok, err)
	}
	cookies := map[string]string{}
	for _, c := range migrated.Cookies["https://appstoreconnect.apple.com/"] {
		cookies[c.Name] = c.Value
	}
	if cookies["myacinfo"] != "peer-rotated-cookie" || cookies["itctx"] != "peer-itctx" || cookies["dqsid"] != "local-dqsid" {
		t.Fatalf("expected post-fallback save to merge newer keychain cookies, got %+v", cookies)
	}
}

func TestPostMigrationSavePreservesNewerKeychainCookies(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, dir)
	withArraySessionKeyring(t)

	email := "post-migrate@example.com"
	key := webSessionCacheKey(email)
	now := time.Now().UTC()
	if err := writeSessionToKeychain(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  now,
		Generation: "gen-keychain-t1",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {
				{Name: "myacinfo", Value: "peer-keychain-cookie", Path: "/", Expires: now.Add(24 * time.Hour)},
			},
		},
	}); err != nil {
		t.Fatalf("writeSessionToKeychain() error: %v", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse("https://appstoreconnect.apple.com/")
	jar.SetCookies(origin, []*http.Cookie{{Name: "myacinfo", Value: "old-file-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}})
	tracked := newSessionCookieTrackingJarWithCached(jar, &persistedSession{
		Version:    webSessionCacheVersion,
		Generation: "gen-file-t0",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "old-file-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	})

	authSess := &AuthSession{
		Client:           &http.Client{Jar: tracked},
		UserEmail:        email,
		cachedSource:     CachedSessionSourceFile,
		cachedGeneration: "gen-file-t0",
		cachedUpdatedAt:  now.Add(-time.Minute),
	}
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("first PersistSession() error = %v", err)
	}
	if authSess.persistedSource != CachedSessionSourceKeychain {
		t.Fatalf("persistedSource = %v, want CachedSessionSourceKeychain", authSess.persistedSource)
	}

	if err := writeSessionToKeychain(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  time.Now().UTC().Add(time.Minute),
		Generation: "gen-keychain-t2",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {
				{Name: "myacinfo", Value: "peer-keychain-cookie", Path: "/", Expires: now.Add(24 * time.Hour)},
			},
		},
	}); err != nil {
		t.Fatalf("writeSessionToKeychain() error: %v", err)
	}

	tracked.SetCookies(origin, []*http.Cookie{{Name: "dqsid", Value: "second-save-dqsid", Path: "/", Expires: now.Add(24 * time.Hour)}})
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("second PersistSession() error = %v", err)
	}
	loaded, ok, err := readSessionFromKeychain(key)
	if err != nil || !ok {
		t.Fatalf("readSessionFromKeychain() ok=%t err=%v", ok, err)
	}
	cookies := map[string]string{}
	for _, c := range loaded.Cookies["https://appstoreconnect.apple.com/"] {
		cookies[c.Name] = c.Value
	}
	if cookies["myacinfo"] != "peer-keychain-cookie" || cookies["dqsid"] != "second-save-dqsid" {
		t.Fatalf("expected second save after migration to preserve peer keychain cookie, got %+v", cookies)
	}
}

func TestKeychainMergePreservedWhenSetFallsBackToFile(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, dir)

	baseKeyring := keyring.NewArrayKeyring(nil)
	allowSet := true
	origOpen := sessionKeyringOpen
	sessionKeyringOpen = func() (keyring.Keyring, error) {
		if allowSet {
			return baseKeyring, nil
		}
		return failingSetKeyring{
			Keyring: baseKeyring,
			setErr:  errors.New("SecItemAdd failed (-25308)"),
		}, nil
	}
	t.Cleanup(func() { sessionKeyringOpen = origOpen })

	email := "merge-before-fallback@example.com"
	key := webSessionCacheKey(email)
	now := time.Now().UTC()
	if err := writeSessionToKeychain(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  now,
		Generation: "gen-keychain-newer",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "newer-keychain-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	}); err != nil {
		t.Fatalf("writeSessionToKeychain() error: %v", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse("https://appstoreconnect.apple.com/")
	jar.SetCookies(origin, []*http.Cookie{{Name: "myacinfo", Value: "stale-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}})
	tracked := newSessionCookieTrackingJarWithCached(jar, &persistedSession{
		Version:    webSessionCacheVersion,
		Generation: "gen-keychain-older",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "stale-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	})
	tracked.SetCookies(origin, []*http.Cookie{{Name: "dqsid", Value: "new-dqsid", Path: "/", Expires: now.Add(24 * time.Hour)}})

	authSess := &AuthSession{
		Client:           &http.Client{Jar: tracked},
		UserEmail:        email,
		cachedSource:     CachedSessionSourceKeychain,
		cachedGeneration: "gen-keychain-older",
		cachedUpdatedAt:  now.Add(-time.Minute),
	}

	allowSet = false
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("PersistSession() fallback error = %v", err)
	}
	loaded, ok, err := readSessionFromFile(key)
	if err != nil || !ok {
		t.Fatalf("readSessionFromFile() ok=%t err=%v", ok, err)
	}
	cookies := map[string]string{}
	for _, c := range loaded.Cookies["https://appstoreconnect.apple.com/"] {
		cookies[c.Name] = c.Value
	}
	if cookies["myacinfo"] != "newer-keychain-cookie" || cookies["dqsid"] != "new-dqsid" {
		t.Fatalf("expected fallback file to preserve merged keychain cookies, got %+v", cookies)
	}
}

func TestNewerFileBeatsOlderKeychainDuringMigration(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, dir)
	withArraySessionKeyring(t)

	email := "freshest-wins@example.com"
	key := webSessionCacheKey(email)
	t0 := time.Now().UTC().Add(-2 * time.Minute)
	t1 := t0.Add(time.Minute)
	t2 := t1.Add(time.Minute)

	if err := writeSessionToKeychain(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  t1,
		Generation: "gen-keychain-t1",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "older-keychain-t1", Path: "/", Expires: t2.Add(24 * time.Hour)}},
		},
	}); err != nil {
		t.Fatalf("writeSessionToKeychain() error: %v", err)
	}
	if err := writeSessionToFile(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  t2,
		Generation: "gen-file-t2",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "freshest-file-t2", Path: "/", Expires: t2.Add(24 * time.Hour)}},
		},
	}); err != nil {
		t.Fatalf("writeSessionToFile() error: %v", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse("https://appstoreconnect.apple.com/")
	jar.SetCookies(origin, []*http.Cookie{{Name: "myacinfo", Value: "stale-t0", Path: "/", Expires: t2.Add(24 * time.Hour)}})
	tracked := newSessionCookieTrackingJarWithCached(jar, &persistedSession{
		Version:    webSessionCacheVersion,
		Generation: "gen-file-t0",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "stale-t0", Path: "/", Expires: t2.Add(24 * time.Hour)}},
		},
	})

	authSess := &AuthSession{
		Client:           &http.Client{Jar: tracked},
		UserEmail:        email,
		cachedSource:     CachedSessionSourceFile,
		cachedGeneration: "gen-file-t0",
		cachedUpdatedAt:  t0,
	}
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("PersistSession() error = %v", err)
	}
	loaded, ok, err := readSessionFromKeychain(key)
	if err != nil || !ok {
		t.Fatalf("readSessionFromKeychain() ok=%t err=%v", ok, err)
	}
	cookies := map[string]string{}
	for _, c := range loaded.Cookies["https://appstoreconnect.apple.com/"] {
		cookies[c.Name] = c.Value
	}
	if cookies["myacinfo"] != "freshest-file-t2" {
		t.Fatalf("expected freshest T2 file cookie to beat older T1 keychain cookie, got %+v", cookies)
	}
}

func TestPostMigrationKeychainSavePreservesNewerFileRefresh(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, dir)
	withArraySessionKeyring(t)

	email := "post-migrate-file@example.com"
	key := webSessionCacheKey(email)
	now := time.Now().UTC()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse("https://appstoreconnect.apple.com/")
	jar.SetCookies(origin, []*http.Cookie{{Name: "myacinfo", Value: "initial-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}})
	tracked := newSessionCookieTrackingJarWithCached(jar, &persistedSession{
		Version:    webSessionCacheVersion,
		Generation: "gen-t0",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "initial-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	})

	authSess := &AuthSession{
		Client:           &http.Client{Jar: tracked},
		UserEmail:        email,
		cachedSource:     CachedSessionSourceFile,
		cachedGeneration: "gen-t0",
		cachedUpdatedAt:  now.Add(-time.Minute),
	}
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("initial migration PersistSession() error = %v", err)
	}

	// Another process writes a newer file session after migration.
	if err := writeSessionToFile(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  time.Now().UTC().Add(time.Minute),
		Generation: "gen-file-newer",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "peer-file-rotated", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	}); err != nil {
		t.Fatalf("writeSessionToFile() error: %v", err)
	}

	tracked.SetCookies(origin, []*http.Cookie{{Name: "dqsid", Value: "local-dqsid", Path: "/", Expires: now.Add(24 * time.Hour)}})
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("second PersistSession() error = %v", err)
	}

	loaded, ok, err := readSessionFromKeychain(key)
	if err != nil || !ok {
		t.Fatalf("readSessionFromKeychain() ok=%t err=%v", ok, err)
	}
	cookies := map[string]string{}
	for _, c := range loaded.Cookies["https://appstoreconnect.apple.com/"] {
		cookies[c.Name] = c.Value
	}
	if cookies["myacinfo"] != "peer-file-rotated" || cookies["dqsid"] != "local-dqsid" {
		t.Fatalf("expected post-migration keychain save to preserve newer file refresh, got %+v", cookies)
	}
}

func TestCrossBackendFallbackIgnoresAnonymousFileEntry(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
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

	email := "named@example.com"
	key := webSessionCacheKey(email)
	now := time.Now().UTC()
	if err := writeSessionToFile(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  now.Add(time.Minute),
		Generation: "gen-anon",
		UserEmail:  "",
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "anonymous-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	}); err != nil {
		t.Fatalf("writeSessionToFile() error: %v", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse("https://appstoreconnect.apple.com/")
	jar.SetCookies(origin, []*http.Cookie{{Name: "myacinfo", Value: "validated-keychain-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}})
	tracked := newSessionCookieTrackingJarWithCached(jar, &persistedSession{
		Version:    webSessionCacheVersion,
		Generation: "gen-keychain",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "validated-keychain-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	})

	authSess := &AuthSession{
		Client:           &http.Client{Jar: tracked},
		UserEmail:        email,
		cachedSource:     CachedSessionSourceKeychain,
		cachedGeneration: "gen-keychain",
		cachedUpdatedAt:  now,
	}
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("PersistSession() error = %v", err)
	}

	loaded, ok, err := readSessionFromFile(key)
	if err != nil || !ok {
		t.Fatalf("readSessionFromFile() ok=%t err=%v", ok, err)
	}
	cookies := map[string]string{}
	for _, c := range loaded.Cookies["https://appstoreconnect.apple.com/"] {
		cookies[c.Name] = c.Value
	}
	if cookies["myacinfo"] != "validated-keychain-cookie" {
		t.Fatalf("anonymous file entry must not overwrite validated keychain cookie, got %+v", cookies)
	}
}

func TestExplicitKeychainRefreshDoesNotMergeNewerFileEntry(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionBackendEnv, "keychain")
	t.Setenv(webSessionCacheDirEnv, dir)
	withArraySessionKeyring(t)

	email := "explicit-keychain@example.com"
	key := webSessionCacheKey(email)
	now := time.Now().UTC()
	if err := writeSessionToFile(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  now.Add(time.Minute),
		Generation: "gen-unvalidated-file",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "bad-file-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	}); err != nil {
		t.Fatalf("writeSessionToFile() error: %v", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse("https://appstoreconnect.apple.com/")
	jar.SetCookies(origin, []*http.Cookie{{Name: "myacinfo", Value: "valid-keychain-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}})
	tracked := newSessionCookieTrackingJarWithCached(jar, &persistedSession{
		Version:    webSessionCacheVersion,
		Generation: "gen-keychain",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "valid-keychain-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	})

	authSess := &AuthSession{
		Client:           &http.Client{Jar: tracked},
		UserEmail:        email,
		cachedSource:     CachedSessionSourceKeychain,
		cachedGeneration: "gen-keychain",
		cachedUpdatedAt:  now,
	}
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("PersistSession() error = %v", err)
	}

	loaded, ok, err := readSessionFromKeychain(key)
	if err != nil || !ok {
		t.Fatalf("readSessionFromKeychain() ok=%t err=%v", ok, err)
	}
	if got := loaded.Cookies["https://appstoreconnect.apple.com/"][0].Value; got != "valid-keychain-cookie" {
		t.Fatalf("explicit keychain refresh merged unvalidated file cookie %q, want valid-keychain-cookie", got)
	}
}

func TestMergedFallbackTimestampIsMonotonic(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, dir)

	baseKeyring := keyring.NewArrayKeyring(nil)
	allowSet := true
	origOpen := sessionKeyringOpen
	sessionKeyringOpen = func() (keyring.Keyring, error) {
		if allowSet {
			return baseKeyring, nil
		}
		return failingSetKeyring{
			Keyring: baseKeyring,
			setErr:  errors.New("SecItemAdd failed (-25308)"),
		}, nil
	}
	t.Cleanup(func() { sessionKeyringOpen = origOpen })

	email := "monotonic@example.com"
	key := webSessionCacheKey(email)
	future := time.Now().UTC().Add(5 * time.Minute)
	if err := writeSessionToKeychain(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  future,
		Generation: "gen-future",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "future-cookie", Path: "/", Expires: future.Add(24 * time.Hour)}},
		},
	}); err != nil {
		t.Fatalf("writeSessionToKeychain() error: %v", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	origin, _ := url.Parse("https://appstoreconnect.apple.com/")
	jar.SetCookies(origin, []*http.Cookie{{Name: "myacinfo", Value: "old-cookie", Path: "/", Expires: future.Add(24 * time.Hour)}})
	tracked := newSessionCookieTrackingJarWithCached(jar, &persistedSession{
		Version:    webSessionCacheVersion,
		Generation: "gen-old",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "old-cookie", Path: "/", Expires: future.Add(24 * time.Hour)}},
		},
	})
	authSess := &AuthSession{
		Client:           &http.Client{Jar: tracked},
		UserEmail:        email,
		cachedSource:     CachedSessionSourceKeychain,
		cachedGeneration: "gen-old",
		cachedUpdatedAt:  time.Now().UTC().Add(-time.Minute),
	}

	allowSet = false
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("PersistSession() error = %v", err)
	}
	loaded, ok, err := readSessionFromFile(key)
	if err != nil || !ok {
		t.Fatalf("readSessionFromFile() ok=%t err=%v", ok, err)
	}
	if !loaded.UpdatedAt.After(future) {
		t.Fatalf("merged fallback UpdatedAt = %v, want strictly after merged keychain timestamp %v", loaded.UpdatedAt, future)
	}
}

func TestCloudKitSessionMigrationSkipsASCOnlyKeychainEntry(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
	dir := t.TempDir()
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, dir)
	withArraySessionKeyring(t)

	email := "cloudkit@example.com"
	key := webSessionCacheKey(email)
	now := time.Now().UTC()
	if err := writeSessionToKeychain(key, persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  now.Add(time.Minute),
		Generation: "gen-asc-only",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://appstoreconnect.apple.com/": {{Name: "myacinfo", Value: "asc-only-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	}); err != nil {
		t.Fatalf("writeSessionToKeychain() error: %v", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	idmsaOrigin, _ := url.Parse("https://idmsa.apple.com/")
	jar.SetCookies(idmsaOrigin, []*http.Cookie{{Name: "myacinfo", Value: "cloudkit-idmsa-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}})
	tracked := newSessionCookieTrackingJarWithCached(jar, &persistedSession{
		Version:    webSessionCacheVersion,
		Generation: "gen-cloudkit-file",
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			"https://idmsa.apple.com/": {{Name: "myacinfo", Value: "cloudkit-idmsa-cookie", Path: "/", Expires: now.Add(24 * time.Hour)}},
		},
	})

	authSess := &AuthSession{
		Client:           &http.Client{Jar: tracked},
		UserEmail:        email,
		cachedSource:     CachedSessionSourceFile,
		cachedGeneration: "gen-cloudkit-file",
		cachedUpdatedAt:  now,
	}
	if err := PersistSession(authSess); err != nil {
		t.Fatalf("PersistSession() error = %v", err)
	}
	loaded, ok, err := readSessionFromKeychain(key)
	if err != nil || !ok {
		t.Fatalf("readSessionFromKeychain() ok=%t err=%v", ok, err)
	}
	foundIDMSA := false
	for _, c := range loaded.Cookies["https://idmsa.apple.com/"] {
		if c.Name == "myacinfo" && c.Value == "cloudkit-idmsa-cookie" {
			foundIDMSA = true
		}
	}
	if !foundIDMSA {
		t.Fatalf("expected migrated CloudKit session to preserve idmsa.apple.com myacinfo cookie, got %+v", loaded.Cookies)
	}
}
