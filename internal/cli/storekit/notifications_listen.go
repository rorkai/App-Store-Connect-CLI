package storekit

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	storekitapi "github.com/rudrankriyam/App-Store-Connect-CLI/internal/storekit"
)

const (
	notificationsListenExecTimeout        = 30 * time.Second
	notificationsListenSeenLimit          = 16384
	notificationsListenMaxConcurrentExec  = 4
	notificationsListenMaxExecStderrBytes = 64 << 10
	notificationsListenExecWaitDelay      = 5 * time.Second
)

var notificationExecCommand = func(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", command)
}

func notificationsListenCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("storekit notifications listen", flag.ExitOnError)
	host := fs.String("host", "127.0.0.1", "Host to bind the local notification receiver")
	allowRemote := fs.Bool("allow-remote", false, "Allow binding to non-loopback hosts")
	port := fs.Int("port", 8787, "Port to bind the local notification receiver (0-65535)")
	execCommand := fs.String("exec", "", "Optional command to run per notification (decoded JSON is piped on stdin; asc credential environment variables are not passed)")
	noVerify := fs.Bool("no-verify", false, "Decode WITHOUT verifying Apple's signature and certificate chain")
	bundleID := fs.String("bundle-id", "", "Reject notifications whose bundleId differs")
	environment := fs.String("environment", "", "Reject notifications from another environment: production or sandbox")
	return documentedLeafCommand(d, "listen", "asc storekit notifications listen [--port N] [flags]",
		"Receive, verify, and decode App Store Server Notifications V2 locally.",
		`Run a local HTTP receiver for App Store Server Notifications V2. Each POSTed
{"signedPayload": ...} body is verified and decoded as by
"asc storekit notifications decode", and printed to stdout as one JSON line.
Notifications that fail verification get HTTP 400 and are reported on stderr.

Verification proves Apple signed a notification, not that it is for your app.
Set --bundle-id (and --environment) to answer 400 to notifications for any
other app or environment without printing them or running --exec.

--exec runs a shell command per verified notification with the decoded JSON on
stdin. The receiver answers 200 only after the line is printed and the command
succeeds, so the App Store retries notifications that could not be printed or
whose command fails or times out (30s).

Security note:
  The default host is loopback-only; binding to other hosts requires
  --allow-remote. Requests from web browsers get 403. Expose it through a
  tunnel only with verification on.

Examples:
  asc storekit notifications listen --port 8787
  asc storekit notifications listen --port 8787 --bundle-id com.example.app --environment production --exec "./scripts/on-notification.sh"
  asc storekit notifications listen --port 8787 --no-verify`, fs,
		func(ctx context.Context, args []string) error {
			bindHost := strings.TrimSpace(*host)
			if bindHost == "" {
				return d.RequiredFlag("--host")
			}
			if !*allowRemote && !isLoopbackHost(bindHost) {
				return d.MissingUsageErrorf("binding to non-loopback host %q requires --allow-remote", bindHost)
			}
			if *noVerify && strings.TrimSpace(*execCommand) != "" && !isLoopbackHost(bindHost) {
				return d.InvalidUsageErrorf("--no-verify with --exec requires a loopback host, not %q", bindHost)
			}
			if *port < 0 || *port > 65535 {
				return d.InvalidUsageError("--port must be between 0 and 65535")
			}
			for _, name := range []string{"bundle-id", "environment"} {
				if shared.FlagProvided(fs, name) && strings.TrimSpace(fs.Lookup(name).Value.String()) == "" {
					return d.InvalidUsageErrorf("--%s must not be empty", name)
				}
			}
			var wantEnvironment storekitapi.Environment
			if strings.TrimSpace(*environment) != "" {
				parsed, err := storekitapi.ParseEnvironment(*environment)
				if err != nil {
					return d.UsageErr(&shared.InvalidFlagValueError{Flag: "--environment", Allowed: []string{string(storekitapi.Production), string(storekitapi.Sandbox)}})
				}
				wantEnvironment = parsed
			}
			listener, err := net.Listen("tcp", net.JoinHostPort(bindHost, strconv.Itoa(*port)))
			if err != nil {
				return fmt.Errorf("storekit notifications listen: %w", err)
			}
			defer listener.Close()

			var roots *x509.CertPool
			if !*noVerify {
				roots = storekitapi.AppleRootCertPool()
			}
			receiver := &notificationReceiver{
				out: d.IO.Out, errOut: d.IO.ErrOut, now: d.Now, roots: roots,
				execCommand: strings.TrimSpace(*execCommand), execTimeout: notificationsListenExecTimeout,
				bundleID: strings.TrimSpace(*bundleID), environment: wantEnvironment,
				execSem: make(chan struct{}, notificationsListenMaxConcurrentExec),
			}
			// Commands run in a process group of their own, which an interrupt in
			// the terminal does not reach, so they are stopped here.
			requestCtx, stopCommands := context.WithCancel(context.Background())
			defer stopCommands()
			server := &http.Server{
				Handler:           receiver,
				BaseContext:       func(net.Listener) context.Context { return requestCtx },
				ReadHeaderTimeout: 5 * time.Second,
				ReadTimeout:       15 * time.Second,
				IdleTimeout:       60 * time.Second,
			}
			fmt.Fprintf(d.IO.ErrOut, "Listening for App Store Server Notifications on http://%s\n", listener.Addr())
			if roots == nil {
				fmt.Fprintln(d.IO.ErrOut, "Warning: decoded JWS payloads are not signature-verified")
			}
			serveErr := make(chan error, 1)
			go func() { serveErr <- server.Serve(listener) }()
			select {
			case err := <-serveErr:
				return fmt.Errorf("storekit notifications listen: %w", err)
			case <-ctx.Done():
				// A second interrupt ends the wait for running commands.
				interruptCtx, stopInterrupt := shared.NotifyTerminationContext(context.Background())
				defer stopInterrupt()
				shutdownCtx, cancel := context.WithTimeout(interruptCtx, 5*time.Second)
				defer cancel()
				if server.Shutdown(shutdownCtx) != nil {
					stopCommands()
					stoppedCtx, cancelStopped := context.WithTimeout(context.Background(), 2*notificationsListenExecWaitDelay)
					defer cancelStopped()
					_ = server.Shutdown(stoppedCtx)
				}
				if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
					return fmt.Errorf("storekit notifications listen: %w", err)
				}
				return nil
			}
		})
}

type notificationReceiver struct {
	mu                 sync.Mutex
	out, errOut        io.Writer
	halfLine           bool // a failed write left part of a line in out
	now                func() time.Time
	roots              *x509.CertPool
	decodeNotification func(signedPayload string, roots *x509.CertPool, now time.Time) (*asc.StoreKitNotification, error)
	execCommand        string
	execTimeout        time.Duration
	bundleID           string
	environment        storekitapi.Environment
	pending            shared.RecentIDSet // being printed or handled by the command
	done               shared.RecentIDSet // answered with 200
	execSemOnce        sync.Once
	execSem            chan struct{}
}

func (r *notificationReceiver) execSemaphore() chan struct{} {
	r.execSemOnce.Do(func() {
		if r.execSem == nil {
			r.execSem = make(chan struct{}, notificationsListenMaxConcurrentExec)
		}
	})
	return r.execSem
}

func (r *notificationReceiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if shared.RefuseBrowserRequest(w, req) {
		r.logf("storekit notifications listen: rejected request from a web browser\n")
		return
	}
	if req.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxSignedPayloadBytes))
	if err != nil {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	token, err := signedPayloadToken(string(body))
	if err == nil && !strings.HasPrefix(strings.TrimSpace(string(body)), "{") {
		err = fmt.Errorf("request body must be JSON with a signedPayload")
	}
	if err != nil {
		r.logf("storekit notifications listen: rejected request: %s\n", asc.SanitizeTerminalText(err.Error()))
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	decodeFn := r.decodeNotification
	if decodeFn == nil {
		decodeFn = storekitapi.DecodeNotification
	}
	notification, err := decodeFn(token, r.roots, r.now())
	if err != nil {
		r.logf("storekit notifications listen: rejected notification: %s\n", asc.SanitizeTerminalText(err.Error()))
		http.Error(w, "notification failed verification", http.StatusBadRequest)
		return
	}
	safeUUID := asc.SanitizeTerminalText(notification.NotificationUUID)
	if r.bundleID != "" && notification.BundleID != r.bundleID {
		r.logf("storekit notifications listen: rejected notification %s: bundleId %q is not %q\n", safeUUID, asc.SanitizeTerminalText(notification.BundleID), asc.SanitizeTerminalText(r.bundleID))
		http.Error(w, "notification is for another app", http.StatusBadRequest)
		return
	}
	if r.environment != "" && !strings.EqualFold(notification.Environment, string(r.environment)) {
		r.logf("storekit notifications listen: rejected notification %s: environment %q is not %q\n", safeUUID, asc.SanitizeTerminalText(notification.Environment), r.environment)
		http.Error(w, "notification is for another environment", http.StatusBadRequest)
		return
	}
	trackReplay := r.roots != nil && notification.NotificationUUID != ""
	if trackReplay {
		_, duplicate := r.pending.Reserve(notification.NotificationUUID, 0, nil)
		if !duplicate {
			defer r.pending.Forget(notification.NotificationUUID)
		}
		if r.done.Contains(notification.NotificationUUID) {
			w.WriteHeader(http.StatusOK)
			return
		}
		if duplicate {
			http.Error(w, "notification is still being processed", http.StatusServiceUnavailable)
			return
		}
	}
	line, err := json.Marshal(notification)
	if err != nil {
		http.Error(w, "encode notification", http.StatusInternalServerError)
		return
	}
	r.mu.Lock()
	var written int
	if r.halfLine {
		_, err = io.WriteString(r.out, "\n")
		r.halfLine = err != nil
	}
	if err == nil {
		written, err = fmt.Fprintf(r.out, "%s\n", line)
		r.halfLine = err != nil && written > 0
	}
	r.mu.Unlock()
	if err != nil {
		r.logf("storekit notifications listen: could not print notification %s: %s\n", safeUUID, asc.SanitizeTerminalText(err.Error()))
		http.Error(w, "write notification", http.StatusInternalServerError)
		return
	}
	if r.execCommand != "" {
		sem := r.execSemaphore()
		select {
		case sem <- struct{}{}:
		case <-req.Context().Done():
			http.Error(w, "request canceled", http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(req.Context(), r.execTimeout)
		err := runNotificationExec(ctx, r.execCommand, line)
		cancel()
		<-sem
		if err != nil {
			r.logf("storekit notifications listen: exec failed for notification %s: %s\n", safeUUID, asc.SanitizeTerminalText(err.Error()))
			http.Error(w, "exec failed", http.StatusInternalServerError)
			return
		}
	}
	if trackReplay {
		r.done.Reserve(notification.NotificationUUID, notificationsListenSeenLimit, nil)
	}
	w.WriteHeader(http.StatusOK)
}

func (r *notificationReceiver) logf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(r.errOut, format, args...)
}

func runNotificationExec(ctx context.Context, command string, payload []byte) error {
	cmd := notificationExecCommand(ctx, command)
	cmd.Env = shared.SanitizedExecEnvironment()
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Stdout = io.Discard
	cmd.WaitDelay = notificationsListenExecWaitDelay
	shared.StopProcessTreeOnCancel(cmd)
	stderr := shared.NewLimitedOutputBuffer(notificationsListenMaxExecStderrBytes)
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if message := stderr.String(); message != "" {
			return fmt.Errorf("%w: %s", err, message)
		}
		return err
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}
