// Package ratebudget records the App Store Connect hourly request budget that
// responses report, so every asc process using an API key can read what is
// left of the budget they share.
package ratebudget

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

const (
	stateFileName = "rate-limit.json"
	lockFileName  = "rate-limit.lock"
	// Window is how long App Store Connect counts a request against the
	// hourly limit.
	Window = time.Hour
)

var (
	stateDir = defaultStateDir
	// lockWait bounds how long a process waits for another one to finish
	// with the state file before skipping, so a stopped process cannot stall
	// every API request.
	lockWait = 250 * time.Millisecond
)

// writeInterval is the shortest time between two writes of one key's budget
// by a process. Newer observations in between are kept for Flush.
const writeInterval = 2 * time.Second

var throttle = struct {
	sync.Mutex
	written map[string]time.Time
	pending map[string]observation
}{written: map[string]time.Time{}, pending: map[string]observation{}}

type observation struct {
	limit, remaining int
	at               time.Time
}

var errLockBusy = errors.New("rate limit state is locked by another asc process")

func defaultStateDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".asc"), nil
}

// Entry is the latest budget App Store Connect reported for one API key.
type Entry struct {
	KeyID      string    `json:"-"`
	Limit      int       `json:"limit"`
	Remaining  int       `json:"remaining"`
	ObservedAt time.Time `json:"observedAt"`
}

type state struct {
	Keys map[string]Entry `json:"keys"`
}

// Parse reads an X-Rate-Limit value such as
// "user-hour-lim:3600;user-hour-rem:3412;".
func Parse(header string) (limit, remaining int, ok bool) {
	var haveLimit, haveRemaining bool
	for part := range strings.SplitSeq(header, ";") {
		key, value, found := strings.Cut(part, ":")
		if !found {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 0 {
			continue
		}
		switch strings.TrimSpace(key) {
		case "user-hour-lim":
			limit, haveLimit = n, true
		case "user-hour-rem":
			remaining, haveRemaining = n, true
		}
	}
	return limit, remaining, haveLimit && haveRemaining
}

// Record stores the budget from an X-Rate-Limit header for keyID. Headers
// without a budget and empty key IDs are ignored. An older observation never
// replaces a newer one written by another process. The first observation for a
// key and any updates within writeInterval are buffered in memory for Flush so
// short-lived commands avoid synchronous file locking on the API hot path.
func Record(keyID, header string, now time.Time) error {
	keyID = strings.TrimSpace(keyID)
	limit, remaining, ok := Parse(header)
	if keyID == "" || !ok {
		return nil
	}
	obs := observation{limit: limit, remaining: remaining, at: now}
	throttle.Lock()
	if remaining == 0 {
		if pending, hasPending := throttle.pending[keyID]; hasPending && pending.at.After(obs.at) {
			obs = pending
		}
		throttle.written[keyID] = obs.at
		delete(throttle.pending, keyID)
		throttle.Unlock()
		return writeOrHoldBack(keyID, obs)
	}
	last, found := throttle.written[keyID]
	if !found {
		throttle.written[keyID] = now
		holdBack(keyID, obs)
		throttle.Unlock()
		return nil
	}
	if now.Sub(last) < writeInterval {
		holdBack(keyID, obs)
		throttle.Unlock()
		return nil
	}
	if pending, hasPending := throttle.pending[keyID]; hasPending && pending.at.After(obs.at) {
		obs = pending
	}
	throttle.written[keyID] = obs.at
	delete(throttle.pending, keyID)
	throttle.Unlock()
	return writeOrHoldBack(keyID, obs)
}

// Flush writes the newest observation of every key that Record held back.
func Flush() error {
	throttle.Lock()
	pending := throttle.pending
	if len(pending) == 0 {
		throttle.Unlock()
		return nil
	}
	throttle.pending = map[string]observation{}
	for keyID, obs := range pending {
		if last, found := throttle.written[keyID]; !found || obs.at.After(last) {
			throttle.written[keyID] = obs.at
		}
	}
	throttle.Unlock()
	return writeBatchOrHoldBack(pending)
}

func writeOrHoldBack(keyID string, obs observation) error {
	err := write(keyID, obs)
	if errors.Is(err, errLockBusy) {
		throttle.Lock()
		holdBack(keyID, obs)
		throttle.Unlock()
	}
	return err
}

func writeBatchOrHoldBack(batch map[string]observation) error {
	err := withState(true, func(st *state) bool {
		changed := false
		for keyID, obs := range batch {
			if existing, found := st.Keys[keyID]; found && existing.ObservedAt.After(obs.at) {
				continue
			}
			st.Keys[keyID] = Entry{Limit: obs.limit, Remaining: obs.remaining, ObservedAt: obs.at.UTC()}
			changed = true
		}
		return changed
	})
	if errors.Is(err, errLockBusy) {
		throttle.Lock()
		for keyID, obs := range batch {
			holdBack(keyID, obs)
		}
		throttle.Unlock()
	}
	return err
}

// holdBack keeps obs for Flush unless a newer one is already held. The caller
// holds throttle.
func holdBack(keyID string, obs observation) {
	if pending, found := throttle.pending[keyID]; !found || obs.at.After(pending.at) {
		throttle.pending[keyID] = obs
	}
}

func write(keyID string, obs observation) error {
	return withState(true, func(st *state) bool {
		if existing, found := st.Keys[keyID]; found && existing.ObservedAt.After(obs.at) {
			return false
		}
		st.Keys[keyID] = Entry{Limit: obs.limit, Remaining: obs.remaining, ObservedAt: obs.at.UTC()}
		return true
	})
}

// Load returns every recorded budget sorted by key ID.
func Load() ([]Entry, error) {
	var entries []Entry
	err := withState(false, func(st *state) bool {
		for keyID, entry := range st.Keys {
			entry.KeyID = keyID
			entries = append(entries, entry)
		}
		return false
	})
	sort.Slice(entries, func(i, j int) bool { return entries[i].KeyID < entries[j].KeyID })
	return entries, err
}

func withState(create bool, update func(*state) bool) error {
	dir, err := stateDir()
	if err != nil {
		return fmt.Errorf("resolve rate limit state directory: %w", err)
	}
	var root rootfs.Root
	if create {
		root, err = rootfs.New(dir)
		if err == nil {
			defer root.Close()
			err = root.MkdirAll(".", 0o700)
		}
	} else {
		root, err = rootfs.NewExisting(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err == nil {
			defer root.Close()
		}
	}
	if err != nil {
		return err
	}

	osRoot, err := root.OpenRoot()
	if err != nil {
		return err
	}
	defer osRoot.Close()
	flags := os.O_RDWR
	if create {
		flags |= os.O_CREATE
	}
	lockFile, err := osRoot.OpenFile(lockFileName, flags, 0o600)
	if create && errors.Is(err, os.ErrNotExist) {
		// macOS can fail a create that races another process creating the
		// same file; by now the file exists.
		lockFile, err = osRoot.OpenFile(lockFileName, flags, 0o600)
	}
	if err != nil {
		if !create && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer lockFile.Close()
	if err := acquire(lockFile); err != nil {
		return err
	}
	defer func() { _ = unlock(lockFile) }()

	st := state{Keys: map[string]Entry{}}
	data, found, err := root.ReadFileOptional(stateFileName)
	if err != nil {
		return err
	}
	if found {
		// A damaged file is replaced by the next observation.
		_ = json.Unmarshal(data, &st)
		if st.Keys == nil {
			st.Keys = map[string]Entry{}
		}
	}
	if !update(&st) {
		return nil
	}
	data, err = json.Marshal(st)
	if err != nil {
		return err
	}
	return root.WriteFile(stateFileName, append(data, '\n'), 0o600)
}

func acquire(file *os.File) error {
	deadline := time.Now().Add(lockWait)
	for {
		locked, err := tryLock(file)
		if err != nil || locked {
			return err
		}
		if !time.Now().Before(deadline) {
			return errLockBusy
		}
		time.Sleep(5 * time.Millisecond)
	}
}
