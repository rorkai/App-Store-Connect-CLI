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

func newTestPersistedSession(email, generation string, updatedAt time.Time, origin string, cookies ...pCookie) persistedSession {
	return persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  updatedAt,
		Generation: generation,
		UserEmail:  email,
		Cookies: map[string][]pCookie{
			origin: cookies,
		},
	}
}

func newTestTrackedAuthSession(t *testing.T, email, generation string, source CachedSessionSource, updatedAt time.Time, origin string, initial []*http.Cookie, touched []*http.Cookie) *AuthSession {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	parsedOrigin, err := url.Parse(origin)
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(parsedOrigin, initial)
	cachedCookies := make([]pCookie, 0, len(initial))
	for _, c := range initial {
		cachedCookies = append(cachedCookies, pCookie{
			Name:    c.Name,
			Value:   c.Value,
			Path:    c.Path,
			Expires: c.Expires,
		})
	}
	tracked := newSessionCookieTrackingJarWithCached(jar, &persistedSession{
		Version:    webSessionCacheVersion,
		Generation: generation,
		UserEmail:  email,
		Cookies:    map[string][]pCookie{origin: cachedCookies},
	})
	if len(touched) > 0 {
		tracked.SetCookies(parsedOrigin, touched)
	}
	return &AuthSession{
		Client:           &http.Client{Jar: tracked},
		UserEmail:        email,
		cachedSource:     source,
		cachedGeneration: generation,
		cachedUpdatedAt:  updatedAt,
	}
}

func cookieMapForOrigin(sess persistedSession, origin string) map[string]string {
	out := make(map[string]string, len(sess.Cookies[origin]))
	for _, c := range sess.Cookies[origin] {
		out[c.Name] = c.Value
	}
	return out
}

func TestDefaultWebSessionKeychainFallbackAndAccessErrors(t *testing.T) {
	now := time.Now().UTC()
	email := "ci@example.com"
	key := webSessionCacheKey(email)
	sess := newTestPersistedSession(email, "gen-1", now, "https://appstoreconnect.apple.com/", pCookie{
		Name: "myacinfo", Value: "cookie-ci", Path: "/", Expires: now.Add(24 * time.Hour),
	})

	tests := []struct {
		name         string
		backend      string
		setErr       error
		wantErr      error
		wantSource   CachedSessionSource
		wantFileSave bool
	}{
		{
			name:         "default mode falls back to file on -25308",
			backend:      "",
			setErr:       errors.New("SecItemAdd failed (-25308)"),
			wantSource:   CachedSessionSourceFile,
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
			source, err := persistSessionBySelectionLocked(resolveWriteSelection(), key, &sessCopy, nil, false)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatalf("unexpected err = %v", err)
			}
			if tc.wantSource != CachedSessionSourceUnknown && source != tc.wantSource {
				t.Fatalf("source = %v, want %v", source, tc.wantSource)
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
	sessA := newTestPersistedSession("account-a@example.com", "gen-a", now.Add(-time.Hour), "https://appstoreconnect.apple.com/", pCookie{
		Name: "myacinfo", Value: "cookie-a", Path: "/", Expires: now.Add(24 * time.Hour),
	})
	sessB := newTestPersistedSession("account-b@example.com", "gen-b", now, "https://appstoreconnect.apple.com/", pCookie{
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
		if _, err := persistSessionBySelectionLocked(resolveWriteSelection(), keyB, &copyB, nil, false); err != nil {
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
		if _, err := persistSessionBySelectionLocked(resolveWriteSelection(), keyB, &copyB, nil, false); err != nil {
			t.Fatal(err)
		}
		lastKey, ok, err := readLastKeyFromFile()
		if err != nil || !ok || lastKey != keyA {
			t.Fatalf("readLastKeyFromFile() = (%q, ok=%t, err=%v), want %q", lastKey, ok, err, keyA)
		}
	})
}

func TestDefaultWebSessionCrossBackendPersistence(t *testing.T) {
	const (
		ascOrigin   = "https://appstoreconnect.apple.com/"
		idmsaOrigin = "https://idmsa.apple.com/"
	)
	now := time.Now().UTC()
	exp := now.Add(24 * time.Hour)

	tests := []struct {
		name               string
		backend            string
		keychainSetFails   bool
		source             CachedSessionSource
		handleOrigin       string
		handleUpdatedAt    time.Time
		handleInitial      []*http.Cookie
		handleTouched      []*http.Cookie
		seedFile           *persistedSession
		seedKeychain       *persistedSession
		checkDestination   CachedSessionSource
		wantOrigin         string
		wantCookies        map[string]string
		wantFileStillExist bool
		wantAfter          time.Time
	}{
		{
			name:             "keychain fallback merges newer file and updates persistedSource",
			keychainSetFails: true,
			source:           CachedSessionSourceKeychain,
			handleOrigin:     ascOrigin,
			handleUpdatedAt:  now.Add(-time.Minute),
			handleInitial:    []*http.Cookie{{Name: "myacinfo", Value: "stale", Path: "/", Expires: exp}},
			handleTouched:    []*http.Cookie{{Name: "dqsid", Value: "new-dqsid", Path: "/", Expires: exp}},
			seedFile: newTestPersistedSessionPtr("u@example.com", "gen-file-new", now, ascOrigin,
				pCookie{Name: "myacinfo", Value: "rotated", Path: "/", Expires: exp},
				pCookie{Name: "itctx", Value: "untouched", Path: "/", Expires: exp},
			),
			checkDestination: CachedSessionSourceFile,
			wantOrigin:       ascOrigin,
			wantCookies:      map[string]string{"myacinfo": "rotated", "itctx": "untouched", "dqsid": "new-dqsid"},
		},
		{
			name:             "keychain fallback ignores expired file even with local update",
			keychainSetFails: true,
			source:           CachedSessionSourceKeychain,
			handleOrigin:     ascOrigin,
			handleUpdatedAt:  now.Add(-time.Minute),
			handleInitial:    []*http.Cookie{{Name: "myacinfo", Value: "live", Path: "/", Expires: exp}},
			handleTouched:    []*http.Cookie{{Name: "dqsid", Value: "local-dqsid", Path: "/", Expires: exp}},
			seedFile: newTestPersistedSessionPtr("u@example.com", "gen-expired", now, ascOrigin,
				pCookie{Name: "myacinfo", Value: "dead", Path: "/", Expires: now.Add(-time.Hour)},
			),
			checkDestination: CachedSessionSourceFile,
			wantOrigin:       ascOrigin,
			wantCookies:      map[string]string{"myacinfo": "live", "dqsid": "local-dqsid"},
		},
		{
			name:             "keychain fallback ignores anonymous file entry",
			keychainSetFails: true,
			source:           CachedSessionSourceKeychain,
			handleOrigin:     ascOrigin,
			handleUpdatedAt:  now,
			handleInitial:    []*http.Cookie{{Name: "myacinfo", Value: "valid", Path: "/", Expires: exp}},
			seedFile: newTestPersistedSessionPtr("", "gen-anon", now.Add(time.Minute), ascOrigin,
				pCookie{Name: "myacinfo", Value: "anon-cookie", Path: "/", Expires: exp},
			),
			checkDestination: CachedSessionSourceFile,
			wantOrigin:       ascOrigin,
			wantCookies:      map[string]string{"myacinfo": "valid"},
		},
		{
			name:             "keychain merge before -25308 Set failure is preserved in fallback file with monotonic timestamp",
			keychainSetFails: true,
			source:           CachedSessionSourceKeychain,
			handleOrigin:     ascOrigin,
			handleUpdatedAt:  now.Add(-time.Minute),
			handleInitial:    []*http.Cookie{{Name: "myacinfo", Value: "stale", Path: "/", Expires: exp}},
			handleTouched:    []*http.Cookie{{Name: "dqsid", Value: "new-dqsid", Path: "/", Expires: exp}},
			seedKeychain: newTestPersistedSessionPtr("u@example.com", "gen-kc-future", now.Add(5*time.Minute), ascOrigin,
				pCookie{Name: "myacinfo", Value: "kc-rotated", Path: "/", Expires: now.Add(25 * time.Hour)},
			),
			checkDestination: CachedSessionSourceFile,
			wantOrigin:       ascOrigin,
			wantCookies:      map[string]string{"myacinfo": "kc-rotated", "dqsid": "new-dqsid"},
			wantAfter:        now.Add(5 * time.Minute),
		},
		{
			name:            "file migration to keychain preserves newer file cookies and skips anonymous file",
			source:          CachedSessionSourceFile,
			handleOrigin:    ascOrigin,
			handleUpdatedAt: now.Add(-time.Minute),
			handleInitial:   []*http.Cookie{{Name: "myacinfo", Value: "stale", Path: "/", Expires: exp}},
			handleTouched:   []*http.Cookie{{Name: "dqsid", Value: "local-dqsid", Path: "/", Expires: exp}},
			seedFile: newTestPersistedSessionPtr("", "gen-anon-file", now, ascOrigin,
				pCookie{Name: "myacinfo", Value: "anon", Path: "/", Expires: exp},
			),
			checkDestination: CachedSessionSourceKeychain,
			wantOrigin:       ascOrigin,
			wantCookies:      map[string]string{"myacinfo": "stale", "dqsid": "local-dqsid"},
		},
		{
			name:            "explicit keychain refresh does not merge unvalidated newer file",
			backend:         "keychain",
			source:          CachedSessionSourceKeychain,
			handleOrigin:    ascOrigin,
			handleUpdatedAt: now,
			handleInitial:   []*http.Cookie{{Name: "myacinfo", Value: "valid-kc", Path: "/", Expires: exp}},
			seedFile: newTestPersistedSessionPtr("u@example.com", "gen-file-bad", now.Add(time.Minute), ascOrigin,
				pCookie{Name: "myacinfo", Value: "bad-file", Path: "/", Expires: exp},
			),
			checkDestination: CachedSessionSourceKeychain,
			wantOrigin:       ascOrigin,
			wantCookies:      map[string]string{"myacinfo": "valid-kc"},
		},
		{
			name:            "refused newer CloudKit-only file mirror is not deleted on keychain save",
			source:          CachedSessionSourceKeychain,
			handleOrigin:    ascOrigin,
			handleUpdatedAt: now,
			handleInitial:   []*http.Cookie{{Name: "myacinfo", Value: "valid-asc", Path: "/", Expires: exp}},
			seedFile: newTestPersistedSessionPtr("u@example.com", "gen-cloudkit-only", now.Add(time.Minute), idmsaOrigin,
				pCookie{Name: "myacinfo", Value: "cloudkit-only", Path: "/", Expires: exp},
			),
			checkDestination:   CachedSessionSourceKeychain,
			wantOrigin:         ascOrigin,
			wantCookies:        map[string]string{"myacinfo": "valid-asc"},
			wantFileStillExist: true,
		},
		{
			name:            "three-way merge keeps file-only cookie alongside newer keychain cookies",
			source:          CachedSessionSourceKeychain,
			handleOrigin:    ascOrigin,
			handleUpdatedAt: now.Add(-2 * time.Minute),
			handleInitial:   []*http.Cookie{{Name: "myacinfo", Value: "old", Path: "/", Expires: exp}},
			seedFile: newTestPersistedSessionPtr("u@example.com", "gen-file-t1", now.Add(-time.Minute), ascOrigin,
				pCookie{Name: "myacinfo", Value: "file-mid", Path: "/", Expires: exp},
				pCookie{Name: "itctx", Value: "file-only-cookie", Path: "/", Expires: exp},
			),
			seedKeychain: newTestPersistedSessionPtr("u@example.com", "gen-kc-t2", now, ascOrigin,
				pCookie{Name: "myacinfo", Value: "kc-newest", Path: "/", Expires: exp},
			),
			checkDestination: CachedSessionSourceKeychain,
			wantOrigin:       ascOrigin,
			wantCookies:      map[string]string{"myacinfo": "kc-newest", "itctx": "file-only-cookie"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			withStubbedSessionSharedLockRoot(t, t.TempDir())
			t.Setenv("ASC_BYPASS_KEYCHAIN", "")
			t.Setenv(webSessionBackendEnv, tc.backend)
			t.Setenv(webSessionCacheDirEnv, t.TempDir())

			baseKeyring := keyring.NewArrayKeyring(nil)
			allowSet := true
			origOpen := sessionKeyringOpen
			sessionKeyringOpen = func() (keyring.Keyring, error) {
				if allowSet {
					return baseKeyring, nil
				}
				return failingSetKeyring{Keyring: baseKeyring, setErr: errors.New("SecItemAdd failed (-25308)")}, nil
			}
			t.Cleanup(func() { sessionKeyringOpen = origOpen })

			email := "u@example.com"
			key := webSessionCacheKey(email)
			if tc.seedKeychain != nil {
				if err := writeSessionToKeychain(key, *tc.seedKeychain); err != nil {
					t.Fatalf("writeSessionToKeychain() error: %v", err)
				}
			}
			if tc.seedFile != nil {
				if err := writeSessionToFile(key, *tc.seedFile); err != nil {
					t.Fatalf("writeSessionToFile() error: %v", err)
				}
			}

			authSess := newTestTrackedAuthSession(t, email, "gen-orig", tc.source, tc.handleUpdatedAt, tc.handleOrigin, tc.handleInitial, tc.handleTouched)
			if tc.keychainSetFails {
				allowSet = false
			}
			if err := PersistSession(authSess); err != nil {
				t.Fatalf("PersistSession() error = %v", err)
			}
			if authSess.persistedSource != tc.checkDestination {
				t.Fatalf("persistedSource = %v, want %v", authSess.persistedSource, tc.checkDestination)
			}

			var loaded persistedSession
			var ok bool
			var err error
			if tc.checkDestination == CachedSessionSourceFile {
				loaded, ok, err = readSessionFromFile(key)
			} else {
				loaded, ok, err = readSessionFromKeychain(key)
			}
			if err != nil || !ok {
				t.Fatalf("read destination ok=%t err=%v", ok, err)
			}
			got := cookieMapForOrigin(loaded, tc.wantOrigin)
			for name, wantVal := range tc.wantCookies {
				if got[name] != wantVal {
					t.Fatalf("cookie[%q] = %q, want %q (all=%+v)", name, got[name], wantVal, got)
				}
			}
			if !tc.wantAfter.IsZero() && !loaded.UpdatedAt.After(tc.wantAfter) {
				t.Fatalf("UpdatedAt = %v, want strictly after %v", loaded.UpdatedAt, tc.wantAfter)
			}
			if tc.wantFileStillExist {
				if _, fileOK, fileErr := readSessionFromFile(key); fileErr != nil || !fileOK {
					t.Fatalf("expected unmerged newer file mirror to be kept, got ok=%t err=%v", fileOK, fileErr)
				}
			}
		})
	}
}

func TestDefaultWebSessionFallbackSkipsRejectedGenerationlessFileOnResume(t *testing.T) {
	withStubbedSessionSharedLockRoot(t, t.TempDir())
	t.Setenv("ASC_BYPASS_KEYCHAIN", "")
	t.Setenv(webSessionCacheEnabledEnv, "1")
	t.Setenv(webSessionBackendEnv, "")
	t.Setenv(webSessionCacheDirEnv, t.TempDir())

	baseKeyring := keyring.NewArrayKeyring(nil)
	allowSet := true
	origOpen := sessionKeyringOpen
	sessionKeyringOpen = func() (keyring.Keyring, error) {
		if allowSet {
			return baseKeyring, nil
		}
		return failingSetKeyring{Keyring: baseKeyring, setErr: errors.New("SecItemAdd failed (-25308)")}, nil
	}
	t.Cleanup(func() { sessionKeyringOpen = origOpen })

	email := "rejected@example.com"
	key := webSessionCacheKey(email)
	now := time.Now().UTC()
	exp := now.Add(24 * time.Hour)
	if err := writeSessionToKeychain(key, newTestPersistedSession(email, "gen-kc", now.Add(-time.Minute), "https://appstoreconnect.apple.com/",
		pCookie{Name: "myacinfo", Value: "valid-kc", Path: "/", Expires: exp},
	)); err != nil {
		t.Fatal(err)
	}
	if err := writeSessionToFile(key, newTestPersistedSession(email, "", now, "https://appstoreconnect.apple.com/",
		pCookie{Name: "myacinfo", Value: "expired-import", Path: "/", Expires: exp},
	)); err != nil {
		t.Fatal(err)
	}

	origFetcher := sessionInfoFetcher
	sessionInfoFetcher = func(ctx context.Context, client *http.Client) (*sessionInfo, error) {
		target, _ := url.Parse(olympusSessionURL)
		for _, c := range client.Jar.Cookies(target) {
			if c.Name == "myacinfo" && c.Value == "valid-kc" {
				return &sessionInfo{User: struct {
					EmailAddress string `json:"emailAddress"`
				}{EmailAddress: email}}, nil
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
	if got := cookieMapForOrigin(loaded, "https://appstoreconnect.apple.com/")["myacinfo"]; got != "valid-kc" {
		t.Fatalf("fallback myacinfo = %q, want valid-kc", got)
	}
}

func newTestPersistedSessionPtr(email, generation string, updatedAt time.Time, origin string, cookies ...pCookie) *persistedSession {
	s := newTestPersistedSession(email, generation, updatedAt, origin, cookies...)
	return &s
}
