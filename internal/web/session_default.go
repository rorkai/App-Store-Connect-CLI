package web

import (
	"errors"
	"fmt"
	"net/http/cookiejar"
	"net/url"
	"os"
	"sort"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/auth"
)

// ErrNoCachedSession reports that default Apple ID resolution found no cached
// web session to fall back to.
var ErrNoCachedSession = errors.New("no cached web session is available")

var readDefaultSessionFromFileFn = readSessionFromFile

// AmbiguousCachedSessionError reports that more than one cached web session
// could serve as the default, so the caller has to name one.
type AmbiguousCachedSessionError struct {
	AppleIDs []string
}

// CachedSessionSource identifies the backend that supplied a default account.
// Callers use it only to keep the subsequent session read aligned with the
// discovery result; explicit account lookups retain their configured backend
// precedence.
type CachedSessionSource uint8

const (
	CachedSessionSourceUnknown CachedSessionSource = iota
	CachedSessionSourceFile
	CachedSessionSourceKeychain
)

func (e *AmbiguousCachedSessionError) Error() string {
	return "multiple cached web sessions are available: " + strings.Join(e.AppleIDs, ", ")
}

// DefaultCachedAppleIDWithSource returns the Apple ID of the only cached web
// session plus the backend that supplied it. The source prevents a fallback
// keychain identity from being shadowed by an anonymous legacy file entry
// during the immediately following session lookup.
func DefaultCachedAppleIDWithSource() (string, CachedSessionSource, error) {
	selection := resolveBackendSelection()
	sessions, last, source, err := listSessionsBySelectionWithSource(selection)
	if err != nil {
		return "", CachedSessionSourceUnknown, err
	}
	appleIDs := cachedSessionAppleIDs(sessions)
	switch len(appleIDs) {
	case 0:
		return "", source, ErrNoCachedSession
	case 1:
		// A last-used account whose cookies have expired is not in the list, but
		// another account must not take its place unasked.
		if last != "" && !strings.EqualFold(last, appleIDs[0]) {
			return "", source, &AmbiguousCachedSessionError{AppleIDs: []string{last, appleIDs[0]}}
		}
		return appleIDs[0], source, nil
	default:
		return "", source, &AmbiguousCachedSessionError{AppleIDs: appleIDs}
	}
}

// lastUsedFileAppleID returns the account the file cache used last, if that
// cache still holds its entry. A save to the keychain clears this record.
func lastUsedFileAppleID() string {
	sess, _, _, _ := readLastSessionFromFileIgnoringErrorsWithKey()
	return strings.TrimSpace(sess.UserEmail)
}

func cachedSessionAppleIDs(sessions []persistedSession) []string {
	seen := map[string]struct{}{}
	appleIDs := make([]string, 0, len(sessions))
	for _, sess := range sessions {
		email := strings.TrimSpace(sess.UserEmail)
		if email == "" {
			continue
		}
		normalized := strings.ToLower(email)
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		appleIDs = append(appleIDs, email)
	}
	sort.Slice(appleIDs, func(i, j int) bool {
		return strings.ToLower(appleIDs[i]) < strings.ToLower(appleIDs[j])
	})
	return appleIDs
}

// listSessionsBySelectionWithSource returns the cached sessions, the account
// used last when some sessions may have been left out, and the cache they come
// from.
func listSessionsBySelectionWithSource(selection backendSelection) ([]persistedSession, string, CachedSessionSource, error) {
	switch selection.backend {
	case sessionBackendOff:
		return nil, "", CachedSessionSourceUnknown, nil
	case sessionBackendKeychain:
		sessions, _, err := listSessionsFromKeychain()
		if err != nil {
			if selection.fallbackFile && isKeyringUnavailable(err) {
				fallback, fallbackErr := listSessionsFromFile()
				return fallback, "", CachedSessionSourceFile, fallbackErr
			}
			return nil, "", CachedSessionSourceKeychain, err
		}
		if len(sessions) == 0 && selection.fallbackFile {
			fallback, fallbackErr := listSessionsFromFile()
			return fallback, "", CachedSessionSourceFile, fallbackErr
		}
		return sessions, "", CachedSessionSourceKeychain, nil
	case sessionBackendFile:
		sessions, err := listSessionsFromFile()
		if err != nil {
			if !selection.fallbackKeychain || !errors.Is(err, errUnsafeSessionCacheFile) {
				return nil, "", CachedSessionSourceFile, err
			}
			sessions = nil
		}
		if selection.fallbackKeychain {
			sessions = hydratableSessions(sessions)
		}
		last := lastUsedFileAppleID()
		if usable := len(cachedSessionAppleIDs(sessions)); usable > 0 || !selection.fallbackKeychain {
			// The last save may have gone to the keychain, which has its own record.
			if usable == 1 && last == "" && selection.fallbackKeychain {
				_, last, _ = listSessionsFromKeychain()
			}
			return sessions, last, CachedSessionSourceFile, nil
		}
		fallback, lastInKeychain, err := listSessionsFromKeychain()
		if err != nil {
			// Sessions are saved in the keychain by default, so one that cannot
			// be read may hold the caller's session; report it, not an empty cache.
			// A malformed store holds no resumable session, like a malformed file entry.
			if isKeyringUnavailable(err) || errors.Is(err, errMalformedSessionStore) {
				return nil, "", CachedSessionSourceFile, nil
			}
			return nil, "", CachedSessionSourceKeychain, auth.WrapKeychainAccessError(err, "asc web auth login", "")
		}
		if last == "" {
			last = lastInKeychain
		}
		return hydratableSessions(fallback), last, CachedSessionSourceKeychain, nil
	default:
		return nil, "", CachedSessionSourceUnknown, nil
	}
}

func hydratableSessions(sessions []persistedSession) []persistedSession {
	validationURL, err := url.Parse(olympusSessionURL)
	if err != nil {
		return nil
	}
	usable := make([]persistedSession, 0, len(sessions))
	for _, sess := range sessions {
		jar, err := cookiejar.New(nil)
		if err != nil {
			continue
		}
		hydrateCookieJar(jar, sess)
		if len(jar.Cookies(validationURL)) == 0 {
			continue
		}
		usable = append(usable, sess)
	}
	return usable
}

// listSessionsFromFile reads every well-formed, current-version session entry
// in the file cache. Malformed or stale entries are skipped: they cannot be
// resumed, so they must not block the default resolution either.
func listSessionsFromFile() ([]persistedSession, error) {
	dir, err := webSessionCacheDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var sessions []persistedSession
	var unsafeEntryErr error
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, "session-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		key := strings.TrimSuffix(strings.TrimPrefix(name, "session-"), ".json")
		sess, ok, err := readDefaultSessionFromFileFn(key)
		if err != nil {
			if errors.Is(err, errMalformedSessionFile) {
				continue
			}
			if errors.Is(err, errUnsafeSessionCacheFile) {
				if unsafeEntryErr == nil {
					unsafeEntryErr = fmt.Errorf("read cached web session %q: %w", name, err)
				}
				continue
			}
			return nil, fmt.Errorf("read cached web session %q: %w", name, err)
		}
		if !ok {
			continue
		}
		sessions = append(sessions, sess)
	}
	if len(sessions) == 0 && unsafeEntryErr != nil {
		return nil, unsafeEntryErr
	}
	return sessions, nil
}

func listSessionsFromKeychain() ([]persistedSession, string, error) {
	kr, err := openSessionKeyring()
	if err != nil {
		return nil, "", err
	}
	store, ok, err := readSessionStoreFromKeyring(kr)
	if err != nil || !ok {
		return nil, "", err
	}
	sessions := make([]persistedSession, 0, len(store.Sessions))
	for _, sess := range store.Sessions {
		sessions = append(sessions, sess)
	}
	last, _ := resolvePersistedSessionStoreLastKey(store)
	return sessions, strings.TrimSpace(store.Sessions[last].UserEmail), nil
}
