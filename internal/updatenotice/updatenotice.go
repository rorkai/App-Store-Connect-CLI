// Package updatenotice tells someone running an outdated asc release that a
// newer one exists. It sends at most one request a day for the latest release
// tag, whatever the command or network: the attempt is recorded before the
// request is sent. The first eligible command of a day waits up to a short
// grace period for the answer when it finishes before GitHub replies; every
// other command is unaffected. The notice prints at most once a day. Nothing
// is ever downloaded or replaced.
package updatenotice

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/telemetry"
)

const (
	disableEnvVar = "ASC_NO_UPDATE_NOTICE"
	interval      = 24 * time.Hour
	maxStateBytes = 4 * 1024
)

// Config describes one invocation and where its check reads and writes.
// MergedPipe is true when stderr was merged into a piped stdout.
// MachineRead is consulted only when this run would send a request or print
// the notice. Grace is how long Finish waits for a request still in flight,
// timed by After (time.After when nil). UpgradeHint is the line that says how
// to upgrade.
type Config struct {
	Version     string
	Runtime     telemetry.RuntimeContext
	Source      telemetry.InvocationSource
	StderrTTY   bool
	MergedPipe  bool
	MachineRead func() bool
	Getenv      func(string) string
	StatePath   string
	LatestURL   string
	Transport   http.RoundTripper
	Now         func() time.Time
	Timeout     time.Duration
	Grace       time.Duration
	After       func(time.Duration) <-chan time.Time
	Stderr      io.Writer
	UpgradeHint string
}

type state struct {
	LatestVersion string    `json:"latest_version,omitempty"`
	CheckedAt     time.Time `json:"checked_at,omitzero"`
	NotifiedAt    time.Time `json:"notified_at,omitzero"`
}

// Check is the update check of one invocation. A nil Check does nothing.
type Check struct {
	cfg    Config
	cancel context.CancelFunc
	done   chan struct{}
	latest string
	err    error
}

// Start records an attempt and begins a background request for the latest
// release when the last attempt is a day old. It returns nil when this run
// sends no request and prints no notice.
func Start(cfg Config) *Check {
	if !applies(cfg) {
		return nil
	}
	now := cfg.Now().UTC()
	st := loadState(cfg.StatePath)
	checkDue := due(st.CheckedAt, now)
	noticeDue := isNewer(st.LatestVersion, cfg.Version) && due(st.NotifiedAt, now)
	if !checkDue && !noticeDue {
		return nil
	}
	if cfg.MachineRead != nil && cfg.MachineRead() {
		return nil
	}
	check := &Check{cfg: cfg}
	if !checkDue {
		return check
	}
	st.CheckedAt = now
	if err := saveState(cfg.StatePath, st); err != nil {
		return check
	}
	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout)
	check.cancel = cancel
	check.done = make(chan struct{})
	go func() {
		defer close(check.done)
		check.latest, check.err = fetchLatest(ctx, cfg.Transport, cfg.LatestURL)
	}()
	return check
}

// Finish waits up to the grace period for a request still in flight, then
// cancels it, records the release it found, and prints the notice when the
// recorded latest release is newer than this one and none was printed in the
// last day.
func (c *Check) Finish() {
	if c == nil {
		return
	}
	found := false
	if c.done != nil {
		c.wait()
		found = c.err == nil
	}

	now := c.cfg.Now().UTC()
	st := loadState(c.cfg.StatePath)
	if found {
		st.LatestVersion = c.latest
	}
	notify := isNewer(st.LatestVersion, c.cfg.Version) && due(st.NotifiedAt, now)
	if notify {
		st.NotifiedAt = now
	}
	if !found && !notify {
		return
	}
	if err := saveState(c.cfg.StatePath, st); err != nil || !notify {
		return
	}
	fmt.Fprintf(c.cfg.Stderr, "asc %s is available; you are running %s.\n%s\nSet %s=1 to hide this notice.\n",
		st.LatestVersion, c.cfg.Version, c.cfg.UpgradeHint, disableEnvVar)
}

func (c *Check) wait() {
	defer c.cancel()
	if c.cfg.Grace > 0 {
		after := c.cfg.After
		if after == nil {
			after = time.After
		}
		select {
		case <-c.done:
			return
		case <-after(c.cfg.Grace):
		}
	}
	c.cancel()
	<-c.done
}

// UpgradeHint returns the documented way to upgrade the asc at executable,
// a path with symlinks resolved.
func UpgradeHint(executable, goos string) string {
	switch {
	case goos == "windows":
		return "Download it from https://github.com/rorkai/App-Store-Connect-CLI/releases/latest"
	case strings.Contains(filepath.ToSlash(executable), "/Cellar/"):
		return "Upgrade with: brew upgrade asc"
	default:
		return "Upgrade with: curl -fsSL https://asccli.sh/install | bash"
	}
}

func applies(cfg Config) bool {
	if _, ok := parseVersion(cfg.Version); !ok || cfg.StatePath == "" {
		return false
	}
	if cfg.Getenv != nil && truthy(cfg.Getenv(disableEnvVar)) {
		return false
	}
	if cfg.Runtime != telemetry.RuntimeLocal || cfg.MergedPipe {
		return false
	}
	if !cfg.StderrTTY && cfg.Source == telemetry.SourceTerminal {
		return false
	}
	return true
}

func due(last, now time.Time) bool {
	return last.IsZero() || last.After(now) || now.Sub(last) >= interval
}

// fetchLatest reads the tag that GitHub's latest-release URL redirects to,
// without following the redirect.
func fetchLatest(ctx context.Context, transport http.RoundTripper, latestURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, latestURL, nil)
	if err != nil {
		return "", err
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 300 || resp.StatusCode > 399 {
		return "", fmt.Errorf("latest release: unexpected status %d", resp.StatusCode)
	}
	location, err := resp.Location()
	if err != nil {
		return "", err
	}
	tag := path.Base(location.Path)
	if _, ok := parseVersion(tag); !ok {
		return "", fmt.Errorf("latest release: tag %q is not a release version", tag)
	}
	return tag, nil
}

func isNewer(latest, running string) bool {
	l, ok := parseVersion(latest)
	if !ok {
		return false
	}
	r, ok := parseVersion(running)
	if !ok {
		return false
	}
	for i := range l {
		if l[i] != r[i] {
			return l[i] > r[i]
		}
	}
	return false
}

func parseVersion(version string) ([3]int, bool) {
	var parsed [3]int
	parts := strings.Split(version, ".")
	if len(parts) != len(parsed) {
		return parsed, false
	}
	for i, part := range parts {
		if part == "" || strings.Trim(part, "0123456789") != "" {
			return parsed, false
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			return parsed, false
		}
		parsed[i] = n
	}
	return parsed, true
}

func truthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "y", "on":
		return true
	default:
		return false
	}
}

func loadState(statePath string) state {
	file, err := os.Open(statePath)
	if err != nil {
		return state{}
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxStateBytes+1))
	if err != nil || len(data) > maxStateBytes {
		return state{}
	}
	var st state
	if err := json.Unmarshal(data, &st); err != nil {
		return state{}
	}
	return st
}

// saveState replaces the state file through a private temp file and a
// rename, so a concurrent reader sees the old or the new file, never a mix.
func saveState(statePath string, st state) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	dir := filepath.Dir(statePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(statePath)+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, statePath)
}
