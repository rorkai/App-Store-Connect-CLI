package screenshots

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
)

// matrixOutputLocksAcquiredForTest is a test-only seam placed after all
// execution/review roots have been opened and their filesystem identities have
// been locked. It models a path replacement between lock acquisition and the
// first rooted operation without changing production behavior.
var matrixOutputLocksAcquiredForTest func()

// matrixOutputLockReleaseErrForTest injects a release failure after the real
// output locks have been dropped, so tests can prove the printed result and
// the published review both stop reporting success when the command still
// returns an error.
var matrixOutputLockReleaseErrForTest error

// matrixBeforeReviewPublishForTest runs after cells are counted and before
// the review transaction, while output locks are still held.
var matrixBeforeReviewPublishForTest func()

// matrixPoolPendingForTest runs after a simulator sees pending cells and before
// it takes one, so tests can let another simulator take the last cell.
var matrixPoolPendingForTest func(udid string, pool *matrixCellPool)

// RunMatrix loads the base plan, validates the complete matrix, executes local
// cells, and writes a report even when execution is partially unsuccessful.
func RunMatrix(ctx context.Context, matrixPath string, matrixPlan *MatrixPlan, options MatrixOptions) (*MatrixResult, error) {
	return RunMatrixWithDependencies(ctx, matrixPath, matrixPlan, options, MatrixDependencies{})
}

// RunMatrixWithDependencies is the testable implementation of RunMatrix.
func RunMatrixWithDependencies(ctx context.Context, matrixPath string, matrixPlan *MatrixPlan, options MatrixOptions, dependencies MatrixDependencies) (*MatrixResult, error) {
	if dependencies.RunPlan != nil && dependencies.RunPlanRooted != nil {
		return nil, newMatrixValidationError(errors.New("RunPlan and RunPlanRooted are mutually exclusive"))
	}
	if dependencies.Frame != nil && dependencies.FrameRooted != nil {
		return nil, newMatrixValidationError(errors.New("Frame and FrameRooted are mutually exclusive"))
	}
	if matrixPlan == nil {
		return nil, newMatrixValidationError(errors.New("matrix plan is required"))
	}
	if matrixPlan.Version != 1 {
		return nil, newMatrixValidationError(fmt.Errorf("unsupported matrix plan version %d (expected 1)", matrixPlan.Version))
	}
	if strings.TrimSpace(matrixPlan.BasePlan) == "" {
		return nil, newMatrixValidationError(errors.New("base_plan is required"))
	}
	baseDir := matrixPlanSourceDir(matrixPath, matrixPlan.sourcePath)
	base, err := loadMatrixBasePlan(matrixPath, matrixPlan)
	if err != nil {
		return nil, newMatrixValidationError(fmt.Errorf("load base plan: %w", err))
	}
	cells, err := expandMatrix(matrixPlan, base, baseDir)
	if err != nil {
		return nil, newMatrixValidationError(err)
	}
	planned := make(map[string]bool, len(cells))
	var outputs []string
	for _, cell := range cells {
		planned[cell.ID] = true
		paths := cell.RawPaths
		if matrixPlan.Output.Frame.Enabled {
			paths = slices.Concat(paths, cell.FramedPaths)
		}
		for _, path := range paths {
			outputs = append(outputs, resolveMatrixArtifactPath(baseDir, path))
		}
	}
	matrixPlan, cells, err = selectMatrixCells(matrixPlan, cells, options)
	if err != nil {
		return nil, err
	}
	concurrency, attempts, backoff, err := resolveMatrixExecution(matrixPlan.Execution, options)
	if err != nil {
		return nil, newMatrixValidationError(err)
	}
	if err := validateMatrixArtifactPathsDoNotOverwritePlans(matrixPlan, matrixPath, baseDir, cells); err != nil {
		return nil, newMatrixValidationError(err)
	}
	for i := range cells {
		cells[i].RawDir = resolveMatrixArtifactPath(baseDir, cells[i].RawDir)
		cells[i].FramedDir = resolveMatrixArtifactPath(baseDir, cells[i].FramedDir)
		for j := range cells[i].RawPaths {
			cells[i].RawPaths[j] = resolveMatrixArtifactPath(baseDir, cells[i].RawPaths[j])
			cells[i].FramedPaths[j] = resolveMatrixArtifactPath(baseDir, cells[i].FramedPaths[j])
		}
	}
	rawDir := resolveMatrixArtifactPath(baseDir, matrixPlan.Output.RawDir)
	if strings.TrimSpace(matrixPlan.Output.RawDir) == "" {
		rawDir = resolveMatrixArtifactPath(baseDir, defaultMatrixRawDir)
	}
	framedDir := resolveMatrixArtifactPath(baseDir, matrixPlan.Output.FramedDir)
	if strings.TrimSpace(matrixPlan.Output.FramedDir) == "" {
		framedDir = resolveMatrixArtifactPath(baseDir, defaultMatrixFramedDir)
	}
	reviewDir := resolveMatrixArtifactPath(baseDir, matrixPlan.Output.ReviewDir)
	if strings.TrimSpace(matrixPlan.Output.ReviewDir) == "" {
		reviewDir = resolveMatrixArtifactPath(baseDir, defaultMatrixReviewDir)
	}
	outputs = append(outputs, matrixReviewOutputPaths(reviewDir)...)
	if err := validateMatrixInputs(baseDir, matrixPlan.Inputs, outputs); err != nil {
		return nil, newMatrixValidationError(err)
	}
	var inputs []string
	if options.Resume {
		if len(matrixPlan.Inputs) == 0 {
			return nil, &MatrixValidationError{Flag: "--resume", Err: errors.New("--resume requires inputs in the matrix plan, such as the path of the built app")}
		}
		if options.ProgressPath != "" {
			if err := validateMatrixInputs(baseDir, matrixPlan.Inputs, []string{options.ProgressPath}); err != nil {
				return nil, &MatrixValidationError{Flag: "--progress-file", Err: err}
			}
		}
		if inputs, err = hashMatrixInputs(ctx, baseDir, matrixPlan.Inputs); err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
			return nil, newMatrixValidationError(err)
		}
	}
	planPath := matrixPath
	if strings.TrimSpace(planPath) == "" {
		planPath = matrixPlan.sourcePath
	}
	if absolutePlanPath, pathErr := filepath.Abs(planPath); pathErr == nil {
		planPath = absolutePlanPath
	}
	result := &MatrixResult{
		PlanPath:   planPath,
		BundleID:   base.App.BundleID,
		RawDir:     rawDir,
		FramedDir:  framedDir,
		ReviewDir:  reviewDir,
		Total:      len(cells),
		TotalCells: len(cells),
		Cells:      make([]MatrixCellResult, len(cells)),
	}
	for i, cell := range cells {
		result.Cells[i] = newMatrixCellResult(cell)
	}
	if options.PrepareProgress != nil {
		if err := options.PrepareProgress(outputs); err != nil {
			return nil, err
		}
	}

	deps := dependencies
	if options.Progress != nil {
		var progressMu sync.Mutex
		deps.progress = func(event MatrixProgressEvent) {
			progressMu.Lock()
			defer progressMu.Unlock()
			options.Progress(event)
		}
	}
	deps.emitProgress(MatrixProgressEvent{Event: "run_started", TotalCells: result.TotalCells})
	defer func() {
		for _, cell := range result.Cells {
			deps.emitProgress(MatrixProgressEvent{Event: "cell_finished", CellID: cell.ID, Attempt: cell.Attempts, Status: cell.Status, FailureStage: cell.FailureStage, FailureCode: cell.FailureCode})
		}
		deps.emitProgress(MatrixProgressEvent{Event: "run_finished", TotalCells: result.TotalCells, Status: result.Status})
	}()
	useDefaultDeviceCheck := deps.RunPlan == nil && deps.RunPlanRooted == nil && deps.Frame == nil && deps.FrameRooted == nil && deps.Appearance == nil && deps.CheckDevice == nil
	capturePlan, captureVariants := base, matrixPlan.ContentVariants
	if deps.RunPlan != nil || deps.RunPlanRooted != nil {
		capturePlan, captureVariants = &Plan{Defaults: base.Defaults}, []MatrixContentVariant{{}}
	}
	if deps.RunPlan == nil && deps.RunPlanRooted == nil {
		deps.RunPlanRooted = runPlanWithRoot
	}
	if deps.Frame == nil && deps.FrameRooted == nil {
		deps.FrameRooted = frameIntoRoot
	}
	if deps.Appearance == nil {
		deps.Appearance = &simctlMatrixAppearance{}
	}
	deviceFailures := make(map[string]matrixDeviceFailure)
	var preflightErr error
	var models map[string]string
	discoveryStarted := ctx.Err() == nil
	if deps.CheckDevice == nil && useDefaultDeviceCheck {
		deps.inventory = &matrixInventory{until: time.Now().Add(5 * time.Second), plan: matrixPlan}
		var failures map[string]matrixDeviceFailure
		failures, models, preflightErr = checkMatrixDevices(ctx, matrixPlan)
		for _, device := range matrixPlan.Devices {
			for _, udid := range device.simulators() {
				if failure, failed := failures[normalizeMatrixUDID(udid)]; failed {
					deviceFailures[device.ID] = failure
					break
				}
			}
		}
	} else if deps.CheckDevice != nil {
	checkDevices:
		for _, device := range matrixPlan.Devices {
			for _, udid := range device.simulators() {
				if err := deps.CheckDevice(ctx, MatrixDevice{ID: device.ID, UDID: udid}); err != nil {
					if isMatrixContextTermination(err) {
						preflightErr = err
						break checkDevices
					}
					deviceFailures[device.ID] = matrixDeviceFailure{
						Code:    matrixPreflightSimulatorNotReady,
						Message: "target simulator is not ready",
					}
				}
			}
		}
	}
	var captureToolErr error
	if preflightErr == nil && len(deviceFailures) < len(matrixPlan.Devices) {
		captureToolErr = checkMatrixCaptureTools(ctx, capturePlan, captureVariants)
		if isMatrixContextTermination(captureToolErr) {
			preflightErr = captureToolErr
			captureToolErr = nil
		} else if captureToolErr != nil {
			failure := matrixDeviceFailure{Code: "capture_tool_requirement", Message: "capture tool requirements are not met"}
			if errors.Is(captureToolErr, ErrAXeFrameworks) {
				failure = matrixDeviceFailure{Code: "axe_incompatible", Message: captureToolErr.Error()}
			}
			for _, device := range matrixPlan.Devices {
				if _, failed := deviceFailures[device.ID]; !failed {
					deviceFailures[device.ID] = failure
				}
			}
		}
	}
	if isMatrixContextTermination(preflightErr) {
		markMatrixCellsCanceled(result)
	} else {
		for index, cell := range cells {
			failure, failed := deviceFailures[cell.Device]
			if !failed {
				continue
			}
			result.Cells[index].Status = MatrixCellFailed
			result.Cells[index].FailureStage = "preflight"
			if failure.Code == "" {
				failure.Code = matrixPreflightSimulatorNotReady
			}
			if failure.Message == "" {
				failure.Message = "target simulator is not ready"
			}
			result.Cells[index].FailureCode = failure.Code
			result.Cells[index].Error = newMatrixCellError("preflight", failure.Code, failure.Message)
			setMatrixScreenshotStatuses(&result.Cells[index])
		}
	}
	runErr := errors.Join(preflightErr, captureToolErr)
	var outputRoots matrixOutputRoots
	var reviewRoot rootfs.Root
	var reviewRootReady bool
	var outputRootErr error
	var releaseOutputLocks func() error
	var outputLockErr error
	rawRoot, rawRootErr := openMatrixOutputRoot(rawDir)
	if rawRootErr != nil {
		outputRootErr = fmt.Errorf("create raw output directory: %w", rawRootErr)
	} else {
		rawOpened, rootOpenErr := rawRoot.OpenRoot()
		if rootOpenErr != nil {
			_ = rawRoot.Close()
			outputRootErr = fmt.Errorf("open raw output directory: %w", rootOpenErr)
		} else {
			defer func() { _ = rawRoot.Close() }()
			defer func() { _ = rawOpened.Close() }()
			outputRoots = matrixOutputRoots{raw: rawRoot, rawPath: rawDir}
			var framedRoot rootfs.Root
			var framedOpened *os.Root
			if matrixPlan.Output.Frame.Enabled {
				framedRoot, rootOpenErr = openMatrixOutputRoot(framedDir)
				if rootOpenErr != nil {
					outputRootErr = fmt.Errorf("create framed output directory: %w", rootOpenErr)
				} else {
					framedOpened, rootOpenErr = framedRoot.OpenRoot()
					if rootOpenErr != nil {
						_ = framedRoot.Close()
						outputRootErr = fmt.Errorf("open framed output directory: %w", rootOpenErr)
					} else {
						defer func() { _ = framedRoot.Close() }()
						defer func() { _ = framedOpened.Close() }()
						outputRoots.framed = framedRoot
						outputRoots.framedPath = framedDir
						outputRoots.hasFramed = true
					}
				}
			}
			var reviewOpened *os.Root
			if outputRootErr == nil {
				reviewRoot, rootOpenErr = openMatrixOutputRoot(reviewDir)
				if rootOpenErr != nil {
					outputRootErr = fmt.Errorf("create matrix review output directory: %w", rootOpenErr)
				} else {
					reviewOpened, rootOpenErr = reviewRoot.OpenRoot()
					if rootOpenErr != nil {
						_ = reviewRoot.Close()
						outputRootErr = fmt.Errorf("open matrix review output directory: %w", rootOpenErr)
					} else {
						reviewRootReady = true
						defer func() { _ = reviewRoot.Close() }()
						defer func() { _ = reviewOpened.Close() }()
					}
				}
			}
			if outputRootErr == nil {
				targets := []matrixOutputLockTarget{{root: rawRoot, opened: rawOpened}, {root: reviewRoot, opened: reviewOpened}}
				if matrixPlan.Output.Frame.Enabled {
					targets = append(targets, matrixOutputLockTarget{root: outputRoots.framed, opened: framedOpened})
				}
				lockCtx := ctx
				if discoveryStarted && isMatrixContextTermination(preflightErr) {
					var cancel context.CancelFunc
					lockCtx, cancel = matrixReviewLockContext(ctx)
					defer cancel()
				}
				releaseOutputLocks, outputLockErr = acquireMatrixOutputLocksForRoots(lockCtx, targets)
				if outputLockErr != nil {
					releaseOutputLocks = nil
				} else if matrixOutputLocksAcquiredForTest != nil {
					matrixOutputLocksAcquiredForTest()
				}
			}
		}
	}
	if outputLockErr != nil {
		outputRootErr = matrixLockError("output", outputLockErr)
	}
	if outputRootErr != nil {
		if isMatrixContextTermination(outputRootErr) {
			markMatrixCellsCanceled(result)
		} else {
			markMatrixOutputFailure(result)
		}
		if runErr == nil {
			runErr = outputRootErr
		} else {
			runErr = errors.Join(runErr, outputRootErr)
		}
	}
	if runErr == nil && options.Resume {
		if deps.resume, runErr = loadMatrixResume(ctx, reviewRoot, base, matrixPlan, cells, planned, inputs, models); runErr != nil {
			// Nothing ran, so keep the previous review.
			result.Status = MatrixCellFailed
			return nil, errors.Join(runErr, releaseOutputLocks())
		}
		for i, cell := range cells {
			if _, failed := deviceFailures[cell.Device]; failed {
				continue
			}
			if restored, ok := deps.resume.restore(ctx, cell, outputRoots); ok {
				result.Cells[i] = restored
			}
		}
	}
	if runErr == nil {
		runErr = executeMatrixCells(ctx, cells, deviceFailures, base, matrixPlan, concurrency, attempts, backoff, deps, outputRoots, result)
	}
	rawVerificationCtx := ctx
	if ctx.Err() != nil {
		rawVerificationCtx = context.WithoutCancel(ctx)
	}
	var retainedRawRoot, retainedFramedRoot *rootfs.Root
	if outputRoots.raw.Path() != "" {
		retainedRawRoot = &outputRoots.raw
	}
	if outputRoots.hasFramed && outputRoots.framed.Path() != "" {
		retainedFramedRoot = &outputRoots.framed
	}
	if rawErr := revalidateMatrixRawPathsWithRoot(rawVerificationCtx, result, matrixSubprocessTimeout, retainedRawRoot); rawErr != nil {
		if runErr == nil {
			runErr = rawErr
		} else {
			runErr = errors.Join(runErr, rawErr)
		}
	}
	framedVerificationCtx := ctx
	if ctx.Err() != nil {
		// A run can finish its last cell successfully and be canceled during
		// appearance restoration immediately afterward. Preserve those already
		// completed framed artifacts by verifying them with bounded per-artifact
		// contexts detached from the canceled caller. Cancellation that arrives
		// after verification starts still propagates through the live ctx above.
		framedVerificationCtx = context.WithoutCancel(ctx)
	}
	if framedErr := revalidateMatrixFramedPathsWithRoot(framedVerificationCtx, result, matrixSubprocessTimeout, retainedFramedRoot); framedErr != nil {
		if runErr == nil {
			runErr = framedErr
		} else {
			runErr = errors.Join(runErr, framedErr)
		}
	}
	countMatrixResultStatuses(result)
	if deps.resume != nil {
		result.ResumeStateErr = deps.resume.err
	}
	if matrixBeforeReviewPublishForTest != nil {
		matrixBeforeReviewPublishForTest()
	}
	reviewCtx := context.WithoutCancel(ctx)
	if outputLockErr == nil {
		review, reviewErr := publishMatrixReview(reviewCtx, result, reviewDir, reviewRoot, reviewRootReady, ctx)
		if reviewErr == nil {
			result.Review = review
		} else if runErr == nil {
			result.Status = MatrixCellFailed
			runErr = fmt.Errorf("write matrix review: %w", reviewErr)
		} else {
			result.Status = MatrixCellFailed
			runErr = errors.Join(runErr, fmt.Errorf("write matrix review: %w", reviewErr))
		}
	}
	if releaseOutputLocks != nil {
		releaseErr := releaseOutputLocks()
		if matrixOutputLockReleaseErrForTest != nil {
			releaseErr = errors.Join(releaseErr, matrixOutputLockReleaseErrForTest)
		}
		if releaseErr != nil {
			lockErr := matrixLockError("output release", releaseErr)
			if result.Status == MatrixCellSuccess {
				result.Status = MatrixCellFailed
			}
			if runErr == nil {
				runErr = lockErr
			} else {
				runErr = errors.Join(runErr, lockErr)
			}
			if republished, republishErr := publishMatrixReview(reviewCtx, result, reviewDir, reviewRoot, reviewRootReady, ctx); republishErr == nil {
				result.Review = republished
			} else {
				runErr = errors.Join(runErr, fmt.Errorf("write matrix review: %w", republishErr))
			}
		}
	}
	return result, runErr
}

func publishMatrixReview(ctx context.Context, result *MatrixResult, reviewDir string, reviewRoot rootfs.Root, reviewRootReady bool, lockCtx context.Context) (*MatrixReviewResult, error) {
	reviewRequest := MatrixReviewRequest{Result: result, OutputDir: reviewDir, LockContext: lockCtx}
	if reviewRootReady {
		if err := verifyMatrixRetainedOutputRoot(reviewRoot); err != nil {
			return nil, err
		}
		return generateMatrixReviewWithRoot(ctx, reviewRequest, reviewRoot)
	}
	return GenerateMatrixReview(ctx, reviewRequest)
}

func resolveMatrixExecution(execution MatrixExecution, options MatrixOptions) (int, int, time.Duration, error) {
	concurrency := execution.MaxConcurrency
	if options.MaxConcurrencySet || options.MaxConcurrency != 0 {
		concurrency = options.MaxConcurrency
	}
	if concurrency == 0 && !options.MaxConcurrencySet {
		concurrency = defaultMatrixConcurrency
	}
	if concurrency < 1 || concurrency > maxMatrixConcurrency {
		return 0, 0, 0, fmt.Errorf("max concurrency must be between 1 and %d", maxMatrixConcurrency)
	}
	attempts := execution.MaxAttempts
	if options.MaxAttemptsSet || options.MaxAttempts != 0 {
		attempts = options.MaxAttempts
	}
	if attempts == 0 && !options.MaxAttemptsSet {
		attempts = defaultMatrixAttempts
	}
	if attempts < 1 || attempts > maxMatrixAttempts {
		return 0, 0, 0, fmt.Errorf("max attempts must be between 1 and %d", maxMatrixAttempts)
	}
	if int64(execution.RetryBackoffMS) > maxMatrixRetryBackoffMS {
		return 0, 0, 0, errors.New("retry backoff milliseconds exceeds maximum duration")
	}
	backoff := time.Duration(execution.RetryBackoffMS) * time.Millisecond
	if strings.TrimSpace(execution.RetryBackoff) != "" {
		parsed, err := time.ParseDuration(strings.TrimSpace(execution.RetryBackoff))
		if err != nil {
			return 0, 0, 0, errors.New("retry backoff must be a valid duration")
		}
		backoff = parsed
	}
	if options.RetryBackoffSet || options.RetryBackoff != 0 {
		backoff = options.RetryBackoff
	}
	if backoff < 0 {
		return 0, 0, 0, errors.New("retry backoff must be >= 0")
	}
	return concurrency, attempts, backoff, nil
}

func executeMatrixCells(ctx context.Context, cells []MatrixCell, deviceFailures map[string]matrixDeviceFailure, base *Plan, matrixPlan *MatrixPlan, concurrency, attempts int, backoff time.Duration, deps MatrixDependencies, outputRoots matrixOutputRoots, result *MatrixResult) error {
	var queues []*matrixSimulatorQueue
	for _, device := range matrixPlan.Devices {
		if _, failed := deviceFailures[device.ID]; failed {
			continue
		}
		pool := &matrixCellPool{simulators: len(device.simulators())}
		for index, cell := range cells {
			if cell.Device == device.ID && !result.Cells[index].Skipped {
				cells[index].pool = pool
				pool.pending = append(pool.pending, index)
			}
		}
		for i, udid := range device.simulators() {
			q := &matrixSimulatorQueue{udid: udid, pool: pool}
			if len(device.UDIDs) > 0 {
				q.name = fmt.Sprintf("udids[%d]", i)
			}
			queues = append(queues, q)
		}
	}
	jobs := make(chan *matrixSimulatorQueue, len(queues))
	for _, q := range queues {
		jobs <- q
	}
	var workers sync.WaitGroup
	for range min(concurrency, len(queues)) {
		workers.Go(func() {
			skipped := 0
			for ctx.Err() == nil {
				var q *matrixSimulatorQueue
				select {
				case q = <-jobs:
				default:
					return
				}
				for q.pool.hasPending(q) && ctx.Err() == nil {
					var index int
					// Only a pool's last simulator may block on its lock: while others
					// remain, they can finish the cells this one waits to take.
					if matrixPoolPendingForTest != nil {
						matrixPoolPendingForTest(q.udid, q.pool)
					}
					if len(jobs) == 0 && q.pool.isLastSimulator() {
						var ok bool
						// The simulator that just left may have taken the last cell.
						if index, ok = q.pool.take(); !ok {
							continue
						}
						cell := cells[index]
						cell.UDID = q.udid
						result.Cells[index] = executeMatrixCell(ctx, cell, base, matrixPlan, attempts, backoff, deps, outputRoots, &q.guard)
					} else {
						started := time.Now()
						release, err := acquireMatrixGlobalLock(ctx, "simulator:"+normalizeMatrixUDID(q.udid), false)
						if errors.Is(err, errMatrixLockBusy) {
							jobs <- q
							skipped++
							if skipped >= len(jobs) {
								if waitContext(ctx, matrixReviewLockPollInterval) != nil {
									return
								}
								skipped = 0
							}
							break
						}
						var ok bool
						if index, ok = q.pool.take(); !ok {
							if release != nil {
								_ = release()
							}
							continue
						}
						cell := cells[index]
						cell.UDID = q.udid
						result.Cells[index] = runMatrixCellAfterLock(ctx, cell, base, matrixPlan, attempts, backoff, deps, outputRoots, &q.guard, started, release, err)
					}
					if earlier := cells[index].earlier; earlier != nil {
						result.Cells[index].DurationMS += earlier.DurationMS
						result.Cells[index].SimulatorLockWaitMS += earlier.SimulatorLockWaitMS
					}
					deps.resume.record(result.Cells[index])
					skipped = 0
					failed := result.Cells[index]
					if !q.guard.blocked && !matrixSimulatorFailed(failed) {
						continue
					}
					// The cell's attempts are shared by all simulators that try it.
					stopped := q.name != "" && (matrixSimulatorFailed(failed) || deps.inventory.stopped(ctx, q.udid)) && ctx.Err() == nil
					spent := failed.Attempts >= attempts
					left := failed.leftPool || q.pool.leave()
					if left && stopped && !spent {
						cells[index].earlier = &failed
						for _, waiting := range q.pool.giveBack(index) {
							jobs <- waiting
						}
					} else if stopped && spent && !failed.simulatorNotReady {
						result.Cells[index].Error = newMatrixCellError(failed.FailureStage, failed.FailureCode, "pool simulator "+q.name+" stopped during the last attempt")
					}
					if left {
						break
					}
				}
			}
		})
	}
	workers.Wait()
	if ctx.Err() != nil {
		canceledCells := false
		for i := range result.Cells {
			if result.Cells[i].Status != MatrixCellCanceled {
				continue
			}
			canceledCells = true
			if result.Cells[i].Attempts == 0 {
				result.Cells[i].FailureStage = "execution"
				result.Cells[i].FailureCode = "canceled"
				result.Cells[i].Error = newMatrixCellError("execution", "canceled", "cell canceled")
			}
		}
		if canceledCells {
			return ctx.Err()
		}
	}
	for _, cell := range result.Cells {
		if cell.Status == MatrixCellFailed || cell.Status == MatrixCellCleanupFailed {
			return errors.New("one or more matrix cells failed")
		}
	}
	return nil
}

type matrixSimulatorQueue struct {
	udid string
	// name is the simulator's place in the plan's pool. Results use it because
	// they must not contain UDIDs. It is empty without a pool.
	name  string
	pool  *matrixCellPool
	guard matrixSimulatorGuard
}

// matrixCellPool holds the cells that a device's simulators share.
type matrixCellPool struct {
	mu         sync.Mutex
	pending    []int
	simulators int
	// idle simulators ran out of cells. A cell that is moved wakes them.
	idle []*matrixSimulatorQueue
}

// hasPending reports whether cells are left for q, which is idle otherwise.
func (p *matrixCellPool) hasPending(q *matrixSimulatorQueue) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.pending) == 0 {
		p.idle = append(p.idle, q)
		return false
	}
	return true
}

func (p *matrixCellPool) isLastSimulator() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.simulators == 1
}

func (p *matrixCellPool) take() (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.pending) == 0 {
		return 0, false
	}
	index := p.pending[0]
	p.pending = p.pending[1:]
	return index, true
}

// leave retires a broken simulator so it can't fail cells that the others can
// still capture. The last one stays, so every cell gets a result.
func (p *matrixCellPool) leave() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.simulators == 1 {
		return false
	}
	p.simulators--
	return true
}

// giveBack returns the cell of a simulator that left the pool, and the idle
// simulators that must be scheduled again.
func (p *matrixCellPool) giveBack(index int) (idle []*matrixSimulatorQueue) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pending = append(p.pending, index)
	idle, p.idle = p.idle, nil
	return idle
}

func matrixSimulatorFailed(cell MatrixCellResult) bool {
	return cell.FailureStage == "appearance" || cell.simulatorNotReady
}

func isMatrixContextTermination(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
