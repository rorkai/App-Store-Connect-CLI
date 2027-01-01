package shared

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/config"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

// ResolveVendorNumber resolves the vendor number for reports: value, then
// ASC_VENDOR_NUMBER or ASC_ANALYTICS_VENDOR_NUMBER read through d, then the
// config file.
func (d *Deps) ResolveVendorNumber(value string) string {
	if strings.TrimSpace(value) != "" {
		return strings.TrimSpace(value)
	}
	vendorEnv, vendorSet := d.lookupEnv("ASC_VENDOR_NUMBER")
	analyticsEnv, analyticsSet := d.lookupEnv("ASC_ANALYTICS_VENDOR_NUMBER")
	if vendorSet || analyticsSet {
		if env := strings.TrimSpace(vendorEnv); env != "" {
			return env
		}
		if env := strings.TrimSpace(analyticsEnv); env != "" {
			return env
		}
		return ""
	}
	cfg, err := config.Load()
	if err != nil {
		return ""
	}
	if value := strings.TrimSpace(cfg.VendorNumber); value != "" {
		return value
	}
	return strings.TrimSpace(cfg.AnalyticsVendorNumber)
}

// VendorNumberSourcesHint lists every source ResolveVendorNumber reads.
const VendorNumberSourcesHint = `Pass --vendor VENDOR_NUMBER, set ASC_VENDOR_NUMBER (or ASC_ANALYTICS_VENDOR_NUMBER), or add "vendor_number": "VENDOR_NUMBER" (or "analytics_vendor_number") to the config file asc reads (ASC_CONFIG_PATH, else .asc/config.json in this or a parent directory, else ~/.asc/config.json). The App Store Connect API cannot look it up: find it below the legal entity name in the Reports section of App Store Connect.`

// VendorNumberRequired prints the missing vendor number error with every
// source it can come from and returns MissingRequiredUsageError("--vendor").
func (d *Deps) VendorNumberRequired() error {
	fmt.Fprintln(d.IO.ErrOut, "Error: --vendor is required. "+VendorNumberSourcesHint)
	return MissingRequiredUsageError("--vendor")
}

// ResolveReportOutputPaths returns compressed/decompressed paths for reports.
func ResolveReportOutputPaths(outputPath, defaultCompressed, decompressedExt string, decompress bool) (string, string) {
	compressed := strings.TrimSpace(outputPath)
	if compressed == "" {
		compressed = defaultCompressed
	}
	if !decompress {
		return compressed, ""
	}
	if before, ok := strings.CutSuffix(compressed, ".gz"); ok {
		return compressed, before
	}
	if strings.HasSuffix(compressed, decompressedExt) {
		return compressed + ".gz", compressed
	}
	return compressed, compressed + decompressedExt
}

func WithDownloadTimeoutHint(parent, download context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) && errors.Is(download.Err(), context.DeadlineExceeded) && parent.Err() == nil {
		const hint = "Increase ASC_UPLOAD_TIMEOUT to allow more time for the download."
		return WithRecoveryHints(err, hint, hint)
	}
	return err
}

// CheckReportOutputsAvailable refuses a report download before any request
// when one of paths already exists, so a rerun does not fetch the report again
// only to fail on the file it left behind. Empty paths are skipped.
func (d *Deps) CheckReportOutputsAvailable(paths ...string) error {
	for _, path := range paths {
		if path == "" {
			continue
		}
		absolute, err := d.Abs(path)
		if err != nil {
			return fmt.Errorf("resolve output path: %w", err)
		}
		if _, err := os.Lstat(absolute); err != nil {
			continue
		}
		const hint = "The report was not downloaded again. Pass a new file path to --output, or move the existing file away and rerun."
		err = &HintedError{
			Err:  NewValidationError(fmt.Errorf("output file already exists: %q", path)),
			Hint: hint,
		}
		return WithDiagnostic(WithJSONRecoveryHint(err, hint), DiagnosticResourceConflict, "--output")
	}
	return nil
}

func (d *Deps) DownloadReportToFile(ctx context.Context, path string, fetch func(context.Context, *asc.Client) (*asc.ReportDownload, error)) (int64, error) {
	client, err := d.ReportClient()
	if err != nil {
		return 0, err
	}
	return d.DownloadReport(ctx, func(requestCtx context.Context) (*asc.ReportDownload, error) {
		return fetch(requestCtx, client)
	}, func(reader io.Reader) (int64, error) {
		return d.WriteReportToFile(path, reader)
	})
}

// ReportClient returns a client whose request timeout leaves the transfer of a
// report body to DownloadReport.
func (d *Deps) ReportClient() (*asc.Client, error) {
	return d.ClientWithTimeout(d.ResolveTimeout(RequestTimeoutSetting, d.ResolveTimeout(UploadTimeoutSetting, asc.DefaultUploadTimeout)))
}

// DownloadReport passes the body that fetch opens to write, within one
// download timeout, and returns the bytes written.
func (d *Deps) DownloadReport(ctx context.Context, fetch func(context.Context) (*asc.ReportDownload, error), write func(io.Reader) (int64, error)) (int64, error) {
	requestCtx, cancel := ContextWithTimeoutDuration(ctx, d.ResolveTimeout(UploadTimeoutSetting, asc.DefaultUploadTimeout))
	defer cancel()

	download, err := fetch(requestCtx)
	if err != nil {
		return 0, WithDownloadTimeoutHint(ctx, requestCtx, fmt.Errorf("failed to download report: %w", err))
	}
	defer download.Body.Close()

	body, err := RequireReportBody(download.Body)
	if err != nil {
		return 0, WithDownloadTimeoutHint(ctx, requestCtx, fmt.Errorf("failed to download report: %w", err))
	}
	size, err := write(body)
	if err != nil {
		return 0, WithDownloadTimeoutHint(ctx, requestCtx, MarkDownloadDeadline(fmt.Errorf("failed to write report: %w", err)))
	}
	return size, nil
}

// RequireReportBody returns a reader of the whole body, or an error when a
// successful answer holds no report: an empty file would pass for one.
func RequireReportBody(body io.Reader) (io.Reader, error) {
	reader := bufio.NewReader(body)
	if _, err := reader.Peek(1); err != nil {
		if !errors.Is(err, io.EOF) {
			return nil, MarkDownloadDeadline(err)
		}
		return nil, WithDiagnostic(NewValidationError(errors.New("empty report from App Store Connect; no file was saved")), DiagnosticFileInvalidFormat, "")
	}
	// Hide WriteTo: it reads on from body and drops an error that came with the
	// first bytes, so a partial report would pass for a whole one.
	return struct{ io.Reader }{reader}, nil
}

// WriteReportToFile is d.WriteStreamToFile for a downloaded report whose path
// comes from --output.
func (d *Deps) WriteReportToFile(path string, reader io.Reader) (int64, error) {
	size, err := d.WriteStreamToFile(path, reader)
	return size, reportOutputError(err, "The downloaded report was not saved, and the existing file was left unchanged. Pass a new file path to --output, or move the existing file away and rerun.")
}

// WriteStreamToFile writes a reader to a file securely.
func WriteStreamToFile(path string, reader io.Reader) (int64, error) {
	return createNewOutputFile(filepath.Abs, os.Getwd, path, reader, nil)
}

// WriteStreamToFile is WriteStreamToFile with a relative path resolved against
// d's working directory.
func (d *Deps) WriteStreamToFile(path string, reader io.Reader) (int64, error) {
	return createNewOutputFile(d.Abs, d.Getwd, path, reader, nil)
}

// DecompressGzipFile inflates a gzip file to the destination path, with
// relative paths resolved against d's working directory. Canceling ctx stops it
// before destPath is written.
func (d *Deps) DecompressGzipFile(ctx context.Context, sourcePath, destPath string) (int64, error) {
	workingDir, _ := d.Getwd()
	in, err := rootfs.OpenFileIn(workingDir, d.OSPath(sourcePath))
	if err != nil {
		return 0, err
	}
	defer in.Close()
	size, err := decompressGzipTo(ctx, d.Abs, d.Getwd, in, destPath)
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return 0, fmt.Errorf("decompress %q: %w", sourcePath, err)
	}
	_, corrupt := errors.AsType[flate.CorruptInputError](err)
	invalid := corrupt || errors.Is(err, gzip.ErrHeader) || errors.Is(err, gzip.ErrChecksum) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
	magic := make([]byte, 2)
	n, _ := in.ReadAt(magic, 0)
	if invalid && (n == 0 || bytes.Equal(magic, []byte{0x1f, 0x8b})) {
		const hint = "The downloaded gzip report is corrupted and could not be decompressed. Download a fresh copy to a new --output path and rerun."
		err = &HintedError{Err: NewValidationError(fmt.Errorf("decompress %q: %w", sourcePath, err)), Hint: hint}
		return 0, WithDiagnostic(WithJSONRecoveryHint(err, hint), DiagnosticFileInvalidFormat, "--decompress")
	}
	if invalid {
		const hint = "The downloaded report is not gzip data. Read the downloaded file directly instead of using --decompress."
		err = &HintedError{
			Err:  NewValidationError(fmt.Errorf("decompress %q: %w", sourcePath, err)),
			Hint: fmt.Sprintf("The downloaded report is not gzip data. It was kept as %q; read that file directly instead of using --decompress.", sourcePath),
		}
		return 0, WithDiagnostic(WithJSONRecoveryHint(err, hint), DiagnosticFileInvalidFormat, "--decompress")
	}
	if err != nil {
		return 0, reportOutputError(err, "The compressed report was saved, but its decompressed copy was not, and the existing file was left unchanged. Pass a new file path to --output and rerun.")
	}
	return size, nil
}

// contextReader stops a local copy once ctx is canceled.
type contextReader struct {
	ctx context.Context
	io.Reader
}

// ContextReader returns r with reads that fail once ctx is canceled.
func ContextReader(ctx context.Context, r io.Reader) io.Reader { return contextReader{ctx, r} }

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

// reportOutputError types a local failure to write the report file that
// --output names. existsHint is the next step when that file already exists.
// Other errors, such as a failed read of the response body, are returned as is.
func reportOutputError(err error, existsHint JSONHint) error {
	if _, exists := errors.AsType[*OutputFileExistsError](err); exists {
		return WithDiagnostic(WithRecoveryHints(err, string(existsHint), existsHint), DiagnosticResourceConflict, "--output")
	}
	if errors.Is(err, rootfs.ErrSymlink) {
		const hint = "Reports are written only through real directories. Pass --output with each symlinked directory replaced by the directory it points to."
		err = &HintedError{Err: NewValidationError(err), Hint: hint}
		return WithDiagnostic(WithJSONRecoveryHint(err, hint), DiagnosticInvalidInput, "--output")
	}
	return ClassifyLocalFileError(err, "--output", "")
}

func decompressGzipTo(ctx context.Context, abs func(string) (string, error), getwd func() (string, error), in io.Reader, destPath string) (int64, error) {
	reader, err := gzip.NewReader(contextReader{ctx, in})
	if err != nil {
		return 0, err
	}
	defer reader.Close()

	return createNewOutputFile(abs, getwd, destPath, reader, ctx.Err)
}

// createNewOutputFile writes a complete stream to a new file. The rooted
// traversal rejects symlinks below the trusted anchor, and atomic no-replace
// publication keeps a failed stream from leaving a partial output.
func createNewOutputFile(abs func(string) (string, error), getwd func() (string, error), path string, reader io.Reader, beforePublish func() error) (int64, error) {
	absolute, err := abs(path)
	if err != nil {
		return 0, fmt.Errorf("resolve output path %q: %w", path, err)
	}
	workingDir, _ := getwd()
	written, err := rootfs.CreateNewFileFromIn(workingDir, absolute, reader, 0o600, beforePublish)
	if errors.Is(err, os.ErrExist) {
		return 0, &OutputFileExistsError{err: err}
	}
	return written, err
}

// OutputFileExistsError reports that a command refused to replace an existing
// output file. Choosing another path or removing the file is the fix, so it is
// a validation outcome rather than an asc defect.
type OutputFileExistsError struct {
	err error
}

func (e *OutputFileExistsError) Error() string { return "output file already exists: " + e.err.Error() }

func (e *OutputFileExistsError) Unwrap() error { return e.err }

func (e *OutputFileExistsError) ValidationFailure() bool { return true }

func (e *OutputFileExistsError) Diagnostic() Diagnostic {
	return Diagnostic{Code: DiagnosticResourceConflict}
}
