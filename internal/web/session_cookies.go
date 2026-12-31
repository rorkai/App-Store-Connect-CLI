package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

type trackedCookieKey struct {
	origin string
	name   string
	value  string
	path   string
	domain string
}

type trackedCookieUpdate struct {
	cookie                 pCookie
	deleted                bool
	sessionOnlyReplacement bool
}

// sessionCookieTrackingJar records cookie deadlines supplied by responses
// after a cached jar has been hydrated. net/http/cookiejar intentionally omits
// expiry metadata from Cookies, so persistence otherwise cannot distinguish an
// untouched cached cookie from a same-value renewal.
type sessionCookieTrackingJar struct {
	http.CookieJar
	mu      sync.Mutex
	updates map[trackedCookieKey]trackedCookieUpdate
	cached  *persistedSession
}

func newSessionCookieTrackingJar(jar http.CookieJar) *sessionCookieTrackingJar {
	return newSessionCookieTrackingJarWithCached(jar, nil)
}

func newSessionCookieTrackingJarWithCached(jar http.CookieJar, cached *persistedSession) *sessionCookieTrackingJar {
	return &sessionCookieTrackingJar{
		CookieJar: jar,
		updates:   make(map[trackedCookieKey]trackedCookieUpdate),
		cached:    cached,
	}
}

func (j *sessionCookieTrackingJar) Cookies(u *url.URL) []*http.Cookie {
	if j == nil || j.CookieJar == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	cookies := j.CookieJar.Cookies(u)
	for i, cookie := range cookies {
		cookies[i] = appleCookieForRequest(cookie)
	}
	return cookies
}

func (j *sessionCookieTrackingJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	if j == nil || j.CookieJar == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()

	now := time.Now().UTC()
	for _, supplied := range cookies {
		j.expireHostOnlyAliases(u, supplied)
	}
	j.CookieJar.SetCookies(u, cookies)
	for _, supplied := range cookies {
		if supplied == nil || supplied.Name == "" {
			continue
		}
		updated := pCookie{
			Name:     supplied.Name,
			Value:    supplied.Value,
			Path:     effectiveCookiePath(u, supplied),
			Domain:   supplied.Domain,
			Expires:  supplied.Expires,
			MaxAge:   supplied.MaxAge,
			Secure:   supplied.Secure,
			HttpOnly: supplied.HttpOnly,
			SameSite: int(supplied.SameSite),
		}
		deleting := isCookieDeletion(updated, now)
		for _, origin := range sessionCookieUpdateOrigins(u, supplied, deleting) {
			deadline, usable := normalizePersistedCookieDeadline(updated, now)
			if deleting {
				j.recordUpdate(trackedCookieKeyForCookie(origin, deadline), deadline, true)
				continue
			}
			if !usable || isExpiredCookie(deadline, now) {
				continue
			}
			j.recordUpdate(trackedCookieKeyForCookie(origin, deadline), deadline, false)
		}
	}
}

// expireHostOnlyAliases removes the host-only copies the cache hydrated for a
// Domain cookie. The jar keys cookies by domain, so a re-issued Domain cookie
// would otherwise sit beside the hydrated copy, which is sent first. The
// persisted format cannot keep both, so nothing restorable is lost. Genuine
// host-only cookies are left alone, including on a Domain tombstone.
func (j *sessionCookieTrackingJar) expireHostOnlyAliases(source *url.URL, supplied *http.Cookie) {
	if source == nil || supplied == nil || supplied.Name == "" {
		return
	}
	domain := normalizedCookieDomain(supplied.Domain)
	if domain == "" || !cookieDomainMatchesHost(domain, source.Hostname()) {
		return
	}
	path := effectiveCookiePath(source, supplied)
	for _, origin := range sessionCookieURLs() {
		if cookieDomainMatchesHost(domain, origin.Hostname()) && j.cachedNarrowedAlias(origin, supplied.Name, path, domain) {
			j.CookieJar.SetCookies(origin, []*http.Cookie{{Name: supplied.Name, Path: path, MaxAge: -1}})
		}
	}
}

func (j *sessionCookieTrackingJar) cachedNarrowedAlias(origin *url.URL, name, path, domain string) bool {
	if j.cached == nil {
		return false
	}
	for cachedOrigin, list := range j.cached.Cookies {
		base, err := url.Parse(cachedOrigin)
		if err != nil || base == nil || !strings.EqualFold(base.Host, origin.Host) {
			continue
		}
		for _, candidate := range list {
			scope := persistedCookieScopeDomain(nil, candidate)
			if candidate.Name == name && persistedCookiePath(candidate.Path) == persistedCookiePath(path) &&
				scope != "" && strings.EqualFold(scope, domain) {
				return true
			}
		}
	}
	return false
}

func sessionCookieUpdateOrigins(source *url.URL, supplied *http.Cookie, deleting bool) []string {
	if source == nil || supplied == nil || supplied.Name == "" {
		return nil
	}
	probe, err := cookiejar.New(nil)
	if err != nil {
		return nil
	}
	// Use a fresh jar for each response cookie. This applies the actual
	// source URL's host and path defaults and avoids attributing a path- or
	// host-only cookie to unrelated cached origins. A deletion Set-Cookie is
	// not returned by Cookies, so probe its scope with a temporary live value.
	probeCookie := *supplied
	probeValue := supplied.Value
	if deleting {
		probeValue = "__asc_cookie_deletion_probe__"
		probeCookie.Value = probeValue
		probeCookie.Expires = time.Time{}
		probeCookie.MaxAge = 0
	}
	probe.SetCookies(source, []*http.Cookie{&probeCookie})
	origins := make([]string, 0, len(sessionCookieProbeURLs()))
	for _, origin := range sessionCookieProbeURLs() {
		if cookieListContains(probe.Cookies(origin), supplied.Name, probeValue) {
			origins = append(origins, origin.String())
		}
	}
	return origins
}

func cookieListContains(cookies []*http.Cookie, name, value string) bool {
	for _, cookie := range cookies {
		if cookie != nil && cookie.Name == name && cookie.Value == value {
			return true
		}
	}
	return false
}

func (j *sessionCookieTrackingJar) recordUpdate(key trackedCookieKey, cookie pCookie, deleted bool) {
	if j.updates == nil {
		j.updates = make(map[trackedCookieKey]trackedCookieUpdate)
	}
	update := trackedCookieUpdate{cookie: cookie, deleted: deleted}
	if isSessionOnlyCookie(cookie) && cachedCookieHasActiveScope(j.cached, key.origin, cookie, time.Now().UTC()) {
		update.sessionOnlyReplacement = true
	}
	j.updates[key] = update
}

func trackedCookieKeyForCookie(origin string, cookie pCookie) trackedCookieKey {
	key := trackedCookieKey{origin: origin, name: cookie.Name, value: cookie.Value}
	if persistedCookiePath(cookie.Path) != "/" {
		key.path = persistedCookiePath(cookie.Path)
	}
	if parsed, err := url.Parse(origin); err == nil && parsed != nil {
		domain := normalizedCookieDomain(cookie.Domain)
		// Keep an explicit host Domain distinct from a host-only cookie. Both
		// are sent to this origin, but RFC 6265 gives them different storage
		// scopes and a parent-domain tombstone must not delete either one.
		if domain != "" {
			key.domain = domain
		}
	}
	return key
}

func sameTrackedCookieUpdate(a, b trackedCookieUpdate) bool {
	return a.cookie.Name == b.cookie.Name &&
		a.cookie.Value == b.cookie.Value &&
		a.deleted == b.deleted &&
		persistedCookiePath(a.cookie.Path) == persistedCookiePath(b.cookie.Path) &&
		normalizedCookieDomain(a.cookie.Domain) == normalizedCookieDomain(b.cookie.Domain) &&
		a.cookie.Expires.Equal(b.cookie.Expires) &&
		a.cookie.MaxAge == b.cookie.MaxAge &&
		a.cookie.Secure == b.cookie.Secure &&
		a.cookie.HttpOnly == b.cookie.HttpOnly &&
		a.cookie.SameSite == b.cookie.SameSite &&
		a.sessionOnlyReplacement == b.sessionOnlyReplacement
}

func findUniqueTrackedCookieUpdate(
	updates map[trackedCookieKey]trackedCookieUpdate,
	origin string,
	cookie pCookie,
	matches func(origin string, updateCookie, target pCookie) bool,
) (trackedCookieUpdate, bool) {
	var (
		matched trackedCookieUpdate
		found   bool
	)
	for key, update := range updates {
		if key.name != cookie.Name || key.value != cookie.Value {
			continue
		}
		if key.origin != origin && (key.origin != olympusSessionURL || !isAppStoreConnectRootOrigin(origin)) {
			continue
		}
		if !matches(origin, update.cookie, cookie) {
			continue
		}
		if found && !sameTrackedCookieUpdate(matched, update) {
			return trackedCookieUpdate{}, false
		}
		matched = update
		found = true
	}
	return matched, found
}

// trackedCookieUpdateForPersistedCookie also considers a path-scoped update
// observed at the Olympus endpoint. The persisted cache keeps the app root as
// its origin key, while the response was observed at a deeper request path.
func trackedCookieUpdateForPersistedCookie(updates map[trackedCookieKey]trackedCookieUpdate, origin string, cookie pCookie) (trackedCookieUpdate, bool) {
	return findUniqueTrackedCookieUpdate(updates, origin, cookie, cookieScopesMatchForOrigin)
}

// trackedCookieUpdateForObservedCookie matches a cookie read back through
// CookieJar.Cookies, which never reports Domain. An exact scope match wins;
// otherwise a unique update whose Domain covers the origin applies, so Apple's
// Domain-scoped cookies keep their deadlines. Conflicting candidates, including
// a host-only and a Domain update for the same value, still fail closed.
func trackedCookieUpdateForObservedCookie(updates map[trackedCookieKey]trackedCookieUpdate, origin string, cookie pCookie) (trackedCookieUpdate, bool) {
	if update, ok := trackedCookieUpdateForPersistedCookie(updates, origin, cookie); ok {
		return update, true
	}
	if normalizedCookieDomain(cookie.Domain) != "" || normalizedCookieDomain(cookie.ScopeDomain) != "" {
		return trackedCookieUpdate{}, false
	}
	return findUniqueTrackedCookieUpdate(updates, origin, cookie, observedCookieScopeMatchesForOrigin)
}

func trackedCookieUpdatesForOrigin(updates map[trackedCookieKey]trackedCookieUpdate, origin, name, value string) []trackedCookieUpdate {
	matched := make([]trackedCookieUpdate, 0, len(updates))
	for key, update := range updates {
		if key.origin == origin && key.name == name && key.value == value {
			matched = append(matched, update)
		}
	}
	return matched
}

// trackedCookieScopeUpdatedForOrigin reports any response update for a cookie
// scope, regardless of value. A root-origin probe can still expose the old
// value after a deeper cookie was deleted or rotated; that observation must
// not resurrect the cached cookie from the deeper scope.
func trackedCookieScopeUpdatedForOrigin(updates map[trackedCookieKey]trackedCookieUpdate, origin string, cookie pCookie) bool {
	for key, update := range updates {
		if key.name != cookie.Name {
			continue
		}
		if key.origin != origin && (key.origin != olympusSessionURL || !isAppStoreConnectRootOrigin(origin)) {
			continue
		}
		if cookieScopesMatchForOrigin(origin, update.cookie, cookie) {
			return true
		}
	}
	return false
}

func isSessionOnlyCookie(c pCookie) bool {
	return c.MaxAge == 0 && c.Expires.IsZero()
}

func isCookieDeletion(c pCookie, now time.Time) bool {
	if c.MaxAge != 0 {
		return c.MaxAge < 0
	}
	return !c.Expires.IsZero() && !c.Expires.After(now)
}

// markPersisted clears only the update snapshot that was actually written.
// A response racing with the backend write remains in updates for the next
// persistence attempt instead of being lost.
func (j *sessionCookieTrackingJar) markPersisted(updates map[trackedCookieKey]trackedCookieUpdate, persisted *persistedSession) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for key, applied := range updates {
		current, ok := j.updates[key]
		if ok && sameTrackedCookieUpdate(current, applied) &&
			(!isSessionOnlyCookie(current.cookie) || persistedSessionContainsCookieScope(persisted, key.origin, current.cookie)) {
			delete(j.updates, key)
		}
	}
}

func persistedSessionContainsCookieScope(persisted *persistedSession, origin string, cookie pCookie) bool {
	if persisted == nil {
		return false
	}
	base, err := url.Parse(origin)
	if err != nil || base == nil {
		return false
	}
	cookie = narrowCookieDomainForOrigin(base, cookie)
	for cachedOrigin, list := range persisted.Cookies {
		cachedBase, err := url.Parse(cachedOrigin)
		if err != nil || cachedBase == nil ||
			!strings.EqualFold(cachedBase.Scheme, base.Scheme) ||
			!strings.EqualFold(cachedBase.Host, base.Host) {
			continue
		}
		for _, candidate := range list {
			if candidate.Name == cookie.Name && candidate.Value == cookie.Value &&
				cookieScopesMatchForOrigin(origin, candidate, cookie) {
				return true
			}
		}
	}
	return false
}

func (j *sessionCookieTrackingJar) serializeWithUpdates(userEmail string) (persistedSession, map[trackedCookieKey]trackedCookieUpdate, error) {
	if j == nil || j.CookieJar == nil {
		return persistedSession{}, nil, errors.New("web session cookie jar is unavailable")
	}
	j.mu.Lock()
	defer j.mu.Unlock()

	serialized, err := serializeCookieJarWithError(j.CookieJar, userEmail)
	if err != nil {
		return persistedSession{}, nil, err
	}
	updates := make(map[trackedCookieKey]trackedCookieUpdate, len(j.updates))
	for key, update := range j.updates {
		updates[key] = update
	}
	preserveTrackedCookieScopes(&serialized, j.CookieJar, j.cached, updates)
	return serialized, updates, nil
}

// preserveTrackedCookieScopes adds cookies visible only at a known request
// path to the root-origin cache record. It never invents scope metadata: a
// path cookie must come from a tracked Set-Cookie response or an existing
// persisted record, otherwise it is dropped rather than broadened.
func preserveTrackedCookieScopes(serialized *persistedSession, jar http.CookieJar, cached *persistedSession, updates map[trackedCookieKey]trackedCookieUpdate) {
	if serialized == nil || jar == nil {
		return
	}
	rootOrigin := sessionCookieURLs()[0].String()
	rootURL := sessionCookieURLs()[0]
	rootCookies := serialized.Cookies[rootOrigin]
	rootCookies = patchTrackedCookieScopes(rootOrigin, rootURL, rootCookies, cached, updates)
	serialized.Cookies[rootOrigin] = rootCookies
	for _, origin := range sessionCookieURLs()[1:] {
		if cookies := serialized.Cookies[origin.String()]; len(cookies) > 0 {
			serialized.Cookies[origin.String()] = patchTrackedCookieScopes(origin.String(), origin, cookies, cached, updates)
		}
	}
	now := time.Now().UTC()
	addCookie := func(cookie pCookie) {
		if isExpiredCookie(cookie, now) {
			return
		}
		if !cookieDomainStorableForOrigin(rootURL, cookie) {
			return
		}
		// A root-origin entry with the same name and value but unknown scope
		// is ambiguous with this path-scoped cookie. Fail closed instead of
		// persisting a duplicate that could be hydrated too broadly.
		if persistedCookieListHasUnknownIdentity(rootCookies, cookie) {
			return
		}
		rootCookies = append(rootCookies, cookie)
	}

	for _, probe := range sessionCookieProbeURLs()[len(sessionCookieURLs()):] {
		observedCookies := jar.Cookies(probe)
		for _, observed := range observedCookies {
			if observed == nil || observed.Name == "" {
				continue
			}
			trackedUpdates := trackedCookieUpdatesForOrigin(updates, probe.String(), observed.Name, observed.Value)
			cachedCookies := cachedCookieScopesForProbe(cached, probe, observed.Name, observed.Value)
			for _, update := range trackedUpdates {
				if persistedCookiePath(update.cookie.Path) == "/" {
					continue
				}
				if update.deleted {
					continue
				}
				if isSessionOnlyCookie(update.cookie) && (update.sessionOnlyReplacement || cachedCookieHasActiveScope(cached, probe.String(), update.cookie, now)) {
					continue
				}
				addCookie(update.cookie)
			}
			for _, cachedCookie := range cachedCookies {
				if persistedCookiePath(cachedCookie.Path) == "/" {
					continue
				}
				updated := trackedCookieScopeUpdatedForOrigin(updates, probe.String(), cachedCookie)
				for _, update := range trackedUpdates {
					if cookieScopesMatchForOrigin(probe.String(), update.cookie, cachedCookie) {
						updated = true
						break
					}
				}
				if !updated {
					addCookie(cachedCookie)
				}
			}
			if len(trackedUpdates) > 0 || len(cachedCookies) > 0 {
				continue
			}
			// An untracked cookie with duplicate visibility has no trustworthy
			// path/domain metadata and must not be persisted.
			if observedCookieNameCount(observedCookies, observed.Name) > 1 {
				continue
			}
		}
	}
	if rootCookies = dropAmbiguousPersistedCookies(rootCookies); len(rootCookies) > 0 {
		serialized.Cookies[rootOrigin] = rootCookies
	} else {
		delete(serialized.Cookies, rootOrigin)
	}
}

func observedCookieNameCount(cookies []*http.Cookie, name string) int {
	count := 0
	for _, cookie := range cookies {
		if cookie != nil && cookie.Name == name {
			count++
		}
	}
	return count
}

func patchTrackedCookieScopes(origin string, probe *url.URL, cookies []pCookie, cached *persistedSession, updates map[trackedCookieKey]trackedCookieUpdate) []pCookie {
	patched := make([]pCookie, 0, len(cookies))
	now := time.Now().UTC()
	for _, cookie := range cookies {
		if update, ok := trackedCookieUpdateForObservedCookie(updates, origin, cookie); ok {
			if isSessionOnlyCookie(update.cookie) && (update.sessionOnlyReplacement || cachedCookieHasActiveScope(cached, origin, update.cookie, now)) {
				continue
			}
			cookie = update.cookie
		} else if scope, ok := cachedCookieForProbe(cached, probe, cookie.Name, cookie.Value); ok {
			cookie = scope
		}
		if !isExpiredCookie(cookie, now) && cookieDomainStorableForOrigin(probe, cookie) {
			patched = append(patched, cookie)
		}
	}
	return patched
}

func cookieScopesMatchForOrigin(origin string, a, b pCookie) bool {
	if persistedCookiePath(a.Path) != persistedCookiePath(b.Path) {
		return false
	}
	base, err := url.Parse(origin)
	if err != nil || base == nil {
		return persistedCookieScopeDomain(nil, a) == persistedCookieScopeDomain(nil, b)
	}
	return persistedCookieScopeDomain(base, a) == persistedCookieScopeDomain(base, b)
}

// observedCookieScopeMatchesForOrigin compares a cookie whose scope is known
// (a tracked Set-Cookie) with one read back through
// CookieJar.Cookies. The jar never reports Domain, so an observation without
// any domain information also matches a known Domain cookie that covers the
// origin. Apple scopes its sign-in cookies (the DES trust cookie, aasp,
// myacinfo) with a Domain attribute; requiring an exact domain match here
// silently dropped their deadlines, and the cache then replayed cookies Apple
// had already expired (#2806).
func observedCookieScopeMatchesForOrigin(origin string, known, observed pCookie) bool {
	if cookieScopesMatchForOrigin(origin, known, observed) {
		return true
	}
	if normalizedCookieDomain(observed.Domain) != "" || normalizedCookieDomain(observed.ScopeDomain) != "" {
		return false
	}
	if persistedCookiePath(known.Path) != persistedCookiePath(observed.Path) {
		return false
	}
	base, err := url.Parse(origin)
	if err != nil || base == nil {
		return false
	}
	domain := persistedCookieScopeDomain(base, known)
	return domain != "" && cookieDomainMatchesHost(domain, base.Hostname())
}

func persistedCookieScopeDomain(origin *url.URL, cookie pCookie) string {
	domain := normalizedCookieDomain(cookie.Domain)
	if domain != "" {
		return domain
	}
	scopeDomain := normalizedCookieDomain(cookie.ScopeDomain)
	if scopeDomain == "" || origin == nil {
		return scopeDomain
	}
	if cookieDomainMatchesHost(scopeDomain, origin.Hostname()) {
		return scopeDomain
	}
	return ""
}

func cachedCookieHasActiveScope(cached *persistedSession, origin string, cookie pCookie, now time.Time) bool {
	if cached == nil {
		return false
	}
	base, err := url.Parse(origin)
	if err != nil || base == nil {
		return false
	}
	for cachedOrigin, list := range cached.Cookies {
		cachedBase, err := url.Parse(cachedOrigin)
		if err != nil || cachedBase == nil ||
			!strings.EqualFold(cachedBase.Scheme, base.Scheme) ||
			!strings.EqualFold(cachedBase.Host, base.Host) {
			continue
		}
		for _, candidate := range list {
			candidate, usable := normalizePersistedCookieDeadline(candidate, cached.UpdatedAt)
			if !usable || isExpiredCookie(candidate, now) || isSessionOnlyCookie(candidate) ||
				candidate.Name != cookie.Name ||
				!cookieScopesMatchForOrigin(origin, candidate, cookie) {
				continue
			}
			return true
		}
	}
	return false
}

func cachedCookieForProbe(cached *persistedSession, probe *url.URL, name, value string) (pCookie, bool) {
	matches := cachedCookieScopesForProbe(cached, probe, name, value)
	if len(matches) != 1 {
		return pCookie{}, false
	}
	return matches[0], true
}

func cachedCookieScopesForProbe(cached *persistedSession, probe *url.URL, name, value string) []pCookie {
	if cached == nil || probe == nil {
		return nil
	}
	matches := make([]pCookie, 0)
	ambiguous := make([]bool, 0)
	for origin, list := range cached.Cookies {
		base, err := url.Parse(origin)
		if err != nil || base == nil || !strings.EqualFold(base.Scheme, probe.Scheme) || !strings.EqualFold(base.Host, probe.Host) {
			continue
		}
		for _, candidate := range list {
			if candidate.Name != name || candidate.Value != value ||
				!persistedCookiePathMatches(candidate.Path, probe.Path) ||
				!cookieDomainMatchesHost(cookieDomainForOrigin(base, candidate.Domain), probe.Hostname()) {
				continue
			}
			candidate, usable := normalizePersistedCookieDeadline(candidate, cached.UpdatedAt)
			if !usable || isExpiredCookie(candidate, time.Now().UTC()) {
				continue
			}
			duplicate := false
			for index := range matches {
				if !samePersistedCookieStorageScope(base, matches[index], candidate) {
					continue
				}
				duplicate = true
				if !cookieScopesMatchForOrigin(probe.String(), matches[index], candidate) ||
					!matches[index].Expires.Equal(candidate.Expires) || matches[index].MaxAge != candidate.MaxAge {
					ambiguous[index] = true
				}
				break
			}
			if !duplicate {
				matches = append(matches, candidate)
				ambiguous = append(ambiguous, false)
			}
		}
	}
	filtered := matches[:0]
	for index, candidate := range matches {
		if !ambiguous[index] {
			filtered = append(filtered, candidate)
		}
	}
	return filtered
}

func samePersistedCookieScope(a, b pCookie) bool {
	return a.Name == b.Name && a.Value == b.Value &&
		persistedCookiePath(a.Path) == persistedCookiePath(b.Path) &&
		normalizedCookieDomain(a.Domain) == normalizedCookieDomain(b.Domain) &&
		a.Secure == b.Secure && a.HttpOnly == b.HttpOnly && a.SameSite == b.SameSite
}

func samePersistedCookieStorageScope(origin *url.URL, a, b pCookie) bool {
	if origin != nil {
		a = narrowCookieDomainForOrigin(origin, a)
		b = narrowCookieDomainForOrigin(origin, b)
	}
	return samePersistedCookieScope(a, b)
}

func persistedCookieListHasUnknownIdentity(cookies []pCookie, cookie pCookie) bool {
	for _, existing := range cookies {
		if existing.Name == cookie.Name && existing.Value == cookie.Value &&
			strings.TrimSpace(existing.Path) == "" && strings.TrimSpace(existing.Domain) == "" {
			return true
		}
	}
	return false
}

func isExpiredCookie(c pCookie, now time.Time) bool {
	if c.MaxAge < 0 {
		return true
	}
	if c.MaxAge > 0 {
		return false
	}
	return !c.Expires.IsZero() && !c.Expires.After(now)
}

func normalizePersistedCookieDeadline(c pCookie, observedAt time.Time) (pCookie, bool) {
	if c.MaxAge <= 0 {
		return c, true
	}
	if observedAt.IsZero() {
		return c, false
	}
	c.Expires, c.MaxAge = absoluteCookieDeadline(c.Expires, c.MaxAge, observedAt)
	return c, true
}

func persistedCookiePath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" || path[0] != '/' {
		return "/"
	}
	return path
}

// effectiveCookiePath applies the same default-path rule as net/http/cookiejar
// before a response cookie is recorded. The jar does not expose that inferred
// path through Cookies, but dropping it would turn a path-scoped cookie into a
// root cookie on the next cache hydration.
func effectiveCookiePath(source *url.URL, cookie *http.Cookie) string {
	if cookie != nil && strings.HasPrefix(cookie.Path, "/") {
		return cookie.Path
	}
	if source == nil || source.Path == "" || !strings.HasPrefix(source.Path, "/") {
		return "/"
	}
	path := source.Path
	if index := strings.LastIndex(path, "/"); index > 0 {
		return path[:index]
	}
	return "/"
}

func cookieDomainForOrigin(origin *url.URL, domain string) string {
	domain = normalizedCookieDomain(domain)
	if domain != "" {
		return domain
	}
	if origin == nil {
		return ""
	}
	return normalizedCookieDomain(origin.Hostname())
}

func normalizedCookieDomain(domain string) string {
	domain = strings.ToLower(strings.TrimSpace(domain))
	domain = strings.TrimPrefix(domain, ".")
	return strings.TrimSuffix(domain, ".")
}

func cookieDomainMatchesHost(domain, host string) bool {
	domain = normalizedCookieDomain(domain)
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	return domain != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}

func isAppStoreConnectRootOrigin(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil {
		return false
	}
	root := sessionCookieURLs()[0]
	return strings.EqualFold(parsed.Scheme, root.Scheme) &&
		strings.EqualFold(parsed.Host, root.Host) &&
		persistedCookiePath(parsed.Path) == "/"
}

func narrowCookieDomainForOrigin(origin *url.URL, cookie pCookie) pCookie {
	if origin == nil {
		return cookie
	}
	if normalizedCookieDomain(cookie.Domain) == "" {
		if scopeDomain := normalizedCookieDomain(cookie.ScopeDomain); scopeDomain != "" {
			if cookieDomainMatchesHost(scopeDomain, origin.Hostname()) {
				cookie.ScopeDomain = scopeDomain
			} else {
				cookie.ScopeDomain = ""
			}
		}
		return cookie
	}
	if cookieDomainMatchesHost(cookie.Domain, origin.Hostname()) {
		// The old cache representation narrowed domain cookies to the host that
		// was being serialized. Preserve the response's RFC storage scope as
		// internal provenance so a later renewal or tombstone can still match it
		// without exporting or hydrating the broader Domain.
		cookie.ScopeDomain = normalizedCookieDomain(cookie.Domain)
		cookie.Domain = ""
	}
	return cookie
}

func cookieDomainStorableForOrigin(origin *url.URL, cookie pCookie) bool {
	if origin == nil {
		return false
	}
	domain := normalizedCookieDomain(cookie.Domain)
	return domain == "" || cookieDomainMatchesHost(domain, origin.Hostname())
}

func persistedCookiePathMatches(path, requestPath string) bool {
	path = persistedCookiePath(path)
	if requestPath == "" || requestPath[0] != '/' {
		requestPath = "/"
	}
	if path == "/" || requestPath == path {
		return true
	}
	return strings.HasPrefix(requestPath, path) && (strings.HasSuffix(path, "/") || requestPath[len(path)] == '/')
}

// dropAmbiguousPersistedCookies resolves duplicate storage identities. The
// cookie jar intentionally omits the domain and path scope from Cookies, so a
// tracked update cannot prove which of two aliases it renewed. Equivalent
// records can be collapsed only when their original RFC storage scope also
// matches; conflicting records are dropped fail-closed so a resume cannot
// extend or send the wrong credential.
func dropAmbiguousPersistedCookies(cookies []pCookie) []pCookie {
	type cookieGroup struct {
		first      pCookie
		consistent bool
	}
	groups := make(map[string]*cookieGroup, len(cookies))
	order := make([]string, 0, len(cookies))
	for _, cookie := range cookies {
		identity := strings.Join([]string{cookie.Name, normalizedCookieDomain(cookie.Domain), persistedCookiePath(cookie.Path)}, "\x00")
		group, ok := groups[identity]
		if !ok {
			groups[identity] = &cookieGroup{first: cookie, consistent: true}
			order = append(order, identity)
			continue
		}
		if !samePersistedCookieRecord(group.first, cookie) {
			group.consistent = false
		}
	}

	// A narrowed parent-domain cookie can alias a host-only record in the
	// persisted representation. A disagreement in original scope, value,
	// flags, or deadline is unsafe to resolve by input order, so drop the whole
	// identity and require a fresh login.
	filtered := make([]pCookie, 0, len(groups))
	for _, identity := range order {
		group := groups[identity]
		if group.consistent {
			filtered = append(filtered, group.first)
		}
	}
	return filtered
}

func samePersistedCookieRecord(a, b pCookie) bool {
	return samePersistedCookieScope(a, b) &&
		persistedCookieScopeDomain(nil, a) == persistedCookieScopeDomain(nil, b) &&
		a.Expires.Equal(b.Expires) &&
		a.MaxAge == b.MaxAge
}

func preserveCachedCookieDeadlines(current *persistedSession, cached *persistedSession, updates map[trackedCookieKey]trackedCookieUpdate, now time.Time) {
	if current == nil {
		return
	}
	for origin, cookies := range current.Cookies {
		persistable := make([]pCookie, 0, len(cookies))
		for i := range cookies {
			if refreshed, ok := trackedCookieUpdateForObservedCookie(updates, origin, cookies[i]); ok {
				if isSessionOnlyCookie(refreshed.cookie) && (refreshed.sessionOnlyReplacement || cachedCookieHasActiveScope(cached, origin, refreshed.cookie, now)) {
					continue
				}
				cookies[i].Expires = refreshed.cookie.Expires
				cookies[i].MaxAge = refreshed.cookie.MaxAge
				persistable = append(persistable, cookies[i])
				continue
			}
			if cached == nil {
				persistable = append(persistable, cookies[i])
				continue
			}
			previous := cached.Cookies[origin]
			var matched *pCookie
			ambiguous := false
			for _, candidate := range previous {
				candidate, usable := normalizePersistedCookieDeadline(candidate, cached.UpdatedAt)
				if !usable ||
					isExpiredCookie(candidate, now) ||
					candidate.Name != cookies[i].Name ||
					candidate.Value != cookies[i].Value ||
					!cookieScopesMatchForOrigin(origin, candidate, cookies[i]) {
					continue
				}
				if matched != nil && (!matched.Expires.Equal(candidate.Expires) || matched.MaxAge != candidate.MaxAge) {
					ambiguous = true
					break
				}
				copy := candidate
				matched = &copy
			}
			if matched != nil && !ambiguous && !matched.Expires.IsZero() {
				cookies[i].Expires = matched.Expires
				cookies[i].MaxAge = 0
			}
			persistable = append(persistable, cookies[i])
		}
		if len(persistable) == 0 {
			delete(current.Cookies, origin)
			continue
		}
		current.Cookies[origin] = persistable
	}
}

func narrowPersistedCookieDomains(current *persistedSession) {
	if current == nil {
		return
	}
	for origin, cookies := range current.Cookies {
		base, err := url.Parse(origin)
		if err != nil || base == nil {
			delete(current.Cookies, origin)
			continue
		}
		narrowed := make([]pCookie, 0, len(cookies))
		for _, cookie := range cookies {
			if !cookieDomainStorableForOrigin(base, cookie) {
				continue
			}
			narrowed = append(narrowed, narrowCookieDomainForOrigin(base, cookie))
		}
		if narrowed = dropAmbiguousPersistedCookies(narrowed); len(narrowed) > 0 {
			current.Cookies[origin] = narrowed
		} else {
			delete(current.Cookies, origin)
		}
	}
}

func serializeCookieJarWithError(jar http.CookieJar, userEmail string) (persistedSession, error) {
	now := time.Now().UTC()
	var generation [16]byte
	if _, err := sessionGenerationReader(generation[:]); err != nil {
		return persistedSession{}, fmt.Errorf("generate session cache identity: %w", err)
	}
	out := persistedSession{
		Version:    webSessionCacheVersion,
		UpdatedAt:  now,
		Generation: fmt.Sprintf("%x", generation[:]),
		UserEmail:  strings.TrimSpace(userEmail),
		Cookies:    map[string][]pCookie{},
	}
	for _, u := range sessionCookieURLs() {
		cookies := jar.Cookies(u)
		if len(cookies) == 0 {
			continue
		}
		list := make([]pCookie, 0, len(cookies))
		for _, c := range cookies {
			if c == nil || c.Name == "" {
				continue
			}
			pc := pCookie{
				Name:     c.Name,
				Value:    c.Value,
				Path:     c.Path,
				Domain:   c.Domain,
				Expires:  c.Expires,
				MaxAge:   c.MaxAge,
				Secure:   c.Secure,
				HttpOnly: c.HttpOnly,
				SameSite: int(c.SameSite),
			}
			if !cookieDomainStorableForOrigin(u, pc) {
				continue
			}
			pc = narrowCookieDomainForOrigin(u, pc)
			pc, _ = normalizePersistedCookieDeadline(pc, now)
			if isExpiredCookie(pc, now) {
				continue
			}
			list = append(list, pc)
		}
		if list = dropAmbiguousPersistedCookies(list); len(list) > 0 {
			out.Cookies[u.String()] = list
		}
	}
	return out, nil
}

func hydrateCookieJar(jar http.CookieJar, sess persistedSession) int {
	now := time.Now().UTC()
	loaded := 0
	for base, list := range sess.Cookies {
		u, err := url.Parse(base)
		if err != nil {
			continue
		}
		persisted := make([]pCookie, 0, len(list))
		for _, pc := range list {
			var usable bool
			pc, usable = normalizePersistedCookieDeadline(pc, sess.UpdatedAt)
			if !usable {
				continue
			}
			if !cookieDomainStorableForOrigin(u, pc) {
				continue
			}
			pc = narrowCookieDomainForOrigin(u, pc)
			if pc.Name == "" || isExpiredCookie(pc, now) {
				continue
			}
			persisted = append(persisted, pc)
		}
		persisted = dropAmbiguousPersistedCookies(persisted)
		cookies := make([]*http.Cookie, 0, len(persisted))
		for _, pc := range persisted {
			cookies = append(cookies, &http.Cookie{
				Name:     pc.Name,
				Value:    pc.Value,
				Path:     pc.Path,
				Domain:   pc.Domain,
				Expires:  pc.Expires,
				MaxAge:   pc.MaxAge,
				Secure:   pc.Secure,
				HttpOnly: pc.HttpOnly,
				SameSite: http.SameSite(pc.SameSite),
			})
		}
		if len(cookies) > 0 {
			jar.SetCookies(u, cookies)
			loaded += len(cookies)
		}
	}
	return loaded
}

// keepUntouchedPersistedCookies merges onto an entry another process wrote
// after this handle loaded it. Cookies this handle received a response for
// replace the stored ones; every other cookie keeps the newer stored record.
// Records are matched by host, name and path: the narrowed persisted format
// cannot hold two cookies that differ only by domain.
func keepUntouchedPersistedCookies(serialized *persistedSession, current persistedSession, updates map[trackedCookieKey]trackedCookieUpdate) {
	type cookieScope struct{ host, name, path string }
	scopeOf := func(origin, name, path string) cookieScope {
		host := ""
		if parsed, err := url.Parse(origin); err == nil && parsed != nil {
			host = strings.ToLower(parsed.Hostname())
		}
		return cookieScope{host: host, name: name, path: persistedCookiePath(path)}
	}
	touched := make(map[cookieScope]bool, len(updates))
	for key := range updates {
		touched[scopeOf(key.origin, key.name, key.path)] = true
	}
	isTouched := func(origin string, cookie pCookie) bool {
		return touched[scopeOf(origin, cookie.Name, cookie.Path)]
	}
	now := time.Now().UTC()
	merged := make(map[string][]pCookie, len(current.Cookies))
	for origin, list := range current.Cookies {
		for _, cookie := range list {
			cookie, usable := normalizePersistedCookieDeadline(cookie, current.UpdatedAt)
			if usable && !isTouched(origin, cookie) && !isExpiredCookie(cookie, now) {
				merged[origin] = append(merged[origin], cookie)
			}
		}
	}
	for origin, list := range serialized.Cookies {
		for _, cookie := range list {
			if isTouched(origin, cookie) {
				merged[origin] = append(merged[origin], cookie)
			}
		}
	}
	serialized.Cookies = merged
}
