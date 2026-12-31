package analytics

import (
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
)

func validateAnalyticsSegmentDownloadFlags(d *shared.Deps, fs *flag.FlagSet, allSegments bool, outputDir string) error {
	provided := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })
	if !allSegments {
		if provided["output-dir"] {
			return shared.WithDiagnostic(
				shared.WithJSONRecoveryHint(
					d.UsageError("--output-dir requires --all-segments"),
					"Pass --all-segments with --output-dir, or replace --output-dir with --output and pick one segment with --segment-id.",
				),
				shared.DiagnosticConflictingInput,
				"--output-dir",
			)
		}
		return nil
	}
	for _, name := range []string{"segment-id", "output"} {
		if provided[name] {
			return shared.WithDiagnostic(d.InvalidUsageErrorf("--all-segments cannot be combined with --%s", name), shared.DiagnosticConflictingInput, "--"+name)
		}
	}
	if outputDir == "" {
		return d.RequiredFlag("--output-dir")
	}
	return nil
}

func analyticsDownloadSegments(ctx context.Context, d *shared.Deps, client *asc.Client, instanceID, segmentID string) ([]asc.Resource[asc.AnalyticsReportSegmentAttributes], error) {
	segments, err := fetchAnalyticsReportSegmentsUntilMatch(ctx, d, client, instanceID, segmentID)
	if asc.IsNotFound(err) {
		return nil, analyticsNotFoundError(fmt.Errorf("instance %q not found", instanceID), "--instance-id")
	}
	if err != nil {
		return nil, fmt.Errorf("failed to fetch segments: %w", err)
	}
	if len(segments) == 0 {
		return nil, analyticsNotReadyError(fmt.Errorf("no segments available for instance %q", instanceID))
	}
	return segments, nil
}

// analyticsOutput is an open directory that a download stages its files in.
type analyticsOutput struct {
	root rootfs.Root
	// dir is nil until create when the directory does not exist yet.
	dir  *os.Root
	path string
	// name is the directory to create in dir, or empty when the files go
	// into dir itself.
	name string
}

func (o *analyticsOutput) close() {
	if o.dir != nil {
		o.dir.Close()
	}
	o.root.Close()
}

// create makes and opens the directory when openAnalyticsOutput found none.
func (o *analyticsOutput) create() error {
	if o.dir != nil {
		return nil
	}
	if err := o.root.MkdirAll(".", 0o755); err != nil {
		return analyticsOutputDirError(fmt.Errorf("create the parent of the output directory: %w", err))
	}
	dir, err := o.root.OpenRoot()
	if err != nil {
		return analyticsOutputDirError(fmt.Errorf("open output directory parent: %w", err))
	}
	o.dir = dir
	return nil
}

// enter opens the directory called name in o.
func (o analyticsOutput) enter(name string) (analyticsOutput, error) {
	path := filepath.Join(o.path, name)
	root, err := rootfs.New(path)
	if err != nil {
		return analyticsOutput{}, analyticsOutputDirError(fmt.Errorf("open output directory: %w", err))
	}
	dir, err := o.dir.OpenRoot(name)
	if err != nil {
		root.Close()
		return analyticsOutput{}, analyticsOutputDirError(fmt.Errorf("open output directory: %w", err))
	}
	return analyticsOutput{root: root, dir: dir, path: path}, nil
}

func (o analyticsOutput) isEmpty() bool {
	directory, err := o.dir.Open(".")
	if err != nil {
		return false
	}
	defer directory.Close()
	_, err = directory.Readdirnames(1)
	return errors.Is(err, io.EOF)
}

// openAnalyticsOutput opens --output-dir when it is an empty directory, or
// else its parent. A missing parent is left for create, so that a command that
// fails before it saves anything leaves no directories behind. Anything else at
// that path is refused.
func openAnalyticsOutput(d *shared.Deps, outputDir string) (analyticsOutput, error) {
	absolute, err := d.Abs(outputDir)
	if err != nil {
		return analyticsOutput{}, fmt.Errorf("resolve output directory: %w", err)
	}
	parent := analyticsOutput{path: filepath.Dir(absolute), name: filepath.Base(absolute)}
	if absolute == parent.path {
		return analyticsOutput{}, analyticsOutputDirExists(outputDir)
	}
	if parent.root, err = rootfs.New(parent.path); err != nil {
		return analyticsOutput{}, analyticsOutputDirError(fmt.Errorf("open output directory parent: %w", err))
	}
	parent.dir, err = parent.root.OpenRoot()
	if errors.Is(err, os.ErrNotExist) {
		return parent, nil
	}
	if err != nil {
		parent.root.Close()
		return analyticsOutput{}, analyticsOutputDirError(fmt.Errorf("open output directory parent: %w", err))
	}
	info, err := parent.dir.Lstat(parent.name)
	if errors.Is(err, os.ErrNotExist) {
		return parent, nil
	}
	defer parent.close()
	if err != nil {
		return analyticsOutput{}, analyticsOutputDirError(fmt.Errorf("inspect output directory %q: %w", outputDir, err))
	}
	if !info.IsDir() {
		return analyticsOutput{}, analyticsOutputDirExists(outputDir)
	}
	// The directory may be a mount point or the working directory, which a new
	// directory cannot take the place of, so keep it open and stage inside it.
	output, err := parent.enter(parent.name)
	if err != nil {
		return analyticsOutput{}, err
	}
	if opened, err := output.dir.Stat("."); err != nil || !os.SameFile(info, opened) || !output.isEmpty() {
		output.close()
		return analyticsOutput{}, analyticsOutputDirExists(outputDir)
	}
	return output, nil
}

const analyticsDownloadConcurrency = 4

func acquireAnalyticsDownloadSlot(ctx context.Context, sem chan struct{}) error {
	select {
	case sem <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-sem
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// runAnalyticsDownloads runs fn for indices 0..n-1 in order, with at most
// cap(sem) calls in flight. A failure cancels only later indices, so the
// returned error is the one a sequential loop would have hit first.
func runAnalyticsDownloads(ctx context.Context, n int, sem chan struct{}, fn func(context.Context, int) error) error {
	ctxs := make([]context.Context, n)
	cancels := make([]context.CancelFunc, n)
	for i := range n {
		ctxs[i], cancels[i] = context.WithCancel(ctx)
	}
	defer func() {
		for _, cancel := range cancels {
			cancel()
		}
	}()
	errs := make([]error, n)
	var mu sync.Mutex
	failed := n
	record := func(i int, err error) {
		errs[i] = err
		mu.Lock()
		defer mu.Unlock()
		if i < failed {
			for _, cancel := range cancels[i+1 : failed] {
				cancel()
			}
			failed = i
		}
	}
	var wg sync.WaitGroup
	for i := range n {
		if err := acquireAnalyticsDownloadSlot(ctxs[i], sem); err != nil {
			record(i, err)
			break
		}
		wg.Go(func() {
			defer func() { <-sem }()
			if err := fn(ctxs[i], i); err != nil {
				record(i, err)
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func downloadAnalyticsInstance(ctx context.Context, d *shared.Deps, requestID, instanceID, outputDir string, decompress bool) (*asc.AnalyticsReportInstanceDownloadResult, error) {
	outputDir = filepath.Clean(outputDir)
	output, err := openAnalyticsOutput(d, outputDir)
	if err != nil {
		return nil, err
	}
	defer output.close()
	client, err := d.Client()
	if err != nil {
		return nil, err
	}
	return downloadAnalyticsInstanceInto(ctx, d, client, requestID, instanceID, outputDir, &output, decompress, nil)
}

// downloadAnalyticsInstanceInto saves an instance in output; outputDir is the
// path that the receipt and errors show for it.
func downloadAnalyticsInstanceInto(ctx context.Context, d *shared.Deps, client *asc.Client, requestID, instanceID, outputDir string, output *analyticsOutput, decompress bool, segmentSem chan struct{}) (_ *asc.AnalyticsReportInstanceDownloadResult, resultErr error) {
	if segmentSem == nil {
		segmentSem = make(chan struct{}, analyticsDownloadConcurrency)
	}
	if err := acquireAnalyticsDownloadSlot(ctx, segmentSem); err != nil {
		return nil, err
	}
	segments, err := analyticsDownloadSegments(ctx, d, client, instanceID, "")
	<-segmentSem
	if err != nil {
		return nil, err
	}
	if err := validateAnalyticsInstanceSegments(segments); err != nil {
		return nil, err
	}

	if err := output.create(); err != nil {
		return nil, err
	}
	parent := output.dir
	stagingName := ".asc-analytics-" + rand.Text() + ".tmp"
	if err := parent.Mkdir(stagingName, 0o700); err != nil {
		return nil, analyticsOutputDirError(fmt.Errorf("create staging directory: %w", err))
	}
	stagingInfo, err := parent.Lstat(stagingName)
	if err != nil {
		return nil, analyticsOutputDirError(fmt.Errorf("inspect staging directory: %w", err))
	}
	if !stagingInfo.IsDir() {
		return nil, errors.New("staging directory changed during creation")
	}
	published := false
	defer func() {
		if published {
			return
		}
		err := checkAnalyticsStagingDirectory(parent, stagingName, stagingInfo)
		if err == nil {
			err = parent.RemoveAll(stagingName)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			resultErr = errors.Join(resultErr, fmt.Errorf("remove staging directory %q: %w", filepath.Join(output.path, stagingName), err))
		}
	}()
	staging, err := parent.OpenRoot(stagingName)
	if err != nil {
		return nil, analyticsOutputDirError(fmt.Errorf("open staging directory: %w", err))
	}
	defer staging.Close()
	opened, err := staging.Stat(".")
	if err != nil {
		return nil, analyticsOutputDirError(fmt.Errorf("inspect opened staging directory: %w", err))
	}
	if !os.SameFile(stagingInfo, opened) {
		return nil, errors.New("staging directory changed during creation")
	}

	result := &asc.AnalyticsReportInstanceDownloadResult{
		RequestID: requestID, InstanceID: instanceID, OutputDir: outputDir,
		Segments: make([]asc.AnalyticsReportSegmentDownload, len(segments)),
	}
	if err := runAnalyticsDownloads(ctx, len(segments), segmentSem, func(ctx context.Context, i int) error {
		segment := segments[i]
		file, err := stageAnalyticsSegment(ctx, d, client, staging, outputDir, fmt.Sprintf("segment-%03d.txt", i+1), segment, decompress)
		if err != nil {
			return fmt.Errorf("segment %q: %w", segment.ID, err)
		}
		result.Segments[i] = file
		return nil
	}); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := staging.Close(); err != nil {
		return nil, analyticsOutputDirError(fmt.Errorf("close staging directory: %w", err))
	}
	anchored, err := output.root.ContainsAnchoredPath(output.path, parent)
	if err != nil {
		return nil, analyticsOutputDirError(fmt.Errorf("verify output directory parent: %w", err))
	}
	if !anchored {
		return nil, errors.New("output directory parent changed during download")
	}
	if err := checkAnalyticsStagingDirectory(parent, stagingName, stagingInfo); err != nil {
		return nil, err
	}
	if output.name == "" {
		if err := publishAnalyticsFiles(parent, stagingName, result.Segments); err != nil {
			if errors.Is(err, os.ErrExist) {
				return nil, analyticsOutputDirExists(outputDir)
			}
			return nil, analyticsOutputDirError(fmt.Errorf("publish into output directory %q: %w", outputDir, err))
		}
		published = true
		return result, nil
	}
	if err := renameNoReplaceInRoot(parent, stagingName, output.name); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, analyticsOutputDirExists(outputDir)
		}
		if errors.Is(err, secureopen.ErrRenameNoReplaceUnsupported) {
			unsupported := fmt.Errorf("publish output directory %q: this filesystem has no atomic no-replace rename, which --all-segments needs; nothing was saved", outputDir)
			const hint = "Choose an --output-dir on a local filesystem, or download one segment at a time with --segment-id SEGMENT_ID."
			return nil, shared.WithRecoveryHints(shared.NewErrorWithCause(unsupported, err), hint, hint)
		}
		return nil, analyticsOutputDirError(fmt.Errorf("publish output directory %q: %w", outputDir, err))
	}
	published = true
	return result, nil
}

// publishAnalyticsFiles moves the staged files of segments into dir and removes
// the staging directory. On failure, none of the files stay in dir.
func publishAnalyticsFiles(dir *os.Root, stagingName string, segments []asc.AnalyticsReportSegmentDownload) (resultErr error) {
	var moved []string
	defer func() {
		if resultErr == nil {
			return
		}
		for _, name := range moved {
			resultErr = errors.Join(resultErr, dir.Remove(name))
		}
	}()
	for _, segment := range segments {
		for _, path := range []string{segment.FilePath, segment.DecompressedPath} {
			if path == "" {
				continue
			}
			name := filepath.Base(path)
			// Rename replaces files, so claim the name before moving to it.
			if _, err := writeStagedAnalyticsFile(dir, name, strings.NewReader("")); err != nil {
				return err
			}
			moved = append(moved, name)
			if err := dir.Rename(filepath.Join(stagingName, name), name); err != nil {
				return err
			}
		}
	}
	return dir.Remove(stagingName)
}

var renameNoReplaceInRoot = secureopen.RenameNoReplaceInRoot

func checkAnalyticsStagingDirectory(parent *os.Root, name string, expected os.FileInfo) error {
	current, err := parent.Lstat(name)
	if err != nil {
		return analyticsOutputDirError(fmt.Errorf("inspect staging directory: %w", err))
	}
	if !os.SameFile(expected, current) {
		return errors.New("staging directory changed during download")
	}
	return nil
}

func analyticsOutputDirExists(path string) error {
	const hint = "Pass a new or empty directory to --output-dir."
	err := &shared.HintedError{
		Err:  shared.NewValidationError(fmt.Errorf("output directory already exists: %q", path)),
		Hint: hint,
	}
	return shared.WithDiagnostic(shared.WithJSONRecoveryHint(err, hint), shared.DiagnosticResourceConflict, "--output-dir")
}

func validateAnalyticsInstanceSegments(segments []asc.Resource[asc.AnalyticsReportSegmentAttributes]) error {
	seen := make(map[string]bool, len(segments))
	for _, segment := range segments {
		id, attributes := segment.ID, segment.Attributes
		if strings.TrimSpace(id) == "" {
			return errors.New("segment ID is empty")
		}
		if seen[id] {
			return fmt.Errorf("segment %q is listed more than once", id)
		}
		seen[id] = true
		if strings.TrimSpace(attributes.URL) == "" {
			return analyticsNotReadyError(fmt.Errorf("segment %q download URL is empty", id))
		}
		if attributes.SizeInBytes < 0 {
			return fmt.Errorf("segment %q has an invalid size", id)
		}
		if expected := strings.TrimSpace(attributes.Checksum); expected != "" {
			decoded, err := hex.DecodeString(expected)
			if err != nil || len(decoded) != md5.Size {
				return fmt.Errorf("segment %q has an invalid MD5 checksum", id)
			}
		}
	}
	return nil
}

// analyticsSegmentReader returns an error instead of io.EOF when a segment's
// bytes do not match the size or MD5 checksum App Store Connect listed for it,
// so a writer that publishes only complete streams saves nothing.
type analyticsSegmentReader struct {
	source       io.Reader
	size         int64
	checksum     hash.Hash
	wantSize     int64
	wantChecksum string
}

func newAnalyticsSegmentReader(source io.Reader, attributes asc.AnalyticsReportSegmentAttributes) *analyticsSegmentReader {
	return &analyticsSegmentReader{source: source, checksum: md5.New(), wantSize: attributes.SizeInBytes, wantChecksum: strings.TrimSpace(attributes.Checksum)}
}

func (r *analyticsSegmentReader) Read(p []byte) (int, error) {
	n, err := r.source.Read(p)
	r.size += int64(n)
	r.checksum.Write(p[:n])
	if !errors.Is(err, io.EOF) {
		return n, err
	}
	if r.wantSize > 0 && r.size != r.wantSize {
		return n, analyticsSegmentIntegrityError(fmt.Errorf("size mismatch: downloaded %d bytes, expected %d", r.size, r.wantSize))
	}
	if r.wantChecksum != "" && !strings.EqualFold(hex.EncodeToString(r.checksum.Sum(nil)), r.wantChecksum) {
		return n, analyticsSegmentIntegrityError(errors.New("MD5 checksum mismatch"))
	}
	return n, io.EOF
}

func stageAnalyticsSegment(ctx context.Context, d *shared.Deps, client *asc.Client, staging *os.Root, outputDir, name string, segment asc.Resource[asc.AnalyticsReportSegmentAttributes], decompress bool) (asc.AnalyticsReportSegmentDownload, error) {
	compressed := name + ".gz"
	size, err := streamAnalyticsReport(ctx, d, client, strings.TrimSpace(segment.Attributes.URL), func(reader io.Reader) (int64, error) {
		size, err := writeStagedAnalyticsFile(staging, compressed, newAnalyticsSegmentReader(reader, segment.Attributes))
		return size, analyticsOutputDirError(err)
	})
	if err != nil {
		return asc.AnalyticsReportSegmentDownload{}, err
	}
	result := asc.AnalyticsReportSegmentDownload{SegmentID: segment.ID, FilePath: filepath.Join(outputDir, compressed), FileSize: size}
	if !decompress {
		return result, nil
	}
	source, err := secureopen.OpenExistingNoFollowInRoot(staging, compressed)
	if err != nil {
		return asc.AnalyticsReportSegmentDownload{}, analyticsOutputDirError(fmt.Errorf("open gzip file: %w", err))
	}
	defer source.Close()
	gzipReader, err := gzip.NewReader(source)
	if err != nil {
		return asc.AnalyticsReportSegmentDownload{}, analyticsDecompressError(err)
	}
	defer gzipReader.Close()
	result.DecompressedSize, err = writeStagedAnalyticsFile(staging, name, gzipReader)
	if err != nil {
		return asc.AnalyticsReportSegmentDownload{}, analyticsDecompressError(err)
	}
	result.DecompressedPath = filepath.Join(outputDir, name)
	return result, nil
}

// analyticsOutputDirError types a local filesystem failure under --output-dir.
func analyticsOutputDirError(err error) error {
	return shared.ClassifyLocalFileError(err, "--output-dir", "")
}

// analyticsDecompressError types a segment that is not complete gzip data as
// invalid input to --decompress; any other failure is a local write failure.
func analyticsDecompressError(err error) error {
	err = fmt.Errorf("decompress file: %w", err)
	_, corrupt := errors.AsType[flate.CorruptInputError](err)
	if !corrupt && !errors.Is(err, gzip.ErrHeader) && !errors.Is(err, gzip.ErrChecksum) && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return analyticsOutputDirError(err)
	}
	const hint = "The downloaded segment is not complete gzip data, so nothing was saved. Rerun without --decompress to keep the .gz files as downloaded."
	err = &shared.HintedError{Err: shared.NewValidationError(err), Hint: hint}
	return shared.WithDiagnostic(shared.WithJSONRecoveryHint(err, hint), shared.DiagnosticFileInvalidFormat, "--decompress")
}

func writeStagedAnalyticsFile(staging *os.Root, name string, reader io.Reader) (int64, error) {
	file, err := secureopen.OpenNewPrivateFileNoFollowInRoot(staging, name, 0o600)
	if err != nil {
		return 0, err
	}
	size, err := io.Copy(file, reader)
	if err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		err = errors.Join(err, staging.Remove(name))
	}
	return size, err
}
