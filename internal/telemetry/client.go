package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/diagnosticoutput"
)

const (
	DefaultEndpoint = "https://telemetry.rork.com/v1/asc/events"
	endpointEnvVar  = "ASC_TELEMETRY_ENDPOINT"
	maxSendDuration = 3 * time.Second
)

type permanentDeliveryError struct {
	statusCode int
}

func (err *permanentDeliveryError) Error() string {
	return fmt.Sprintf("unexpected telemetry status %d", err.statusCode)
}

func isPermanentDeliveryError(err error) bool {
	var permanentError *permanentDeliveryError
	return errors.As(err, &permanentError)
}

func EmitWithContext(
	commandName, version string,
	duration time.Duration,
	exitCode int,
	eventContext EventContext,
) {
	if ProcessOptedOut() {
		debugf("telemetry disabled by --no-telemetry")
		return
	}
	commandPath := sanitizeCommandName(commandName)
	if reason := environmentOptOutReason(); reason != "" {
		if err := purgeDefaultSpool(); err != nil {
			debugf("telemetry spool purge failed after %s: %v", reason, err)
		}
		debugf("telemetry disabled by %s", reason)
		return
	}
	if shouldSkipCommand(commandPath) {
		return
	}

	st, err := loadCurrentState()
	if err != nil {
		debugf("telemetry disabled: %v", err)
		return
	}
	enabled, reason := enabledFromState(st)
	if !enabled {
		if err := purgeDefaultSpool(); err != nil {
			debugf("telemetry spool purge failed after %s: %v", reason, err)
		}
		debugf("telemetry disabled by %s", reason)
		return
	}

	ev, ok := BuildEventWithContext(commandPath, version, duration, exitCode, eventContext)
	if !ok {
		return
	}
	endpointURL := endpoint()
	if err := validateEndpoint(endpointURL); err != nil {
		debugf("telemetry send failed: %v", err)
		return
	}
	// Release channels stamp main.version; an unstamped `go build` or `go run`
	// is a source checkout and must not report to the production collector.
	if release, _, _ := strings.Cut(ev.ASCVersion, " "); release == "dev" && strings.TrimSpace(os.Getenv(endpointEnvVar)) == "" {
		debugf("telemetry skipped for unstamped build; set %s to send", endpointEnvVar)
		return
	}

	if !st.NoticeShown && !noticeExempt(ev.RuntimeContext) {
		send, newInstall := showNotice()
		if !send {
			return
		}
		if newInstall && ev.RuntimeContext == RuntimeLocal {
			*ev.FirstRun = true
		}
	}

	unlock := lockEnabledState()
	if unlock == nil {
		return
	}
	queued := recordEvent(ev, endpointURL, st)
	unlock()
	if !queued {
		return
	}
	if err := startMaintenanceWorker(); err != nil {
		debugf("telemetry worker start failed: %v", err)
	}
}

// recordEvent writes the counting state and the queued event. The caller holds
// the lock from lockEnabledState.
func recordEvent(ev Event, endpointURL string, st State) bool {
	if ev.RuntimeContext == RuntimeLocal {
		existingInstall := st.NoticeShown || st.InstallIDOptIn || st.InstallID != ""
		markers := recordActivity(ev.ASCVersion, ev.CommandPath, ev.OutcomeKind, existingInstall)
		*ev.FirstTodayOnVersion = markers.firstTodayOnVersion
		*ev.FirstOnVersion = markers.firstOnVersion
		*ev.FirstTodayForOutcome = markers.firstTodayForOutcome
	}

	store, err := defaultSpoolStore()
	if err != nil {
		debugf("telemetry spool unavailable: %v", err)
		return false
	}
	if err := store.append(spoolRecord{Event: ev, Endpoint: endpointURL}); err != nil {
		debugf("telemetry spool append failed: %v", err)
		return false
	}
	return true
}

const noticeText = `asc collects usage telemetry to help improve the CLI: the command name, version,
OS, duration, and outcome. It never sends arguments, flag values, credentials,
or account and app IDs, and it sends no persistent ID unless you run
"asc telemetry enable --install-id". To count active installs without an ID,
it keeps the versions you ran and today's commands and outcomes in ~/.asc and
marks each event that is the first today or the first on a new version.
Turn it off with "asc telemetry disable", DO_NOT_TRACK=1, or --no-telemetry.
Details: https://docs.asccli.sh/commands/telemetry
`

var noticeOutput io.Writer = os.Stderr

// noticeExempt reports runtimes that Rork operates, whose telemetry the Rork
// privacy policy covers; printing the notice there only adds it to every
// sandbox's first command output.
func noticeExempt(ctx RuntimeContext) bool {
	return ctx == RuntimeRorkSandbox || ctx == RuntimeRorkGitHubWorkflow
}

// showNotice prints the one-time telemetry notice and reports whether this
// event may be sent and whether it is the first from a new installation.
// Nothing is sent until the notice is recorded as shown.
func showNotice() (send, newInstall bool) {
	marked, newInstall, err := markNoticeShown()
	if err != nil {
		debugf("telemetry notice not recorded: %v", err)
		return false, false
	}
	if !marked {
		return true, false
	}
	fmt.Fprint(noticeOutput, noticeText)
	return true, newInstall
}

func loadCurrentState() (State, error) {
	path, err := StatePath()
	if err != nil {
		return State{}, err
	}
	return loadState(path)
}

func sendHTTPEventToEndpoint(ev Event, endpointURL string) error {
	if err := validateEndpoint(endpointURL); err != nil {
		return err
	}
	if endpointURL == "" {
		return nil
	}

	body, err := json.Marshal(ev)
	if err != nil {
		return err
	}

	configuredCtx, cancelConfigured := shared.ContextWithTimeout(context.Background())
	defer cancelConfigured()
	ctx, cancel := context.WithTimeout(configuredCtx, maxSendDuration)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	transport := http.DefaultClient.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode >= 400 && resp.StatusCode < 500 &&
			resp.StatusCode != http.StatusRequestTimeout &&
			resp.StatusCode != http.StatusTooManyRequests {
			return &permanentDeliveryError{statusCode: resp.StatusCode}
		}
		return fmt.Errorf("unexpected telemetry status %d", resp.StatusCode)
	}
	return nil
}

func validateEndpoint(endpointURL string) error {
	if endpointURL == "" {
		return nil
	}
	parsed, err := url.Parse(endpointURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return fmt.Errorf("invalid telemetry endpoint")
	}
	return nil
}

func endpoint() string {
	if raw := strings.TrimSpace(os.Getenv(endpointEnvVar)); raw != "" {
		return raw
	}
	return DefaultEndpoint
}

func debugf(format string, args ...any) {
	if !debugEnabled() {
		return
	}
	fmt.Fprintf(diagnosticoutput.Writer(os.Stderr), format+"\n", args...)
}

func debugEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ASC_DEBUG"))) {
	case "", "0", "f", "false", "no", "n", "off":
		return false
	}
	return true
}
