package shared

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

// IO holds the streams a command reads and writes, and whether its stdin,
// stdout and stderr are terminals. When In is the process stdin, whether it is
// a terminal is checked again on the stdin in use when it is read.
type IO struct {
	In        io.Reader
	Out       io.Writer
	ErrOut    io.Writer
	StdinTTY  bool
	StdoutTTY bool
	StderrTTY bool

	operatorStderr   io.Writer
	quietDiagnostics bool
}

// Deps holds what a command takes from the process: its App Store Connect
// client, its streams, the clock, the request and upload timeouts, and the
// timeout settings a command reads with a default of its own. After is the
// timer a command waits on, as time.After. Getwd is the working directory a
// command reads explicitly, as os.Getwd; relative paths a command passes to
// the operating system or to filepath.Abs still resolve against the process
// directory. HTTPTransport is the transport of the clients a command builds
// for services other than the App Store Connect API. ClientWithTimeout
// returns an App Store Connect client whose HTTP timeout is the given
// duration, for commands whose single requests may run longer than the
// request timeout.
type Deps struct {
	Client         func() (*asc.Client, error)
	IO             *IO
	Now            func() time.Time
	Timeout        func(context.Context) (context.Context, context.CancelFunc)
	UploadTimeout  func(context.Context) (context.Context, context.CancelFunc)
	ResolveTimeout func(setting TimeoutSetting, defaultTimeout time.Duration) time.Duration

	After func(time.Duration) <-chan time.Time

	Getwd func() (string, error)

	// LookupEnv reads the environment variables a command takes as input,
	// such as ASC_APP_ID, as os.LookupEnv. Credentials, the profile and the
	// config are still read from the process environment. nil reads as an
	// empty environment, so a test that does not care about the environment
	// need not set it and never sees the process environment.
	LookupEnv func(string) (string, bool)

	HTTPTransport func() http.RoundTripper

	ClientWithTimeout func(time.Duration) (*asc.Client, error)

	// typedFlagValues holds the @env:, @file: and @@ text typed for each flag
	// whose value was resolved before parsing.
	typedFlagValues map[*flag.Flag]string

	// typedLimit is the --limit typed for the command that runs, or 0.
	typedLimit int
}

// DefaultDeps returns the dependencies of a normal run: the shared client
// factory, the process streams, the system clock and timers, the timeouts
// from the environment and the config file, the process working directory,
// and the process HTTP transport.
func DefaultDeps() *Deps {
	return &Deps{
		Client: GetASCClient,
		IO: &IO{
			In:        processStdin{},
			Out:       processStdout{},
			ErrOut:    processStderr{},
			StdinTTY:  isTerminal(int(os.Stdin.Fd())),
			StdoutTTY: isTerminal(int(os.Stdout.Fd())),
			StderrTTY: isTerminal(int(os.Stderr.Fd())),
		},
		Now:            time.Now,
		Timeout:        ContextWithTimeout,
		UploadTimeout:  ContextWithUploadTimeout,
		ResolveTimeout: ResolveTimeoutSetting,

		After: time.After,

		Getwd: os.Getwd,

		LookupEnv: os.LookupEnv,

		HTTPTransport: processHTTPTransport,

		ClientWithTimeout: GetASCClientWithTimeout,
	}
}

// processHTTPTransport returns http.DefaultTransport when a client is built,
// the transport an http.Client without one sends through.
func processHTTPTransport() http.RoundTripper {
	return http.DefaultTransport
}

// stdinTerminal reports whether s.In is a terminal. The process stdin reader
// reads whatever os.Stdin is when it is called, so its terminal state is taken
// from that stream at the same moment, as the package functions do.
func (s *IO) stdinTerminal() bool {
	in := s.In
	if cancelable, ok := in.(*cancelableReader); ok {
		in = cancelable.Reader
	}
	if _, ok := in.(processStdin); ok {
		return isTerminal(int(os.Stdin.Fd()))
	}
	return s.StdinTTY
}

// cancelableReader ends a blocked read when ctx is canceled. Reads go through
// its own buffer, because an abandoned read may still write to it.
type cancelableReader struct {
	io.Reader
	ctx    context.Context
	buffer []byte
}

// CancelStdinWith makes reads from s.In return ctx's error once ctx is
// canceled.
func (s *IO) CancelStdinWith(ctx context.Context) {
	if s.In != nil {
		s.In = &cancelableReader{Reader: s.In, ctx: ctx, buffer: make([]byte, 64<<10)}
	}
}

func (r *cancelableReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	type result struct {
		n   int
		err error
	}
	buffer := r.buffer[:min(len(p), len(r.buffer))]
	done := make(chan result, 1)
	go func() {
		n, err := r.Reader.Read(buffer)
		done <- result{n, err}
	}()
	select {
	case <-r.ctx.Done():
		if r.interrupt() {
			<-done
			if deadline, ok := r.Reader.(readDeadliner); ok {
				_ = deadline.SetReadDeadline(time.Time{})
			}
		}
		return 0, r.ctx.Err()
	case read := <-done:
		return copy(p, buffer[:read.n]), read.err
	}
}

type readDeadliner interface{ SetReadDeadline(time.Time) error }

// interrupt ends the blocked read and reports whether it could. The operating
// system cannot interrupt a read from an inherited pipe or terminal, so that
// read is abandoned.
func (r *cancelableReader) interrupt() bool {
	switch reader := r.Reader.(type) {
	case readDeadliner:
		return reader.SetReadDeadline(time.Now()) == nil
	case *io.PipeReader:
		return reader.Close() == nil
	}
	return false
}

// StdinTerminal reports whether the stdin a command reads is a terminal.
func (s *IO) StdinTerminal() bool {
	return s.stdinTerminal()
}

// ChildStderr returns the stream a child process writes its stderr to: the
// process stderr file itself when s.ErrOut writes to it, so a terminal stays a
// terminal for the commands the child runs, and s.ErrOut otherwise, which then
// receives the child's output through a pipe.
func (s *IO) ChildStderr() io.Writer {
	stderr := s.OperatorStderr()
	if _, ok := stderr.(processStderr); ok {
		return os.Stderr
	}
	return stderr
}

// OperatorStderr preserves instructions that need a person's attention.
func (s *IO) OperatorStderr() io.Writer {
	if s.operatorStderr != nil {
		return s.operatorStderr
	}
	return s.ErrOut
}

// WithQuietDiagnostics discards CLI diagnostics while retaining operator and child output.
func (s *IO) WithQuietDiagnostics() *IO {
	streams := *s
	streams.operatorStderr = s.OperatorStderr()
	streams.ErrOut = io.Discard
	streams.quietDiagnostics = true
	return &streams
}

// The process streams are resolved on each call, so a command built before
// os.Stdin, os.Stdout or os.Stderr is replaced uses the replacement.
type (
	processStdin  struct{}
	processStdout struct{}
	processStderr struct{}
)

func (processStdin) Read(p []byte) (int, error) { return os.Stdin.Read(p) }

func (processStdin) SetReadDeadline(t time.Time) error { return os.Stdin.SetReadDeadline(t) }

func (processStdout) Write(p []byte) (int, error) { return os.Stdout.Write(p) }

func (processStderr) Write(p []byte) (int, error) { return os.Stderr.Write(p) }

// DownloadTimeout bounds a streamed download, including the body copy. Client
// and request timeouts also cover that copy, so the short request budget aborts
// a large report mid-transfer. Downloads use d's upload budget.
func (d *Deps) DownloadTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	downloadCtx, cancel := d.UploadTimeout(ctx)
	return asc.WithDownloadDeadline(downloadCtx), cancel
}

// ResolvedTimeout is ContextWithResolvedTimeout on d.
func (d *Deps) ResolvedTimeout(ctx context.Context, defaultTimeout time.Duration) (context.Context, context.CancelFunc) {
	return withTimeoutContext(ctx, d.ResolveTimeout(RequestTimeoutSetting, defaultTimeout))
}

// ResolvedUploadTimeout returns a context bounded by ASC_UPLOAD_TIMEOUT when
// configured, or by defaultTimeout otherwise.
func (d *Deps) ResolvedUploadTimeout(ctx context.Context, defaultTimeout time.Duration) (context.Context, context.CancelFunc) {
	return withTimeoutContext(ctx, d.ResolveTimeout(UploadTimeoutSetting, defaultTimeout))
}

// MediaUploadTimeout bounds one media file's upload and processing wait by
// ASC_UPLOAD_TIMEOUT, or by MediaUploadTimeoutForWork when it is unset.
func (d *Deps) MediaUploadTimeout(ctx context.Context, bytes int64) (context.Context, context.CancelFunc) {
	return d.ResolvedUploadTimeout(ctx, MediaUploadTimeoutForWork(1, bytes))
}

// AvailabilityTimeout returns the request context for availability updates on
// d: all-territories updates fan out one PATCH per territory, so they get the
// longer bulk timeout.
func (d *Deps) AvailabilityTimeout(ctx context.Context, allTerritories bool) (context.Context, context.CancelFunc) {
	if allTerritories {
		return d.ResolvedTimeout(ctx, bulkAvailabilityTimeout)
	}
	return d.Timeout(ctx)
}

// NewFlagSet returns a flag set that writes usage and parse errors to d's
// stderr.
func (d *Deps) NewFlagSet(name string, errorHandling flag.ErrorHandling) *flag.FlagSet {
	fs := flag.NewFlagSet(name, errorHandling)
	fs.SetOutput(d.IO.ErrOut)
	return fs
}

// BindOutputFlags registers --output and --pretty. Unless ASC_DEFAULT_OUTPUT
// or a CI environment decides otherwise, --output defaults to table when d's
// stdout is a terminal and to json when it is not.
func (d *Deps) BindOutputFlags(fs *flag.FlagSet) OutputFlags {
	output := BindOutputFlagsWith(fs, "output", d.DefaultOutputFormat(), "Output format: json, table, markdown")
	fs.Lookup("output").Value.(*validatedOutputValue).defaultKind = "dynamic"
	return output
}

// limitTypedIn returns the --limit typed for a command, or 0.
func limitTypedIn(fs *flag.FlagSet) int {
	limit := 0
	if fs != nil {
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "limit" {
				limit, _ = strconv.Atoi(f.Value.String())
			}
		})
	}
	return limit
}

// DefaultOutputFormat returns the default output format for CLI commands.
// It checks ASC_DEFAULT_OUTPUT first and reports an invalid value to d's stderr.
// When unset, an interactive stdout defaults to table output while CI and
// non-interactive contexts default to JSON. Valid ASC_DEFAULT_OUTPUT values are
// "json", "table", "markdown", and "md".
func (d *Deps) DefaultOutputFormat() string {
	return defaultOutputFormatFor(d.IO.StdoutTTY, d.IO.ErrOut)
}

// PrintOutput writes data to d's stdout in the given format, and the notice
// that more pages exist to d's stderr.
func (d *Deps) PrintOutput(data any, format string, pretty bool) error {
	if err := printOutputTo(d.IO.Out, d.IO.ErrOut, data, format, pretty); err != nil {
		return err
	}
	warnMorePages(d.IO.ErrOut, data, d.typedLimit)
	return nil
}

// PrintOutputWithRenderers writes data as JSON to d's stdout, or calls the
// table or markdown renderer for those formats, then writes the more-pages
// notice to d's stderr. The renderers must write to d.IO.Out themselves.
func (d *Deps) PrintOutputWithRenderers(data any, format string, pretty bool, tableRenderer, markdownRenderer func() error) error {
	if err := printOutputWithRenderersTo(d.IO.Out, d.IO.ErrOut, data, format, pretty, tableRenderer, markdownRenderer); err != nil {
		return err
	}
	warnMorePages(d.IO.ErrOut, data, d.typedLimit)
	return nil
}

// PrintOutputRows prints data to d's stdout as JSON, or as one table of
// headers and rows.
func (d *Deps) PrintOutputRows(data any, format string, pretty bool, headers []string, rows [][]string) error {
	if err := printOutputRowsTo(d.IO.Out, d.IO.ErrOut, data, format, pretty, headers, rows); err != nil {
		return err
	}
	warnMorePages(d.IO.ErrOut, data, d.typedLimit)
	return nil
}

// RenderSection renders a titled section as markdown or table output on d's
// stdout, with the title bold when d's stderr is a terminal.
func (d *Deps) RenderSection(title string, headers []string, rows [][]string, markdown bool) {
	renderSectionTo(d.IO.Out, d.IO.StderrTTY, title, headers, rows, markdown)
}

// PrintStreamPage writes a single page of data as a JSON line to d's stdout.
// Used with --stream --paginate to emit results page-by-page as NDJSON
// instead of buffering all pages in memory.
func (d *Deps) PrintStreamPage(data any) error {
	return asc.PrintJSONTo(d.IO.Out, data)
}

// PrintResolvedPrices renders resolved price rows on d's stdout and stderr
// without registering global raw renderers.
func (d *Deps) PrintResolvedPrices(result *ResolvedPricesResult, format string, pretty bool) error {
	return printResolvedPricesTo(d.IO.Out, d.IO.ErrOut, result, format, pretty)
}

// RenderLocalizationUploadResult renders both the batch summary and per-locale
// details on d's stdout so interactive output includes retry artifact
// information.
func (d *Deps) RenderLocalizationUploadResult(result *asc.LocalizationUploadResult, markdown bool) error {
	return renderLocalizationUploadResultTo(d.IO.Out, result, markdown)
}

// PrintHint writes a "Hint:" line to d's stderr after an "Error:" line the
// command already printed. An empty hint prints nothing.
func (d *Deps) PrintHint(hint string) {
	if d == nil || d.IO == nil || d.IO.ErrOut == nil || hint == "" {
		return
	}
	fmt.Fprintf(d.IO.ErrOut, "Hint: %s\n", hint)
}

// WithUsageHint prints hint as a "Hint:" line and attaches it as err's JSON
// recovery hint, so text and JSON output name the same next step.
func (d *Deps) WithUsageHint(err error, hint JSONHint) error {
	d.PrintHint(string(hint))
	return WithJSONRecoveryHint(err, hint)
}

// UsageError is UsageError with the "Error:" line written to d's stderr.
func (d *Deps) UsageError(message string) error {
	return usageErrorTo(d.IO.ErrOut, message)
}

// UsageErr is UsageErr with the "Error:" line written to d's stderr.
func (d *Deps) UsageErr(err error) error {
	return usageErrTo(d.IO.ErrOut, err.Error(), err)
}

// UsageErrorf is UsageErrorf with the "Error:" line written to d's stderr.
func (d *Deps) UsageErrorf(format string, args ...any) error {
	return d.UsageError(fmt.Sprintf(format, args...))
}

// InvalidUsageError is InvalidUsageError with the "Error:" line written to
// d's stderr.
func (d *Deps) InvalidUsageError(message string) error {
	return invalidUsageErrorTo(d.IO.ErrOut, message)
}

// InvalidUsageErrorf is InvalidUsageErrorf with the "Error:" line written to
// d's stderr.
func (d *Deps) InvalidUsageErrorf(format string, args ...any) error {
	return invalidUsageErrorfTo(d.IO.ErrOut, format, args...)
}

// MissingUsageError is MissingUsageError with the "Error:" line written to
// d's stderr.
func (d *Deps) MissingUsageError(message string) error {
	return missingUsageErrorTo(d.IO.ErrOut, message)
}

// MissingUsageErrorf is MissingUsageErrorf with the "Error:" line written to
// d's stderr.
func (d *Deps) MissingUsageErrorf(format string, args ...any) error {
	return missingUsageErrorfTo(d.IO.ErrOut, format, args...)
}

// InvalidInputError reports input that was passed correctly on the command
// line but whose content is refused, such as a private key file with open
// permissions or a malformed key file. Like UsageError it writes the "Error:"
// line to d's stderr and maps to the usage exit code 2, with the invalid value
// kind. Unlike UsageError it does not wrap flag.ErrHelp, so the
// command's usage page is not printed after a message that already names the
// problem and, where the caller adds them, the commands that fix it.
func (d *Deps) InvalidInputError(message string) error {
	trimmed := strings.TrimSpace(SanitizeTerminal(message))
	if trimmed != "" {
		fmt.Fprintf(d.IO.ErrOut, "Error: %s\n", trimmed)
	}
	return NewReportedUsageError(UsageErrorInvalidValue, trimmed)
}

// InvalidInputErrorf is InvalidInputError with a formatted message.
func (d *Deps) InvalidInputErrorf(format string, args ...any) error {
	return d.InvalidInputError(fmt.Sprintf(format, args...))
}

// RequiredFlag is RequiredFlag with the "Error:" line written to d's stderr.
func (d *Deps) RequiredFlag(name string) error {
	return requiredFlagTo(d.IO.ErrOut, name)
}

// RequiredFlagError is RequiredFlagError with the "Error:" line written to d's
// stderr.
func (d *Deps) RequiredFlagError(name, message string) error {
	return requiredFlagErrorTo(d.IO.ErrOut, name, message)
}

// ConfirmWithoutSubmitError reports --confirm on a command where it only
// confirms --submit. next says how to go on; a dry run needs no --confirm.
func (d *Deps) ConfirmWithoutSubmitError(dryRun bool, next JSONHint) error {
	if dryRun {
		next = "Leave out --confirm: a --dry-run needs none."
	}
	return WithDiagnostic(WithJSONRecoveryHint(d.InvalidUsageError("--confirm requires --submit. "+string(next)), next), DiagnosticInvalidInput, "--confirm")
}

// UpdateFlagRequired reports an update command run without any of its update
// flags. It prints "Error: at least one update flag is required (--a, --b)" to
// d's stderr and returns MissingRequiredUsageError.
//
// updateFlags are the variables the command's flags in fs are bound to (the
// pointers fs.String and friends return, or the flag.Value passed to fs.Var),
// the same ones the command checks. The message names their flags in the order
// given, so it always matches the flags the command has. A variable that no
// flag in fs is bound to is a programming error and panics, as redefining a
// flag does in the flag package.
func (d *Deps) UpdateFlagRequired(fs *flag.FlagSet, updateFlags ...any) error {
	return updateFlagRequiredTo(d.IO.ErrOut, fs, updateFlags...)
}

// WarnEmptyUpdateFlags writes a warning to d's stderr for each named flag that
// was passed with an empty value, because an empty value updates nothing.
// clearAdvice says how to clear the fields that can be cleared, by flag name.
func (d *Deps) WarnEmptyUpdateFlags(fs *flag.FlagSet, clearAdvice map[string]string, names ...string) {
	for _, name := range names {
		if !FlagProvided(fs, name) || fs.Lookup(name).Value.String() != "" {
			continue
		}
		message := "Warning: --" + name + " is empty, so that field is left unchanged"
		if advice := clearAdvice[name]; advice != "" {
			message += "; " + advice
		}
		fmt.Fprintln(d.IO.ErrOut, message)
	}
}

// RejectNextFlagConflicts rejects explicitly provided query flags when --next
// supplies the complete continuation request, including its query string. The
// "Error:" line goes to d's stderr.
func (d *Deps) RejectNextFlagConflicts(fs *flag.FlagSet, next, command string, names ...string) error {
	return rejectNextFlagConflicts(d.IO.ErrOut, fs, next, command, names...)
}
