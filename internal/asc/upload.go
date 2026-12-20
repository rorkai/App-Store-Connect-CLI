package asc

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/inputerror"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/readonly"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/urlsanitize"
)

const (
	// DefaultUploadConcurrency is the number of upload workers used when no
	// explicit concurrency is configured. App Store Connect upload operations
	// carry explicit byte offsets, so chunks are safe to upload in parallel.
	DefaultUploadConcurrency = 4

	// uploadMaxIdleConnsPerHost keeps enough idle connections to the upload
	// host so concurrent chunk uploads are not throttled by the Go transport
	// default of 2 idle connections per host.
	uploadMaxIdleConnsPerHost = 16

	uploadReadBufferSize   = 64 * 1024
	uploadWriteBufferSize  = 64 * 1024
	checksumCopyBufferSize = 128 * 1024
)

var checksumBufferPool = sync.Pool{
	New: func() any {
		buf := make([]byte, checksumCopyBufferSize)
		return &buf
	},
}

// UploadOptions configure how upload operations are executed.
type UploadOptions struct {
	Concurrency int
	Client      *http.Client
	RetryOpts   RetryOptions
}

// UploadOption configures upload options.
type UploadOption func(*UploadOptions)

type uploadTask struct {
	index int
	op    UploadOperation
}

// WithUploadConcurrency sets the number of concurrent upload workers.
func WithUploadConcurrency(concurrency int) UploadOption {
	return func(opts *UploadOptions) {
		opts.Concurrency = concurrency
	}
}

// WithUploadHTTPClient sets the HTTP client used for upload operations.
func WithUploadHTTPClient(client *http.Client) UploadOption {
	return func(opts *UploadOptions) {
		opts.Client = client
	}
}

// newUploadClient creates a dedicated HTTP client for upload operations
// with appropriate timeouts and a cloned transport when possible to avoid
// sharing the connection pool with http.DefaultClient.
func newUploadClient() (*http.Client, *http.Transport) {
	transport, owned := newUploadTransport()
	return &http.Client{Timeout: ResolveUploadTimeout(), Transport: transport}, owned
}

func newUploadTransport() (http.RoundTripper, *http.Transport) {
	transport := http.DefaultTransport
	if base, ok := transport.(*http.Transport); ok {
		cloned := base.Clone()
		if cloned.MaxIdleConnsPerHost < uploadMaxIdleConnsPerHost {
			cloned.MaxIdleConnsPerHost = uploadMaxIdleConnsPerHost
		}
		if cloned.ReadBufferSize < uploadReadBufferSize {
			cloned.ReadBufferSize = uploadReadBufferSize
		}
		if cloned.WriteBufferSize < uploadWriteBufferSize {
			cloned.WriteBufferSize = uploadWriteBufferSize
		}
		CheckConnectionHealth(cloned)
		ReportProxyRefusals(cloned)
		return cloned, cloned
	}
	return transport, nil
}

func (c *Client) newPooledUploadClient() *http.Client {
	c.uploadTransportMu.Lock()
	if c.uploadTransport == nil {
		c.uploadTransport, c.ownedUploadTransport = newUploadTransport()
	}
	transport := c.uploadTransport
	c.uploadTransportMu.Unlock()
	return &http.Client{Timeout: ResolveUploadTimeout(), Transport: transport}
}

// CloseUploadConnections closes idle connections owned by the dedicated upload pool.
// Call after all uploads finish; externally supplied transports are not closed.
func (c *Client) CloseUploadConnections() {
	c.uploadTransportMu.Lock()
	owned := c.ownedUploadTransport
	c.uploadTransportMu.Unlock()
	if owned != nil {
		owned.CloseIdleConnections()
	}
}

// ExecuteUploadOperations performs the file uploads for the provided operations.
func ExecuteUploadOperations(ctx context.Context, filePath string, operations []UploadOperation, opts ...UploadOption) error {
	if len(operations) == 0 {
		return errors.New("no upload operations provided")
	}

	file, err := openUploadSourceFile(filePath)
	if err != nil {
		return err
	}
	defer file.Close()

	return ExecuteUploadOperationsFromFile(ctx, file, operations, opts...)
}

// ExecuteUploadOperationsFromFile performs upload operations against an
// already-opened source file. The caller retains ownership of file.
func ExecuteUploadOperationsFromFile(ctx context.Context, file *os.File, operations []UploadOperation, opts ...UploadOption) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if file == nil {
		return fmt.Errorf("upload source file is %w", inputerror.ErrRequired)
	}
	if len(operations) == 0 {
		return errors.New("no upload operations provided")
	}

	uploadOpts := UploadOptions{
		Concurrency: DefaultUploadConcurrency,
		RetryOpts:   ResolveRetryOptions(),
	}
	for _, opt := range opts {
		opt(&uploadOpts)
	}
	if uploadOpts.Concurrency < 1 {
		return fmt.Errorf("upload concurrency must be at least 1")
	}
	if uploadOpts.Client == nil {
		var owned *http.Transport
		uploadOpts.Client, owned = newUploadClient()
		if owned != nil {
			defer owned.CloseIdleConnections()
		}
	}
	uploadOpts.Client = clientWithoutRedirects(uploadOpts.Client)
	if uploadOpts.Concurrency > len(operations) {
		uploadOpts.Concurrency = len(operations)
	}

	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat file: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("path %q is a directory", file.Name())
	}
	size := info.Size()

	for i, op := range operations {
		if strings.TrimSpace(op.URL) == "" {
			return fmt.Errorf("upload operation %d has empty URL", i)
		}
		if op.Offset < 0 {
			return fmt.Errorf("upload operation %d has negative offset", i)
		}
		if op.Length <= 0 {
			return fmt.Errorf("upload operation %d has non-positive length", i)
		}
		if op.Offset > size || op.Length > size-op.Offset {
			return fmt.Errorf("upload operation %d exceeds file size", i)
		}
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var firstErr error
	var errOnce sync.Once
	setErr := func(err error) {
		errOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}

	jobs := make(chan uploadTask)
	var wg sync.WaitGroup
	var completed atomic.Int64

	worker := func() {
		defer wg.Done()
		for task := range jobs {
			if ctx.Err() != nil {
				return
			}
			if err := executeUploadOperation(ctx, file, task, uploadOpts); err != nil {
				setErr(err)
				return
			}
			completed.Add(1)
		}
	}

	for i := 0; i < uploadOpts.Concurrency; i++ {
		wg.Add(1)
		go worker()
	}

sendLoop:
	for i, op := range operations {
		select {
		case <-ctx.Done():
			break sendLoop
		case jobs <- uploadTask{index: i, op: op}:
		}
	}
	close(jobs)

	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	completedCount := completed.Load()
	if completedCount == int64(len(operations)) {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return MarkUploadDeadline(err)
	}
	return fmt.Errorf("upload operations incomplete: completed %d of %d", completedCount, len(operations))
}

func openUploadSourceFile(filePath string) (*os.File, error) {
	info, err := os.Lstat(filePath)
	if err != nil {
		return nil, fmt.Errorf("open file: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("refusing to read symlink %q", filePath)
	}

	file, err := openExistingNoFollow(filePath)
	if err != nil {
		// Re-check to keep the symlink rejection error deterministic in races.
		if latestInfo, statErr := os.Lstat(filePath); statErr == nil && latestInfo.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("refusing to read symlink %q", filePath)
		}
		return nil, fmt.Errorf("open file: %w", err)
	}
	// Re-check after successful open for platforms that cannot do O_NOFOLLOW.
	if latestInfo, statErr := os.Lstat(filePath); statErr == nil && latestInfo.Mode()&os.ModeSymlink != 0 {
		_ = file.Close()
		return nil, fmt.Errorf("refusing to read symlink %q", filePath)
	}
	return file, nil
}

func executeUploadOperation(ctx context.Context, file *os.File, task uploadTask, uploadOpts UploadOptions) error {
	method := strings.ToUpper(strings.TrimSpace(task.op.Method))
	if method == "" {
		method = http.MethodPut
	}
	replaySafe := method == http.MethodPut

	_, err := WithRetry(ctx, func() (struct{}, error) {
		if err := ctx.Err(); err != nil {
			return struct{}{}, err
		}
		requestCtx, cancel := context.WithTimeout(ctx, ResolveUploadTimeout())
		defer cancel()

		if err := readonly.Check(requestCtx, method, readonly.Target(task.op.URL)); err != nil {
			return struct{}{}, err
		}
		reader := io.NewSectionReader(file, task.op.Offset, task.op.Length)
		req, err := http.NewRequestWithContext(requestCtx, method, task.op.URL, reader)
		if err != nil {
			return struct{}{}, newSanitizedUploadError("create upload request", task.op.URL, err)
		}
		req.ContentLength = task.op.Length
		for _, header := range task.op.RequestHeaders {
			req.Header.Set(header.Name, header.Value)
		}

		resp, err := uploadOpts.Client.Do(req)
		if err != nil {
			if parentErr := ctx.Err(); parentErr != nil {
				return struct{}{}, parentErr
			}
			requestErr := newSanitizedUploadError("upload request", task.op.URL, err)
			if replaySafe && (errors.Is(err, context.DeadlineExceeded) || isTransientTransportError(err) || isServerClosedIdleConnection(err)) {
				return struct{}{}, &RetryableError{Err: requestErr}
			}
			return struct{}{}, requestErr
		}
		defer resp.Body.Close()
		observeRequestStatus(ctx, resp.StatusCode)
		_, _ = io.Copy(io.Discard, resp.Body)

		if replaySafe && isRetryableHTTPStatus(resp.StatusCode) {
			retryAfter := parseRetryAfterHeader(resp.Header.Get("Retry-After"))
			return struct{}{}, &RetryableError{
				Err:        buildRetryableErrorWithSource(resp.StatusCode, retryAfter, nil, "upload server"),
				RetryAfter: retryAfter,
			}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return struct{}{}, &uploadStatusError{status: resp.Status, statusCode: resp.StatusCode}
		}

		return struct{}{}, nil
	}, uploadOpts.RetryOpts)
	if err != nil {
		return MarkUploadDeadline(fmt.Errorf("upload operation %d: %w", task.index, err))
	}
	return nil
}

// isServerClosedIdleConnection reports net/http's unexported error for a
// reused keep-alive connection that the server closed while the request body
// was being sent. net/http cannot replay a streamed upload body itself.
func isServerClosedIdleConnection(err error) bool {
	return err != nil && strings.HasSuffix(err.Error(), "http: server closed idle connection")
}

// uploadStatusError reports a presigned upload request rejected by the upload
// service. The URL carries its own short-lived signature rather than App Store
// Connect credentials, so a 401 or 403 does not mean the API key failed.
type uploadStatusError struct {
	status     string
	statusCode int
}

func (e *uploadStatusError) Error() string {
	message := "upload request failed with status " + e.status
	if e.statusCode == http.StatusForbidden {
		message += "; the upload URL may have expired, rerun the upload"
	}
	return message
}

func (e *uploadStatusError) HTTPStatusCode() int { return e.statusCode }

func (e *uploadStatusError) PresignedUploadError() bool { return true }

// newSanitizedUploadError is the single upload-error boundary: presigned upload
// URLs carry their capability in userinfo, query, and fragment, and net/http
// renders the whole URL in its own error text.
func newSanitizedUploadError(operation, rawURL string, err error) error {
	return urlsanitize.NewTransportError(operation, urlsanitize.RedactURLForError(rawURL), err)
}

// VerifySourceFileChecksums computes and compares checksums provided by the API.
func VerifySourceFileChecksums(filePath string, expected *Checksums) (*Checksums, error) {
	if expected == nil {
		return nil, nil
	}
	file, err := openUploadSourceFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("open file for checksum: %w", err)
	}
	defer file.Close()
	return VerifySourceFileChecksumsFromFile(file, expected)
}

// VerifySourceFileChecksumsFromFile computes and compares API-provided
// checksums against an already-opened source file in a single streaming pass.
func VerifySourceFileChecksumsFromFile(file *os.File, expected *Checksums) (*Checksums, error) {
	if expected == nil {
		return nil, nil
	}
	if expected.File == nil && expected.Composite == nil {
		return nil, errors.New("no checksum algorithms provided")
	}
	if file == nil {
		return nil, fmt.Errorf("checksum source file is %w", inputerror.ErrRequired)
	}

	var fileExpectedHash string
	var fileHasher hash.Hash
	if expected.File != nil {
		fileExpectedHash = strings.TrimSpace(expected.File.Hash)
		if fileExpectedHash == "" {
			return nil, errors.New("file checksum hash is missing")
		}
		var err error
		fileHasher, err = newChecksumHasher(expected.File.Algorithm)
		if err != nil {
			return nil, err
		}
	}

	var compositeExpectedHash string
	var compositeHasher hash.Hash
	sameAlgorithm := expected.File != nil && expected.Composite != nil && expected.File.Algorithm == expected.Composite.Algorithm
	if expected.Composite != nil {
		compositeExpectedHash = strings.TrimSpace(expected.Composite.Hash)
		if compositeExpectedHash == "" && expected.File == nil {
			return nil, errors.New("composite checksum hash is missing")
		}
		if compositeExpectedHash != "" && !sameAlgorithm {
			if h, err := newChecksumHasher(expected.Composite.Algorithm); err == nil {
				compositeHasher = h
			} else if expected.File == nil {
				return nil, err
			}
		}
	}

	var writer io.Writer
	switch {
	case fileHasher != nil && compositeHasher != nil:
		writer = io.MultiWriter(fileHasher, compositeHasher)
	case fileHasher != nil:
		writer = fileHasher
	case compositeHasher != nil:
		writer = compositeHasher
	}

	if writer != nil {
		fileInfo, err := file.Stat()
		if err != nil {
			return nil, fmt.Errorf("stat file for checksum: %w", err)
		}
		reader := io.NewSectionReader(file, 0, fileInfo.Size())
		if err := copyWithChecksumBuffer(writer, reader); err != nil {
			return nil, fmt.Errorf("compute checksum: %w", err)
		}
	}

	computed := &Checksums{}
	if expected.File != nil {
		sum := &Checksum{
			Hash:      hex.EncodeToString(fileHasher.Sum(nil)),
			Algorithm: expected.File.Algorithm,
		}
		if !strings.EqualFold(fileExpectedHash, sum.Hash) {
			return nil, fmt.Errorf("file checksum mismatch (expected %s, got %s)", fileExpectedHash, sum.Hash)
		}
		computed.File = sum
	}
	if expected.Composite != nil {
		if compositeExpectedHash == "" {
			return nil, errors.New("composite checksum hash is missing")
		}
		var sum *Checksum
		if sameAlgorithm {
			sum = computed.File
		} else {
			if compositeHasher == nil {
				if _, err := newChecksumHasher(expected.Composite.Algorithm); err != nil {
					return nil, err
				}
			}
			sum = &Checksum{
				Hash:      hex.EncodeToString(compositeHasher.Sum(nil)),
				Algorithm: expected.Composite.Algorithm,
			}
		}
		if !strings.EqualFold(compositeExpectedHash, sum.Hash) {
			return nil, fmt.Errorf("composite checksum mismatch (expected %s, got %s)", compositeExpectedHash, sum.Hash)
		}
		computed.Composite = sum
	}

	return computed, nil
}

// ComputeFileChecksum computes the checksum for a file using the provided algorithm.
func ComputeFileChecksum(filePath string, algorithm ChecksumAlgorithm) (*Checksum, error) {
	file, err := openUploadSourceFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("open file for checksum: %w", err)
	}
	defer file.Close()
	return ComputeFileChecksumFromFile(file, algorithm)
}

// ComputeFileChecksumFromFile computes a checksum from an already-opened file
// without changing its current offset.
func ComputeFileChecksumFromFile(file *os.File, algorithm ChecksumAlgorithm) (*Checksum, error) {
	if file == nil {
		return nil, fmt.Errorf("checksum source file is %w", inputerror.ErrRequired)
	}
	hasher, err := newChecksumHasher(algorithm)
	if err != nil {
		return nil, err
	}

	fileInfo, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat file for checksum: %w", err)
	}
	reader := io.NewSectionReader(file, 0, fileInfo.Size())
	if err := copyWithChecksumBuffer(hasher, reader); err != nil {
		return nil, fmt.Errorf("compute checksum: %w", err)
	}

	return &Checksum{
		Hash:      hex.EncodeToString(hasher.Sum(nil)),
		Algorithm: algorithm,
	}, nil
}

func newChecksumHasher(algorithm ChecksumAlgorithm) (hash.Hash, error) {
	switch algorithm {
	case ChecksumAlgorithmMD5:
		return md5.New(), nil
	case ChecksumAlgorithmSHA256:
		return sha256.New(), nil
	default:
		return nil, fmt.Errorf("unsupported checksum algorithm: %s", algorithm)
	}
}

type checksumReaderOnly struct {
	io.Reader
}

func copyWithChecksumBuffer(dst io.Writer, src io.Reader) error {
	bufPtr := checksumBufferPool.Get().(*[]byte)
	defer checksumBufferPool.Put(bufPtr)
	_, err := io.CopyBuffer(dst, checksumReaderOnly{Reader: src}, *bufPtr)
	return err
}
