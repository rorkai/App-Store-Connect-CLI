package webhooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/workflow"
)

const (
	webhooksServeDefaultHost         = "127.0.0.1"
	webhooksServeDefaultPort         = 8787
	webhooksServeDefaultMaxBodyBytes = 1 << 20 // 1 MiB
	webhooksServeDefaultQueueSize    = 64
	webhooksServeDefaultWorkerCount  = 4
	webhooksServeDefaultExecTimeout  = 30 * time.Second
	webhooksServeSeenEventLimit      = 16384
	webhooksServeMaxExecStderrBytes  = 64 << 10
	webhooksServeSignatureHeader     = "X-Apple-Signature"
	webhooksServeSignaturePrefix     = "hmacsha256="
)

var webhooksServeExecWaitDelay = 5 * time.Second

var errWebhookPayloadTooLarge = errors.New("payload exceeds max body size")

var webhookExecCommand = func(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", command)
}

type webhookServeStartup struct {
	URL          string `json:"url"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	Dir          string `json:"dir,omitempty"`
	ExecEnabled  bool   `json:"execEnabled"`
	MaxBodyBytes int64  `json:"maxBodyBytes"`
}

type webhookServeEvent struct {
	ReceivedAt time.Time
	Payload    []byte
	EventType  string
	EventID    string
}

type webhookServeRuntime struct {
	stderrMu      sync.Mutex
	stderr        io.Writer
	now           func() time.Time
	dir           string
	writeFile     func(path string, reader io.Reader) (int64, error)
	execCommand   string
	maxBodyBytes  int64
	eventQueue    chan webhookServeEvent
	workerCount   int
	execTimeout   time.Duration
	queueMu       sync.RWMutex
	workerCtx     context.Context
	workersWG     sync.WaitGroup
	fileCounter   uint64
	secret        []byte
	secretEnvName string
	seen          shared.RecentIDSet
}

// newWebhooksServeCommand returns the webhooks serve subcommand.
func newWebhooksServeCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("serve", flag.ExitOnError)

	host := fs.String("host", webhooksServeDefaultHost, "Host to bind the local webhook receiver")
	allowRemote := fs.Bool("allow-remote", false, "Allow binding to non-loopback hosts")
	port := fs.Int("port", webhooksServeDefaultPort, "Port to bind the local webhook receiver (0-65535)")
	dir := fs.String("dir", "", "Optional directory to write one JSON payload file per event")
	execCommand := fs.String("exec", "", "Optional command to execute per event (payload JSON is piped on stdin; asc credential environment variables are not passed)")
	output := fs.String("output", "text", "Output format: text (default), json")
	maxBodyBytes := fs.Int64("max-body-bytes", webhooksServeDefaultMaxBodyBytes, "Maximum accepted request body size in bytes")
	secretEnv := fs.String("secret-env", "", "Environment variable holding the webhook secret; rejects deliveries without a valid x-apple-signature")

	return &ffcli.Command{
		Name:       "serve",
		ShortUsage: "asc webhooks serve [flags]",
		ShortHelp:  "Run a local webhook receiver for testing and automation.",
		LongHelp: `Run a local webhook receiver for testing and automation.

Security note:
  The default host is loopback-only. Requests from web browsers get 403.
  Binding to non-loopback hosts requires --allow-remote.
  If you expose this server remotely, treat --exec like local automation with network trigger access.
  With --secret-env, deliveries without a valid x-apple-signature get 401 and
  repeated notification IDs are acknowledged without running --dir or --exec again,
  unless writing to --dir or running --exec failed for the earlier delivery.

Examples:
  asc webhooks serve --port 8787
  ASC_WEBHOOK_SECRET=... asc webhooks serve --port 8787 --secret-env ASC_WEBHOOK_SECRET --exec "./scripts/on-webhook.sh"
  asc webhooks serve --port 8787 --dir ./webhook-events
  asc webhooks serve --port 8787 --exec "./scripts/on-webhook.sh"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			bindHost := strings.TrimSpace(*host)
			if bindHost == "" {
				return d.RequiredFlag("--host")
			}
			if !*allowRemote && !isLoopbackWebhookBindHost(bindHost) {
				return d.MissingUsageErrorf("binding to non-loopback host %q requires --allow-remote", bindHost)
			}
			if *port < 0 || *port > 65535 {
				fmt.Fprintln(d.IO.ErrOut, "Error: --port must be between 0 and 65535")
				return flag.ErrHelp
			}
			if *maxBodyBytes < 1 {
				fmt.Fprintln(d.IO.ErrOut, "Error: --max-body-bytes must be greater than 0")
				return flag.ErrHelp
			}

			outputFormat := strings.ToLower(strings.TrimSpace(*output))
			if outputFormat == "" {
				outputFormat = "text"
			}
			if outputFormat != "text" && outputFormat != "json" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --output must be one of: text, json")
				return flag.ErrHelp
			}

			var secret []byte
			var secretEnvName string
			secretEnvSet := shared.FlagProvided(fs, "secret-env")
			if name := strings.TrimSpace(*secretEnv); secretEnvSet {
				if name == "" {
					return d.UsageError("--secret-env requires an environment variable name")
				}
				value := d.Getenv(name)
				if value == "" {
					return d.MissingUsageErrorf("--secret-env %s: environment variable is not set or empty", name)
				}
				secret = []byte(value)
				secretEnvName = name
			}

			eventsDir, err := prepareWebhookServeDirectory(d, *dir)
			if err != nil {
				return fmt.Errorf("webhooks serve: %w", err)
			}

			listener, err := net.Listen("tcp", net.JoinHostPort(bindHost, strconv.Itoa(*port)))
			if err != nil {
				return fmt.Errorf("webhooks serve: failed to listen on %s: %w", net.JoinHostPort(bindHost, strconv.Itoa(*port)), err)
			}
			defer listener.Close()

			tcpAddr, ok := listener.Addr().(*net.TCPAddr)
			if !ok {
				return fmt.Errorf("webhooks serve: unexpected listener address type %T", listener.Addr())
			}
			actualPort := tcpAddr.Port
			startup := webhookServeStartup{
				URL:          fmt.Sprintf("http://%s", net.JoinHostPort(bindHost, strconv.Itoa(actualPort))),
				Host:         bindHost,
				Port:         actualPort,
				Dir:          eventsDir,
				ExecEnabled:  strings.TrimSpace(*execCommand) != "",
				MaxBodyBytes: *maxBodyBytes,
			}

			runtime := &webhookServeRuntime{
				stderr:        d.IO.ErrOut,
				now:           d.Now,
				dir:           eventsDir,
				writeFile:     d.WriteStreamToFile,
				execCommand:   strings.TrimSpace(*execCommand),
				maxBodyBytes:  *maxBodyBytes,
				eventQueue:    make(chan webhookServeEvent, webhooksServeDefaultQueueSize),
				workerCount:   webhooksServeDefaultWorkerCount,
				execTimeout:   webhooksServeDefaultExecTimeout,
				secret:        secret,
				secretEnvName: secretEnvName,
			}
			if secret == nil {
				fmt.Fprintln(d.IO.ErrOut, "Warning: deliveries are unverified; pass --secret-env to check x-apple-signature")
			}
			runtime.startWorkers(ctx)
			server := &http.Server{
				Handler:           runtime.newHandler(),
				ReadHeaderTimeout: 5 * time.Second,
				ReadTimeout:       15 * time.Second,
				WriteTimeout:      15 * time.Second,
				IdleTimeout:       60 * time.Second,
			}

			serveErrCh := make(chan error, 1)
			go func() {
				err := server.Serve(listener)
				if err != nil && !errors.Is(err, http.ErrServerClosed) {
					serveErrCh <- err
					return
				}
				serveErrCh <- nil
			}()

			if outputFormat == "json" {
				err = asc.PrintJSONTo(d.IO.Out, startup)
			} else {
				_, err = fmt.Fprintf(d.IO.Out, "Listening for webhook events on %s\n", startup.URL)
			}
			if err != nil {
				_ = server.Close()
				<-serveErrCh
				runtime.stopWorkers()
				return fmt.Errorf("webhooks serve: %w", err)
			}

			select {
			case err := <-serveErrCh:
				runtime.stopWorkers()
				if err != nil {
					return fmt.Errorf("webhooks serve: %w", err)
				}
				return nil
			case <-ctx.Done():
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = server.Shutdown(shutdownCtx)
				if err := <-serveErrCh; err != nil {
					runtime.stopWorkers()
					return fmt.Errorf("webhooks serve: %w", err)
				}
				runtime.stopWorkers()
				return nil
			}
		},
	}
}

func (r *webhookServeRuntime) newHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if shared.RefuseBrowserRequest(w, req) {
			r.logf("webhooks serve: rejected request from a web browser\n")
			return
		}
		if req.Method != http.MethodPost {
			writeWebhookServeJSON(w, http.StatusMethodNotAllowed, map[string]any{
				"error": "method not allowed",
			})
			return
		}

		raw, err := readWebhookServeBody(req.Body, r.maxBodyBytes)
		if errors.Is(err, errWebhookPayloadTooLarge) {
			writeWebhookServeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
				"error": "payload too large",
			})
			return
		}
		if err == nil && r.secret != nil && !validWebhookSignature(r.secret, raw, req.Header.Get(webhooksServeSignatureHeader)) {
			r.logf("webhooks serve: rejected delivery with missing or invalid signature\n")
			writeWebhookServeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": "invalid signature",
			})
			return
		}
		var payload []byte
		if err == nil {
			payload, err = compactWebhookServeJSON(raw)
		}
		if err != nil {
			writeWebhookServeJSON(w, http.StatusBadRequest, map[string]any{
				"error": "invalid JSON payload",
			})
			return
		}

		var headerSource http.Header
		if r.secret == nil {
			headerSource = req.Header
		}
		eventType, eventID := extractWebhookServeEventMetadata(headerSource, payload)
		event := webhookServeEvent{
			ReceivedAt: r.now().UTC(),
			Payload:    payload,
			EventType:  eventType,
			EventID:    eventID,
		}

		safeType := asc.SanitizeTerminalText(shared.FirstNonEmpty(strings.TrimSpace(event.EventType), "unknown"))
		safeID := asc.SanitizeTerminalText(shared.FirstNonEmpty(strings.TrimSpace(event.EventID), "unknown"))
		r.logf(
			"webhooks serve: received event type=%s id=%s bytes=%d\n",
			safeType,
			safeID,
			len(payload),
		)

		enqueued, duplicate := r.enqueueUnseenEvent(event)
		if duplicate {
			r.logf("webhooks serve: ignored duplicate event id=%s\n", safeID)
			writeWebhookServeJSON(w, http.StatusOK, map[string]any{
				"accepted":  true,
				"duplicate": true,
			})
			return
		}
		if !enqueued {
			writeWebhookServeJSON(w, http.StatusServiceUnavailable, map[string]any{
				"error": "event queue full",
			})
			return
		}

		writeWebhookServeJSON(w, http.StatusAccepted, map[string]any{
			"accepted": true,
		})
	})
}

func (r *webhookServeRuntime) startWorkers(ctx context.Context) {
	eventQueue := r.eventQueue
	if eventQueue == nil {
		return
	}
	// Queued events were already answered 202 and will not be redelivered, so
	// shutdown drains them to completion; execTimeout still bounds each run.
	r.workerCtx = context.WithoutCancel(ctx)

	workerCount := r.workerCount
	if workerCount < 1 {
		workerCount = 1
	}
	r.workersWG.Add(workerCount)
	for i := 0; i < workerCount; i++ {
		go func(queue <-chan webhookServeEvent) {
			defer r.workersWG.Done()
			for event := range queue {
				r.processEvent(event)
			}
		}(eventQueue)
	}
}

func (r *webhookServeRuntime) stopWorkers() {
	r.queueMu.Lock()
	if r.eventQueue != nil {
		close(r.eventQueue)
		r.eventQueue = nil
	}
	r.queueMu.Unlock()
	r.workersWG.Wait()
}

func (r *webhookServeRuntime) enqueueEvent(event webhookServeEvent) bool {
	r.queueMu.RLock()
	defer r.queueMu.RUnlock()
	if r.eventQueue == nil {
		return false
	}
	select {
	case r.eventQueue <- event:
		return true
	default:
		return false
	}
}

// enqueueUnseenEvent enqueues the event unless signature checking is on and
// its signed payload ID was already enqueued, remembering the most recent IDs.
func (r *webhookServeRuntime) enqueueUnseenEvent(event webhookServeEvent) (enqueued, duplicate bool) {
	_, id := extractWebhookServeEventMetadata(nil, event.Payload)
	if r.secret == nil || id == "" {
		return r.enqueueEvent(event), false
	}
	return r.seen.Reserve(id, webhooksServeSeenEventLimit, func() bool {
		return r.enqueueEvent(event)
	})
}

func validWebhookSignature(secret, body []byte, header string) bool {
	digest, ok := strings.CutPrefix(strings.TrimSpace(header), webhooksServeSignaturePrefix)
	if !ok {
		return false
	}
	got, err := hex.DecodeString(digest)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

func (r *webhookServeRuntime) processEvent(event webhookServeEvent) {
	failed := false
	safeID := asc.SanitizeTerminalText(shared.FirstNonEmpty(strings.TrimSpace(event.EventID), "unknown"))
	if r.dir != "" {
		path, err := r.writeEventFile(event)
		if err != nil {
			failed = true
			r.logf("webhooks serve: failed to persist event id=%s: %s\n", safeID, asc.SanitizeTerminalText(err.Error()))
		} else {
			r.logf("webhooks serve: wrote event payload to %s\n", asc.SanitizeTerminalText(path))
		}
	}

	if r.execCommand != "" {
		baseCtx := r.workerCtx
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		execCtx := baseCtx
		cancel := func() {}
		if r.execTimeout > 0 {
			execCtx, cancel = context.WithTimeout(baseCtx, r.execTimeout)
		}
		err := runWebhookExecCommand(execCtx, r.execCommand, event.Payload, r.secretEnvName)
		cancel()
		if err != nil {
			failed = true
			r.logf("webhooks serve: exec failed for event id=%s: %s\n", safeID, asc.SanitizeTerminalText(err.Error()))
		}
	}
	if failed {
		r.forgetSeenEvent(event)
	}
}

// forgetSeenEvent lets a redelivery of an event that failed processing run again.
func (r *webhookServeRuntime) forgetSeenEvent(event webhookServeEvent) {
	_, id := extractWebhookServeEventMetadata(nil, event.Payload)
	r.seen.Forget(id)
}

func (r *webhookServeRuntime) logf(format string, args ...any) {
	r.stderrMu.Lock()
	defer r.stderrMu.Unlock()
	fmt.Fprintf(r.stderr, format, args...)
}

func (r *webhookServeRuntime) writeEventFile(event webhookServeEvent) (string, error) {
	fileIndex := atomic.AddUint64(&r.fileCounter, 1)
	fileName := fmt.Sprintf(
		"%s-%06d-%s.json",
		event.ReceivedAt.Format("20060102T150405.000000000Z"),
		fileIndex,
		sanitizeWebhookServeFilenameSegment(event.EventType),
	)
	outputPath := filepath.Join(r.dir, fileName)
	if _, err := r.writeFile(outputPath, bytes.NewReader(event.Payload)); err != nil {
		return "", err
	}
	return outputPath, nil
}

func prepareWebhookServeDirectory(d *shared.Deps, value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", nil
	}

	cleaned := filepath.Clean(trimmed)
	info, err := os.Lstat(d.OSPath(cleaned))
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("refusing to use symlink directory %q", cleaned)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("--dir must point to a directory: %q", cleaned)
		}
		return cleaned, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(d.OSPath(cleaned), 0o755); err != nil {
		return "", err
	}
	return cleaned, nil
}

func readWebhookServeBody(body io.ReadCloser, maxBodyBytes int64) ([]byte, error) {
	defer body.Close()

	limited := &io.LimitedReader{R: body, N: maxBodyBytes}
	raw, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if limited.N == 0 {
		var probe [1]byte
		n, probeErr := body.Read(probe[:])
		if n > 0 {
			return nil, errWebhookPayloadTooLarge
		}
		if probeErr != nil && !errors.Is(probeErr, io.EOF) {
			return nil, probeErr
		}
	}

	return raw, nil
}

func compactWebhookServeJSON(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty request body")
	}

	compact := bytes.NewBuffer(nil)
	if err := json.Compact(compact, trimmed); err != nil {
		return nil, err
	}
	return compact.Bytes(), nil
}

func extractWebhookServeEventMetadata(header http.Header, payload []byte) (string, string) {
	eventType := strings.TrimSpace(shared.FirstNonEmpty(
		header.Get("X-Apple-Event-Type"),
		header.Get("X-ASC-Event-Type"),
		header.Get("X-Apple-Notification-Type"),
	))
	eventID := strings.TrimSpace(shared.FirstNonEmpty(
		header.Get("X-Request-ID"),
		header.Get("X-Apple-Request-ID"),
		header.Get("X-Apple-Notification-ID"),
	))

	var obj map[string]any
	if err := json.Unmarshal(payload, &obj); err == nil {
		if eventType == "" {
			eventType = strings.TrimSpace(shared.FirstNonEmpty(
				stringValueAtPath(obj, "eventType"),
				stringValueAtPath(obj, "notificationType"),
				stringValueAtPath(obj, "type"),
				stringValueAtPath(obj, "data", "type"),
			))
		}
		if eventID == "" {
			eventID = strings.TrimSpace(shared.FirstNonEmpty(
				stringValueAtPath(obj, "id"),
				stringValueAtPath(obj, "notificationId"),
				stringValueAtPath(obj, "data", "id"),
			))
		}
	}

	return eventType, eventID
}

func runWebhookExecCommand(ctx context.Context, command string, payload []byte, extraStripKeys ...string) error {
	cmd := webhookExecCommand(ctx, command)
	workflow.ConfigureProcessTree(cmd)
	cmd.Env = shared.SanitizedExecEnvironment(extraStripKeys...)
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Stdout = io.Discard
	cmd.WaitDelay = webhooksServeExecWaitDelay

	stderr := shared.NewLimitedOutputBuffer(webhooksServeMaxExecStderrBytes)
	cmd.Stderr = stderr
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil {
		// The command exited successfully and left a background process holding
		// its output. Reporting that as a failure would run it again.
		return nil
	}
	if err != nil {
		if message := stderr.String(); message != "" {
			return fmt.Errorf("%w: %s", err, message)
		}
		return err
	}

	return nil
}

func writeWebhookServeJSON(w http.ResponseWriter, status int, payload map[string]any) {
	body, err := json.Marshal(payload)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func stringValueAtPath(root map[string]any, path ...string) string {
	current := any(root)
	for _, key := range path {
		m, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		next, ok := m[key]
		if !ok {
			return ""
		}
		current = next
	}

	value, ok := current.(string)
	if !ok {
		return ""
	}
	return value
}

func sanitizeWebhookServeFilenameSegment(value string) string {
	trimmed := strings.TrimSpace(strings.ToLower(value))
	if trimmed == "" {
		return "event"
	}

	var b strings.Builder
	for _, r := range trimmed {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}

	result := strings.Trim(b.String(), "_")
	if result == "" {
		return "event"
	}
	if len(result) > 48 {
		return result[:48]
	}
	return result
}

func isLoopbackWebhookBindHost(host string) bool {
	normalized := strings.TrimSpace(host)
	if normalized == "" {
		return false
	}
	if strings.EqualFold(normalized, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(normalized, "[]"))
	return ip != nil && ip.IsLoopback()
}
