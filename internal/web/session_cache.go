package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/99designs/keyring"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/keychainprompt"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/testguard"
)

const (
	webSessionCacheEnabledEnv = "ASC_WEB_SESSION_CACHE"
	webSessionCacheDirEnv     = "ASC_WEB_SESSION_CACHE_DIR"
	webSessionBackendEnv      = "ASC_WEB_SESSION_CACHE_BACKEND"

	webSessionCacheVersion  = 1
	webSessionCacheMaxBytes = 16 << 20

	webSessionKeyringService = "asc-web-session"
	webSessionStoreItem      = "asc:web-session:store"
	webSessionKeyPrefix      = "asc:web-session:"
	webSessionLastKeyItem    = "asc:web-session:last"
)

var (
	ErrCachedSessionExpired          = errors.New("cached web session expired")
	ErrCachedSessionValidationFailed = errors.New("cached web session could not be validated")
	ErrCachedSessionUnverified       = errors.New("cached web session could not be verified")
	errMalformedSessionFile          = errors.New("web session cache is malformed")
	errUnsafeSessionCacheFile        = errors.New("web session cache file is unsafe")
	// errMalformedSessionStore identifies malformed aggregate keychain data.
	// It is separate from the file-cache sentinel so an explicit keychain
	// recovery cannot be triggered by an unrelated file-read error.
	errMalformedSessionStore = errors.New("web session store is malformed")
)

type sessionBackend int

const (
	sessionBackendOff sessionBackend = iota
	sessionBackendKeychain
	sessionBackendFile
)

// sessionEntryOrigin records which backend a cached entry was actually read
// from. A conditional delete needs it: the entry whose stamp matched is the
// only one proven stale, and the other backend may hold a newer session.
type sessionEntryOrigin int

const (
	sessionEntryOriginNone sessionEntryOrigin = iota
	sessionEntryOriginKeychain
	sessionEntryOriginFile
)

type backendSelection struct {
	backend          sessionBackend
	fallbackFile     bool
	fallbackKeychain bool
	defaultMode      bool
}

type persistedSession struct {
	Version         int                  `json:"version"`
	UpdatedAt       time.Time            `json:"updated_at"`
	Generation      string               `json:"generation,omitempty"`
	UserEmail       string               `json:"user_email,omitempty"`
	DeveloperTeamID string               `json:"developer_team_id,omitempty"`
	ProviderID      int64                `json:"provider_id,omitempty"`
	Cookies         map[string][]pCookie `json:"cookies"`
}

type persistedSessionStore struct {
	Version  int                         `json:"version"`
	LastKey  string                      `json:"last_key,omitempty"`
	Sessions map[string]persistedSession `json:"sessions,omitempty"`
}

type pCookie struct {
	Name        string    `json:"name"`
	Value       string    `json:"value"`
	Path        string    `json:"path,omitempty"`
	Domain      string    `json:"domain,omitempty"`
	ScopeDomain string    `json:"scope_domain,omitempty"`
	Expires     time.Time `json:"expires,omitempty"`
	MaxAge      int       `json:"max_age,omitempty"`
	Secure      bool      `json:"secure,omitempty"`
	HttpOnly    bool      `json:"http_only,omitempty"`
	SameSite    int       `json:"same_site,omitempty"`
}

type persistedLastSession struct {
	Version int    `json:"version"`
	Key     string `json:"key"`
}

var (
	sessionKeyringOpen = func() (keyring.Keyring, error) {
		return testguard.OpenKeyring(keyring.Config{
			ServiceName:                    webSessionKeyringService,
			KeychainTrustApplication:       true,
			KeychainSynchronizable:         false,
			KeychainAccessibleWhenUnlocked: true,
			AllowedBackends: []keyring.BackendType{
				keyring.KeychainBackend,
				keyring.WinCredBackend,
				keyring.SecretServiceBackend,
				keyring.KWalletBackend,
				keyring.KeyCtlBackend,
			},
		})
	}
	sessionKeychainPromptSuppress = keychainprompt.Suppress
	sessionFileWrite              = writeSessionFileNoFollow
	sessionInfoFetcher            = getSessionInfo

	// sessionCompareDeleteBarrier runs between the stamp comparison and the
	// delete in DeleteSessionIfMatches. Tests set it to schedule a concurrent
	// persist inside that window; it is nil in production.
	sessionCompareDeleteBarrier func()
	sessionGenerationReader     = func(b []byte) (int, error) { return rand.Read(b) }
)

var ErrSessionKeychainBypassed = errors.New("web session keychain backend is disabled by ASC_BYPASS_KEYCHAIN; unset " + webSessionBackendEnv + " or set it to file")

// SessionBackendConflict reports ErrSessionKeychainBypassed when the keychain
// backend is explicitly selected while ASC_BYPASS_KEYCHAIN disables it.
func SessionBackendConflict() error {
	if auth.ShouldBypassKeychain() && resolveBackendSelection().backend == sessionBackendKeychain {
		return ErrSessionKeychainBypassed
	}
	return nil
}

func openSessionKeyring() (keyring.Keyring, error) {
	if auth.ShouldBypassKeychain() {
		return nil, ErrSessionKeychainBypassed
	}
	return sessionKeyringOpen()
}

func webSessionCacheEnabled() bool {
	raw := strings.TrimSpace(os.Getenv(webSessionCacheEnabledEnv))
	if raw == "" {
		return true
	}
	switch strings.ToLower(raw) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

func resolveBackendSelection() backendSelection {
	if !webSessionCacheEnabled() {
		return backendSelection{backend: sessionBackendOff}
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv(webSessionBackendEnv))) {
	case "off", "none", "disabled":
		return backendSelection{backend: sessionBackendOff}
	case "file":
		return backendSelection{backend: sessionBackendFile}
	case "keychain":
		// Explicit keychain mode still reads the file cache, so sessions saved
		// with the file backend keep working.
		return backendSelection{backend: sessionBackendKeychain, fallbackFile: true}
	default:
		// The default reads the file cache first so a session saved there is
		// found; resolveWriteSelection decides where it is saved.
		return backendSelection{backend: sessionBackendFile, fallbackKeychain: !auth.ShouldBypassKeychain()}
	}
}

// resolveWriteSelection returns where a session is saved. The default backend
// saves to the native credential store when one exists, leaving the file cache
// as a place to read sessions from; saving removes the file copy.
func resolveWriteSelection() backendSelection {
	selection := resolveBackendSelection()
	if selection.backend != sessionBackendFile || !selection.fallbackKeychain {
		return selection
	}
	if _, err := openSessionKeyring(); isKeyringUnavailable(err) {
		return backendSelection{backend: sessionBackendFile}
	}
	return backendSelection{backend: sessionBackendKeychain, fallbackFile: true, defaultMode: true}
}

func webSessionCacheDir() (string, error) {
	dir := strings.TrimSpace(os.Getenv(webSessionCacheDirEnv))
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("failed to get home directory: %w", err)
		}
		dir = filepath.Join(home, ".asc", "web")
	}
	if testguard.Hides(dir) {
		return "", fmt.Errorf("%s holds the web sessions of the developer running the tests; set %s or HOME in the test", dir, webSessionCacheDirEnv)
	}
	return dir, nil
}

func webSessionCacheKey(username string) string {
	normalized := strings.ToLower(strings.TrimSpace(username))
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

func webSessionFilePath(key string) (string, error) {
	dir, err := webSessionCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "session-"+key+".json"), nil
}

func webSessionLastFilePath() (string, error) {
	dir, err := webSessionCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "last.json"), nil
}

func sessionCookieURLs() []*url.URL {
	return []*url.URL{
		{Scheme: "https", Host: "appstoreconnect.apple.com", Path: "/"},
		{Scheme: "https", Host: "developer.apple.com", Path: "/"},
		{Scheme: "https", Host: "idmsa.apple.com", Path: "/"},
		{Scheme: "https", Host: "gsa.apple.com", Path: "/"},
	}
}

// sessionCookieProbeURLs includes request paths that can carry cookies which
// are intentionally absent from the root-origin probes above. Keep the root
// origins as the persisted cache keys; the extra endpoint is only a safe
// observation point for path-scoped cookies.
func sessionCookieProbeURLs() []*url.URL {
	urls := sessionCookieURLs()
	endpoint, _ := url.Parse(olympusSessionURL)
	return append(urls, endpoint)
}

func resumeFromPersistedSession(ctx context.Context, sess persistedSession) (*AuthSession, bool, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, false, err
	}
	loaded := hydrateCookieJar(jar, sess)
	if loaded == 0 {
		return cachedProviderMetadata(sess), false, nil
	}
	client := newWebHTTPClient(newSessionCookieTrackingJarWithCached(jar, &sess), http.DefaultTransport)
	if ChecksCloudKitConsoleSession(ctx) {
		return resumeCloudKitConsoleSession(ctx, client, sess)
	}
	info, err := sessionInfoFetcher(ctx, client)
	if err != nil {
		if isSessionInfoAuthExpired(err) {
			// Callers treat expiration as a soft re-auth path, so return the sentinel
			// directly instead of burying it inside transport-specific context.
			return nil, false, ErrCachedSessionExpired
		}
		if ctx.Err() != nil {
			return cachedProviderMetadata(sess), false, nil
		}
		return cachedProviderMetadata(sess), false, fmt.Errorf("%w: %w", ErrCachedSessionUnverified, err)
	}
	if err := validateCachedSessionAccount(sess.UserEmail, info); err != nil {
		return nil, false, err
	}
	cached := sess
	session := &AuthSession{
		Client:           client,
		cachedUpdatedAt:  sess.UpdatedAt,
		cachedGeneration: sess.Generation,
		cachedSession:    &cached,
	}
	applySessionInfo(session, info)
	session.DeveloperTeamID = strings.TrimSpace(sess.DeveloperTeamID)
	return session, true, nil
}

// persistResumedSession saves, best effort, the cookies a resume refreshed. A
// session Apple resumed on another provider is saved only once the caller
// restores the cached provider, so the cache keeps its provider and team.
func persistResumedSession(s *AuthSession) {
	if cached := s.CachedProviderID(); cached == 0 || cached == s.ProviderID {
		_ = PersistSession(s)
	}
}

// CachedProviderID returns the provider the session was saved with, or 0 when
// it was not resumed from the cache.
func (s *AuthSession) CachedProviderID() int64 {
	if s == nil || s.cachedSession == nil {
		return 0
	}
	return s.cachedSession.ProviderID
}

// resumeCloudKitConsoleSession resumes a cached web session that CloudKit
// Console accepts, keeping the provider it was saved with.
func resumeCloudKitConsoleSession(ctx context.Context, client *http.Client, sess persistedSession) (*AuthSession, bool, error) {
	if err := ProbeCloudKitConsoleSession(ctx, client); err != nil {
		if errors.Is(err, ErrCloudKitConsoleSessionRejected) {
			return nil, false, ErrCachedSessionExpired
		}
		if ctx.Err() != nil {
			return cachedProviderMetadata(sess), false, nil
		}
		return cachedProviderMetadata(sess), false, fmt.Errorf("%w: %w", ErrCachedSessionUnverified, err)
	}
	cached := sess
	return &AuthSession{
		Client:           client,
		UserEmail:        strings.TrimSpace(sess.UserEmail),
		ProviderID:       sess.ProviderID,
		DeveloperTeamID:  strings.TrimSpace(sess.DeveloperTeamID),
		cachedUpdatedAt:  sess.UpdatedAt,
		cachedGeneration: sess.Generation,
		cachedSession:    &cached,
	}, true, nil
}

func cachedProviderMetadata(sess persistedSession) *AuthSession {
	appleID := strings.TrimSpace(sess.UserEmail)
	if appleID == "" || sess.ProviderID <= 0 {
		return nil
	}
	return &AuthSession{
		UserEmail:       appleID,
		ProviderID:      sess.ProviderID,
		DeveloperTeamID: strings.TrimSpace(sess.DeveloperTeamID),
	}
}

func validatePersistedSessionReadOnly(ctx context.Context, sess persistedSession, transport http.RoundTripper) (*http.Client, *sessionInfo, bool, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, nil, false, err
	}
	loaded := hydrateCookieJar(jar, sess)
	if loaded == 0 {
		return nil, nil, false, nil
	}
	client := newWebHTTPClient(jar, transport)
	info, err := sessionInfoFetcher(ctx, client)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, nil, false, ctxErr
		}
		if isSessionInfoAuthExpired(err) {
			return nil, nil, false, ErrCachedSessionExpired
		}
		return nil, nil, false, ErrCachedSessionValidationFailed
	}
	return client, info, true, nil
}

func resumeFromPersistedSessionReadOnly(ctx context.Context, sess persistedSession, transport http.RoundTripper) (*AuthSession, bool, error) {
	identity := &AuthSession{UserEmail: strings.TrimSpace(sess.UserEmail)}
	client, info, ok, err := validatePersistedSessionReadOnly(ctx, sess, transport)
	if err != nil || !ok {
		return identity, ok, err
	}
	if err := validateCachedSessionAccount(sess.UserEmail, info); err != nil {
		return identity, false, err
	}
	session := &AuthSession{Client: client, UserEmail: strings.TrimSpace(sess.UserEmail)}
	applySessionInfo(session, info)
	session.DeveloperTeamID = strings.TrimSpace(sess.DeveloperTeamID)
	return session, true, nil
}

func validateCachedSessionAccount(expected string, info *sessionInfo) error {
	if info == nil {
		return nil
	}
	expected = strings.TrimSpace(expected)
	actual := strings.TrimSpace(info.User.EmailAddress)
	if expected != "" && actual != "" && !strings.EqualFold(expected, actual) {
		return fmt.Errorf("%w: Apple session account does not match the cached account", ErrCachedSessionValidationFailed)
	}
	return nil
}

// readSessionWithoutPrompt runs a cache read with keychain prompts off. Deep
// validation is non-interactive, so a keychain item that needs approval reads
// as an error instead of opening a native authorization prompt.
func readSessionWithoutPrompt[T any](read func() (T, bool, error)) (T, bool, error) {
	restore := sessionKeychainPromptSuppress()
	defer restore()
	return read()
}

func loadSessionFromPersistedSession(sess persistedSession) (*AuthSession, bool, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, false, err
	}
	loaded := hydrateCookieJar(jar, sess)
	if loaded == 0 {
		return nil, false, nil
	}
	return &AuthSession{
		Client:           newWebHTTPClient(newSessionCookieTrackingJarWithCached(jar, &sess), http.DefaultTransport),
		UserEmail:        strings.TrimSpace(sess.UserEmail),
		DeveloperTeamID:  strings.TrimSpace(sess.DeveloperTeamID),
		ProviderID:       sess.ProviderID,
		cachedUpdatedAt:  sess.UpdatedAt,
		cachedGeneration: sess.Generation,
		cachedSession:    &sess,
	}, true, nil
}

// PersistSession stores web-session cookies for later reuse.
func PersistSession(session *AuthSession) error {
	if session == nil || session.Brokered || session.Client == nil || session.Client.Jar == nil {
		return nil
	}
	session.persistMu.Lock()
	defer session.persistMu.Unlock()
	username := strings.TrimSpace(session.UserEmail)
	if username == "" {
		return nil
	}

	selection := resolveWriteSelection()
	if selection.backend == sessionBackendOff {
		return nil
	}

	key := webSessionCacheKey(username)
	var (
		serialized persistedSession
		updates    map[trackedCookieKey]trackedCookieUpdate
		tracker    *sessionCookieTrackingJar
		err        error
	)
	if tracked, ok := session.Client.Jar.(*sessionCookieTrackingJar); ok {
		tracker = tracked
		serialized, updates, err = tracker.serializeWithUpdates(username)
	} else {
		serialized, err = serializeCookieJarWithError(session.Client.Jar, username)
	}
	if err != nil {
		return err
	}
	preserveCachedCookieDeadlines(&serialized, session.cachedSession, updates, serialized.UpdatedAt)
	// CookieJar.Cookies omits Domain, so scope-aware patching above may retain
	// the source domain temporarily to match its exact renewal/tombstone scope.
	// Persist only the safe host-narrowed representation and resolve aliases
	// after narrowing, before the cache is made visible to the next load.
	narrowPersistedCookieDomains(&serialized)
	serialized.DeveloperTeamID = strings.TrimSpace(session.DeveloperTeamID)
	serialized.ProviderID = session.ProviderID
	bumpSerializedUpdatedAt := func(target time.Time) {
		if target.IsZero() || serialized.UpdatedAt.After(target) {
			return
		}
		anchorMaxAgeCookiesAt(&serialized, serialized.UpdatedAt)
		serialized.UpdatedAt = target.Add(time.Nanosecond)
	}
	bumpSerializedUpdatedAt(session.cachedUpdatedAt)
	merged := false
	if session.cachedSession != nil && session.cachedGeneration != "" && session.cachedSession.Generation != session.cachedGeneration {
		keepUntouchedPersistedCookies(&serialized, *session.cachedSession, updates)
		merged = true
	}
	freshestUpdatedAt := session.cachedUpdatedAt
	mergeNewer := func(current persistedSession) persistedSession {
		if current.Generation != session.cachedGeneration {
			keepUntouchedPersistedCookies(&serialized, current, updates)
			merged = true
			if current.UpdatedAt.After(freshestUpdatedAt) {
				freshestUpdatedAt = current.UpdatedAt
			}
			bumpSerializedUpdatedAt(current.UpdatedAt)
		}
		return serialized
	}
	tryMergeCrossBackend := func(current persistedSession) bool {
		if !eligibleCrossBackendSession(current, session, freshestUpdatedAt) {
			return false
		}
		if !persistedSessionHasUsableAuth(current) {
			return false
		}
		candidate := clonePersistedSession(serialized)
		keepUntouchedPersistedCookies(&candidate, current, updates)
		if !crossBackendCandidatePreservesUsability(serialized, candidate) {
			return false
		}
		serialized = candidate
		merged = true
		if current.UpdatedAt.After(freshestUpdatedAt) {
			freshestUpdatedAt = current.UpdatedAt
		}
		bumpSerializedUpdatedAt(current.UpdatedAt)
		return true
	}
	var savedSource CachedSessionSource
	err = withSessionEntryLock(key, func() error {
		var (
			mergeKeychain  func(persistedSession) persistedSession
			keepFileMirror bool
		)
		if session.cachedGeneration != "" {
			mergeSource := session.persistedSource
			if mergeSource == CachedSessionSourceUnknown {
				mergeSource = session.cachedSource
			}
			switch mergeSource {
			case CachedSessionSourceFile:
				if current, ok, err := readSessionFromFile(key); err == nil && ok {
					if selection.backend == sessionBackendKeychain {
						if !tryMergeCrossBackend(current) && eligibleCrossBackendSession(current, session, freshestUpdatedAt) && persistedSessionHasUsableAuth(current) {
							keepFileMirror = true
						}
					} else {
						serialized = mergeNewer(current)
					}
				}
				if session.cachedSource == CachedSessionSourceKeychain {
					mergeKeychain = func(current persistedSession) persistedSession {
						_ = tryMergeCrossBackend(current)
						return serialized
					}
				}
			case CachedSessionSourceKeychain:
				fileMerged := false
				if selection.backend == sessionBackendFile || selection.defaultMode {
					if current, ok, err := readSessionFromFile(key); err == nil && ok {
						fileMerged = tryMergeCrossBackend(current)
						if !fileMerged && eligibleCrossBackendSession(current, session, freshestUpdatedAt) && persistedSessionHasUsableAuth(current) {
							keepFileMirror = true
						}
					}
				}
				mergeKeychain = func(current persistedSession) persistedSession {
					if fileMerged {
						if !current.UpdatedAt.After(freshestUpdatedAt) {
							return serialized
						}
						prevFileMerged := clonePersistedSession(serialized)
						serialized = mergeNewer(current)
						keepAdditionalPersistedCookies(&serialized, prevFileMerged, updates)
						return serialized
					}
					return mergeNewer(current)
				}
			}
		}
		var persistErr error
		savedSource, persistErr = persistSessionBySelectionLocked(selection, key, &serialized, mergeKeychain, keepFileMirror)
		return persistErr
	})
	if err != nil {
		return err
	}
	if tracker != nil {
		tracker.markPersisted(updates, &serialized)
	}
	cached := serialized
	session.cachedSession = &cached
	session.cachedUpdatedAt = serialized.UpdatedAt
	if savedSource != CachedSessionSourceUnknown {
		session.persistedSource = savedSource
		if savedSource == CachedSessionSourceFile {
			session.rejectedFileSession = nil
		}
	}
	// After a merge the live jar still holds the older cookies, so later
	// saves must keep merging instead of overwriting the newer entry.
	if !merged {
		session.cachedGeneration = serialized.Generation
	}
	if tracker != nil {
		tracker.mu.Lock()
		tracker.cached = &cached
		tracker.mu.Unlock()
	}
	return nil
}

// LoadCachedSession loads a cached web session cookie jar without validating it
// against the live App Store Connect session endpoint. This is used for
// best-effort relogin attempts that want to preserve Apple trust cookies.
func LoadCachedSession(username string) (*AuthSession, bool, error) {
	return LoadCachedSessionFromSource(username, CachedSessionSourceUnknown)
}

// LoadCachedSessionFromSource loads an account from the backend that supplied
// a default identity. Explicit account lookups should use LoadCachedSession so
// configured backend precedence remains unchanged.
func LoadCachedSessionFromSource(username string, source CachedSessionSource) (*AuthSession, bool, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, false, nil
	}

	selection := resolveBackendSelection()
	if selection.backend == sessionBackendOff {
		return nil, false, nil
	}
	if selected, ok := selectionForCachedSessionSource(source); ok {
		selection = selected
	}

	key := webSessionCacheKey(username)
	sess, origin, ok, err := readSessionBySelection(selection, key)
	if err != nil || !ok {
		return nil, false, err
	}
	loaded, ok, err := loadSessionFromPersistedSession(sess)
	if loaded != nil {
		loaded.cachedSource = cachedSessionSourceForOrigin(origin)
	}
	return loaded, ok, err
}

// ResumeCachedSessionWithoutPersist validates a cached session for one Apple
// ID without prompting or writing/migrating cached state. The session client
// sends through transport.
func ResumeCachedSessionWithoutPersist(ctx context.Context, username string, transport http.RoundTripper) (*AuthSession, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, false, nil
	}

	selection := resolveBackendSelection()
	if selection.backend == sessionBackendOff {
		return nil, false, nil
	}

	sess, ok, err := readSessionWithoutPrompt(func() (persistedSession, bool, error) {
		sess, _, ok, err := readSessionBySelection(selection, webSessionCacheKey(username))
		return sess, ok, err
	})
	if err != nil || !ok {
		return nil, false, err
	}
	if strings.TrimSpace(sess.UserEmail) == "" {
		sess.UserEmail = username
	}
	return resumeFromPersistedSessionReadOnly(ctx, sess, transport)
}

// TryResumeSession attempts to resume a session for a specific Apple ID.
// An unusable session may return provider metadata with ok=false and no client.
func TryResumeSession(ctx context.Context, username string) (*AuthSession, bool, error) {
	return TryResumeSessionFromSource(ctx, username, CachedSessionSourceUnknown)
}

// TryResumeSessionFromSource resumes an account from the backend that supplied
// a default identity. Explicit account lookups should use TryResumeSession so
// configured backend precedence remains unchanged.
func TryResumeSessionFromSource(ctx context.Context, username string, source CachedSessionSource) (*AuthSession, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, false, nil
	}

	configuredSelection := resolveBackendSelection()
	selection := configuredSelection
	if selection.backend == sessionBackendOff {
		return nil, false, nil
	}
	preserveAutoFileFallback := source == CachedSessionSourceFile &&
		configuredSelection.backend == sessionBackendFile && configuredSelection.fallbackKeychain
	if selected, ok := selectionForCachedSessionSource(source); ok && !preserveAutoFileFallback {
		selection = selected
	}

	key := webSessionCacheKey(username)
	sess, origin, ok, err := readSessionBySelection(selection, key)
	if err != nil || !ok {
		return nil, false, err
	}
	resumed, origin, ok, err := resumePersistedSessionWithKeychainFallback(
		ctx,
		sess,
		origin,
		key,
		configuredSelection.fallbackKeychain,
	)
	if resumed != nil {
		resumed.cachedSource = cachedSessionSourceForOrigin(origin)
	}
	if err != nil || !ok || resumed == nil {
		return resumed, ok, err
	}
	persistResumedSession(resumed)
	return resumed, true, nil
}

func resumePersistedSessionWithKeychainFallback(
	ctx context.Context,
	sess persistedSession,
	origin sessionEntryOrigin,
	key string,
	allowKeychainFallback bool,
) (*AuthSession, sessionEntryOrigin, bool, error) {
	resumed, ok, err := resumeFromPersistedSession(ctx, sess)
	if origin != sessionEntryOriginFile || !allowKeychainFallback || strings.TrimSpace(key) == "" || !errors.Is(err, ErrCachedSessionExpired) {
		return resumed, origin, ok, err
	}

	// Automatic discovery can select a locally hydratable file session whose
	// cookie has since been rejected by Apple. Retry the same account from the
	// keychain mirror before making the caller reauthenticate. The account key
	// stays fixed, so this cannot silently switch to another cached identity.
	fallback, fallbackOK, fallbackErr := readSessionFromKeychain(key)
	if fallbackErr != nil || !fallbackOK {
		return resumed, origin, ok, err
	}
	fallbackResumed, fallbackResumedOK, fallbackResumeErr := resumeFromPersistedSession(ctx, fallback)
	if fallbackResumeErr != nil || !fallbackResumedOK || fallbackResumed == nil {
		return resumed, origin, ok, err
	}
	rejectedCopy := sess
	fallbackResumed.rejectedFileSession = &rejectedCopy
	return fallbackResumed, sessionEntryOriginKeychain, true, nil
}

func matchesRejectedFileSession(current persistedSession, rejected *persistedSession) bool {
	if rejected == nil {
		return false
	}
	if rejected.Generation != "" || current.Generation != "" {
		return rejected.Generation != "" && current.Generation == rejected.Generation
	}
	return !rejected.UpdatedAt.IsZero() && current.UpdatedAt.Equal(rejected.UpdatedAt)
}

func persistedSessionHasCloudKitCookie(sess persistedSession) bool {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return false
	}
	hydrateCookieJar(jar, sess)
	apiURL, err := url.Parse(cloudKitConsoleAPIBase)
	if err != nil {
		return false
	}
	return len(CloudKitConsoleJar(jar).Cookies(apiURL)) > 0
}

func anchorMaxAgeCookiesAt(sess *persistedSession, anchor time.Time) {
	if sess == nil || anchor.IsZero() {
		return
	}
	for origin, list := range sess.Cookies {
		for i := range list {
			if list[i].MaxAge > 0 {
				list[i].Expires = anchor.Add(time.Duration(list[i].MaxAge) * time.Second)
				list[i].MaxAge = 0
			}
		}
		sess.Cookies[origin] = list
	}
}

func keepAdditionalPersistedCookies(dst *persistedSession, extra persistedSession, updates map[trackedCookieKey]trackedCookieUpdate) {
	if dst == nil || len(extra.Cookies) == 0 {
		return
	}
	if dst.Cookies == nil {
		dst.Cookies = make(map[string][]pCookie, len(extra.Cookies))
	}
	type cookieScopeKey struct {
		origin string
		name   string
		domain string
		path   string
	}
	scopeOf := func(tk trackedCookieKey) cookieScopeKey {
		return cookieScopeKey{origin: tk.origin, name: tk.name, domain: tk.domain, path: tk.path}
	}
	existing := make(map[cookieScopeKey]struct{})
	for origin, list := range dst.Cookies {
		for _, c := range list {
			existing[scopeOf(trackedCookieKeyForCookie(origin, c))] = struct{}{}
		}
	}
	touchedScopes := make(map[cookieScopeKey]struct{}, len(updates))
	for tk := range updates {
		touchedScopes[scopeOf(tk)] = struct{}{}
	}
	for origin, list := range extra.Cookies {
		for _, c := range list {
			scope := scopeOf(trackedCookieKeyForCookie(origin, c))
			if _, ok := existing[scope]; ok {
				continue
			}
			if _, touched := touchedScopes[scope]; touched {
				continue
			}
			dst.Cookies[origin] = append(dst.Cookies[origin], c)
			existing[scope] = struct{}{}
		}
	}
}

func clonePersistedSession(sess persistedSession) persistedSession {
	cloned := sess
	if sess.Cookies != nil {
		cloned.Cookies = make(map[string][]pCookie, len(sess.Cookies))
		for origin, list := range sess.Cookies {
			cp := make([]pCookie, len(list))
			copy(cp, list)
			cloned.Cookies[origin] = cp
		}
	}
	return cloned
}

func eligibleCrossBackendSession(current persistedSession, session *AuthSession, freshestUpdatedAt time.Time) bool {
	if session == nil || current.Generation == session.cachedGeneration {
		return false
	}
	currentEmail := strings.TrimSpace(current.UserEmail)
	if currentEmail == "" || !strings.EqualFold(currentEmail, strings.TrimSpace(session.UserEmail)) {
		return false
	}
	if matchesRejectedFileSession(current, session.rejectedFileSession) {
		return false
	}
	if !freshestUpdatedAt.IsZero() && !current.UpdatedAt.After(freshestUpdatedAt) {
		return false
	}
	return true
}

func persistedSessionHasOlympusCookie(sess persistedSession, name string) bool {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return false
	}
	hydrateCookieJar(jar, sess)
	targetURL, err := url.Parse(olympusSessionURL)
	if err != nil {
		return false
	}
	for _, cookie := range jar.Cookies(targetURL) {
		if cookie.Name == name {
			return true
		}
	}
	return false
}

func persistedSessionHasUsableAuth(sess persistedSession) bool {
	return len(hydratableSessions([]persistedSession{sess})) > 0 || persistedSessionHasCloudKitCookie(sess)
}

func crossBackendCandidatePreservesUsability(base, candidate persistedSession) bool {
	wantOlympus := len(hydratableSessions([]persistedSession{base})) > 0
	wantCloudKit := persistedSessionHasCloudKitCookie(base)
	if !wantOlympus && !wantCloudKit {
		return persistedSessionHasUsableAuth(candidate)
	}
	if wantOlympus && len(hydratableSessions([]persistedSession{candidate})) == 0 {
		return false
	}
	if persistedSessionHasOlympusCookie(base, "myacinfo") && !persistedSessionHasOlympusCookie(candidate, "myacinfo") {
		return false
	}
	if wantCloudKit && !persistedSessionHasCloudKitCookie(candidate) {
		return false
	}
	return true
}

// LoadLastCachedSession loads the last cached web session cookie jar without
// validating it against the live App Store Connect session endpoint.
func LoadLastCachedSession() (*AuthSession, bool, error) {
	selection := resolveBackendSelection()
	if selection.backend == sessionBackendOff {
		return nil, false, nil
	}

	sess, _, _, ok, err := readLastSessionBySelection(selection)
	if err != nil || !ok {
		return nil, false, err
	}
	return loadSessionFromPersistedSession(sess)
}

// ResumeLastCachedSessionWithoutPersist validates the last cached session
// without prompting or writing/migrating cached state. The session client
// sends through transport.
func ResumeLastCachedSessionWithoutPersist(ctx context.Context, transport http.RoundTripper) (*AuthSession, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	selection := resolveBackendSelection()
	if selection.backend == sessionBackendOff {
		return nil, false, nil
	}

	sess, ok, err := readSessionWithoutPrompt(func() (persistedSession, bool, error) {
		sess, _, _, ok, err := readLastSessionBySelection(selection)
		return sess, ok, err
	})
	if err != nil || !ok {
		return nil, false, err
	}
	return resumeFromPersistedSessionReadOnly(ctx, sess, transport)
}

// TryResumeLastSession attempts to resume the last successful web session.
func TryResumeLastSession(ctx context.Context) (*AuthSession, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	selection := resolveBackendSelection()
	if selection.backend == sessionBackendOff {
		return nil, false, nil
	}

	sess, origin, key, ok, err := readLastSessionBySelection(selection)
	if err != nil || !ok {
		return nil, false, err
	}
	resumed, origin, ok, err := resumePersistedSessionWithKeychainFallback(
		ctx,
		sess,
		origin,
		key,
		selection.fallbackKeychain,
	)
	if resumed != nil {
		resumed.cachedSource = cachedSessionSourceForOrigin(origin)
	}
	if err != nil || !ok || resumed == nil {
		return nil, ok, err
	}
	persistResumedSession(resumed)
	return resumed, true, nil
}
