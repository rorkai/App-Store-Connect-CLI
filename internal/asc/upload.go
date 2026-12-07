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
	uploadMaxIdleConnsPerHost = 8
)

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
func newUploadClient() *http.Client {
	transport, _ := newUploadTransport()
	return &http.Client{Timeout: ResolveUploadTimeout(), Transport: transport}
}

func newUploadTransport() (http.RoundTripper, *http.Transport) {
	transport := http.DefaultTransport
	if base, ok := transport.(*http.Transport); ok {
		cloned := base.Clone()
		if cloned.MaxIdleConnsPerHost < uploadMaxIdleConnsPerHost {
			cloned.MaxIdleConnsPerHost = uploadMaxIdleConnsPerHost
		}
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
		return errors.New("upload source file is required")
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
		uploadOpts.Client = newUploadClient()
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
		if op.Offset+op.Length > size {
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
		return err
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
		return fmt.Errorf("upload operation %d: %w", task.index, err)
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

const checksumCopyBufferSize = 256 * 1024

var checksumCopyBufferPool = sync.Pool{
	New: func() any {
		buf := make([]byte, checksumCopyBufferSize)
		return &buf
	},
}

func newChecksumHash(algorithm ChecksumAlgorithm) (hash.Hash, error) {
	switch algorithm {
	case ChecksumAlgorithmMD5:
		return md5.New(), nil
	case ChecksumAlgorithmSHA256:
		return sha256.New(), nil
	default:
		return nil, fmt.Errorf("unsupported checksum algorithm: %s", algorithm)
	}
}

func computeFileChecksumsFromFile(file *os.File, algorithms ...ChecksumAlgorithm) ([]*Checksum, error) {
	if file == nil {
		return nil, errors.New("checksum source file is required")
	}
	hashes := make([]hash.Hash, len(algorithms))
	writers := make([]io.Writer, len(algorithms))
	for i, alg := range algorithms {
		h, err := newChecksumHash(alg)
		if err != nil {
			return nil, err
		}
		hashes[i] = h
		writers[i] = h
	}

	fileInfo, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat file for checksum: %w", err)
	}
	reader := io.NewSectionReader(file, 0, fileInfo.Size())
	var dst io.Writer
	if len(writers) == 1 {
		dst = writers[0]
	} else {
		dst = io.MultiWriter(writers...)
	}
	bufPtr := checksumCopyBufferPool.Get().(*[]byte)
	defer checksumCopyBufferPool.Put(bufPtr)
	if _, err := io.CopyBuffer(dst, reader, *bufPtr); err != nil {
		return nil, fmt.Errorf("compute checksum: %w", err)
	}

	results := make([]*Checksum, len(algorithms))
	for i, h := range hashes {
		results[i] = &Checksum{
			Hash:      hex.EncodeToString(h.Sum(nil)),
			Algorithm: algorithms[i],
		}
	}
	return results, nil
}

// VerifySourceFileChecksumsFromFile computes and compares API-provided
// checksums against an already-opened source file.
func VerifySourceFileChecksumsFromFile(file *os.File, expected *Checksums) (*Checksums, error) {
	if expected == nil {
		return nil, nil
	}
	if expected.File == nil && expected.Composite == nil {
		return nil, errors.New("no checksum algorithms provided")
	}

	computed := &Checksums{}
	if expected.File != nil {
		expectedFileHash := strings.TrimSpace(expected.File.Hash)
		if expectedFileHash == "" {
			return nil, errors.New("file checksum hash is missing")
		}
		if expected.Composite != nil && expected.Composite.Algorithm != expected.File.Algorithm {
			expectedCompositeHash := strings.TrimSpace(expected.Composite.Hash)
			if expectedCompositeHash != "" {
				if _, err := newChecksumHash(expected.Composite.Algorithm); err == nil {
					sums, err := computeFileChecksumsFromFile(file, expected.File.Algorithm, expected.Composite.Algorithm)
					if err != nil {
						return nil, err
					}
					if !strings.EqualFold(expectedFileHash, sums[0].Hash) {
						return nil, fmt.Errorf("file checksum mismatch (expected %s, got %s)", expectedFileHash, sums[0].Hash)
					}
					if !strings.EqualFold(expectedCompositeHash, sums[1].Hash) {
						return nil, fmt.Errorf("composite checksum mismatch (expected %s, got %s)", expectedCompositeHash, sums[1].Hash)
					}
					return &Checksums{File: sums[0], Composite: sums[1]}, nil
				}
			}
		}
		sum, err := ComputeFileChecksumFromFile(file, expected.File.Algorithm)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(expectedFileHash, sum.Hash) {
			return nil, fmt.Errorf("file checksum mismatch (expected %s, got %s)", expectedFileHash, sum.Hash)
		}
		computed.File = sum
	}
	if expected.Composite != nil {
		expectedHash := strings.TrimSpace(expected.Composite.Hash)
		if expectedHash == "" {
			return nil, errors.New("composite checksum hash is missing")
		}
		sum := computed.File
		if sum == nil || sum.Algorithm != expected.Composite.Algorithm {
			var err error
			sum, err = ComputeFileChecksumFromFile(file, expected.Composite.Algorithm)
			if err != nil {
				return nil, err
			}
		}
		if !strings.EqualFold(expectedHash, sum.Hash) {
			return nil, fmt.Errorf("composite checksum mismatch (expected %s, got %s)", expectedHash, sum.Hash)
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
	sums, err := computeFileChecksumsFromFile(file, algorithm)
	if err != nil {
		return nil, err
	}
	return sums[0], nil
}
