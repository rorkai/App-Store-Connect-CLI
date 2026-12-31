package notarization

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/rootfs"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/secureopen"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

// uploadUnconfirmedHint covers every answer and a lost one, because the
// storage can save the file and still fail to say so. Its arguments are the
// command prefix and the submission ID.
const uploadUnconfirmedHint = "Apple's upload storage did not confirm the file. Check %s notarization status --id %s before submitting it again."

var (
	runStaplerStaple              = localxcode.StapleWithVerifier
	runStaplerValidate            = localxcode.ValidateWithVerifier
	validateStaplerDetailsFn      = validateStaplerTargetDetails
	openStaplerTargetDirFn        = openStaplerTargetDir
	checkStaplerTargetContainedFn = func(root rootfs.Root, relative string) error {
		return root.CheckContained(relative)
	}
	probeStaplerTargetKindFn      = probeStaplerTargetKind
	openStaplerLexicalDirectoryFn = openStaplerSearchableDirectoryNoFollow
	openStaplerTargetDirectoryFn  = func(root rootfs.Root, relative string) (*os.File, error) {
		return root.OpenDir(relative)
	}
	openStaplerTargetFileFn = func(root rootfs.Root, relative string) (*os.File, error) {
		return root.OpenFile(relative)
	}
	// statStaplerWorkingDirectoryPathFn is a narrow test seam for distinguishing
	// a vanished/replaced cwd from an operational path-inspection failure.
	statStaplerWorkingDirectoryPathFn = os.Stat
	// afterStaplerPathResolutionFn is a narrow test seam for cwd replacement
	// races between resolving a relative path and opening the selected target.
	// Production leaves it nil.
	afterStaplerPathResolutionFn func()
)

// SetOpenStaplerLexicalDirectoryForTesting replaces the rooted directory open
// used to validate a raw lexical parent before filepath.Clean can erase it.
// It exists so command-level tests can exercise traversal failures without
// depending on host permissions or filesystem behavior.
func SetOpenStaplerLexicalDirectoryForTesting(fn func(string) (*os.File, error)) func() {
	previous := openStaplerLexicalDirectoryFn
	if fn == nil {
		openStaplerLexicalDirectoryFn = openStaplerSearchableDirectoryNoFollow
	} else {
		openStaplerLexicalDirectoryFn = fn
	}
	return func() {
		openStaplerLexicalDirectoryFn = previous
	}
}

// SetValidateStaplerTargetForTesting replaces target validation and returns a
// restore function. It exists so command-level tests can exercise filesystem
// failures without depending on host permissions or filesystem behavior.
func SetValidateStaplerTargetForTesting(fn func(string) (string, error)) func() {
	previousDetails := validateStaplerDetailsFn
	if fn == nil {
		validateStaplerDetailsFn = validateStaplerTargetDetails
	} else {
		validateStaplerDetailsFn = func(pathValue string) (*validatedStaplerTarget, error) {
			validatedPath, err := fn(pathValue)
			if err != nil {
				return nil, err
			}
			return validateStaplerTargetDetails(validatedPath)
		}
	}
	return func() {
		validateStaplerDetailsFn = previousDetails
	}
}

type singleStringValue struct {
	flagName string
	value    string
	set      bool
}

func bindSingleStringFlag(fs *flag.FlagSet, name, usage string) *singleStringValue {
	value := &singleStringValue{flagName: name}
	fs.Var(value, name, usage)
	return value
}

func (v *singleStringValue) String() string {
	if v == nil {
		return ""
	}
	return v.value
}

func (v *singleStringValue) Set(value string) error {
	if v.set {
		return fmt.Errorf("--%s specified multiple times; pass one value", v.flagName)
	}
	v.value = value
	v.set = true
	return nil
}

// NewNotarizationCommand returns the notarization command group on d.
func NewNotarizationCommand(d *shared.Deps) *ffcli.Command {
	return &ffcli.Command{
		Name:       "notarization",
		ShortUsage: "asc notarization <subcommand> [flags]",
		ShortHelp:  "Manage macOS notarization submissions.",
		LongHelp: `Package macOS apps locally and manage submissions via the Apple Notary API.

Examples:
  asc notarization package --file ./MyApp.app --output-path ./MyApp.zip
  asc notarization submit --file ./MyApp.zip
  asc notarization submit --file ./MyApp.zip --wait
  asc notarization staple --file ./MyApp.dmg --confirm
  asc notarization validate --file ./MyApp.dmg
  asc notarization status --id "SUBMISSION_ID"
  asc notarization log --id "SUBMISSION_ID"
  asc notarization list`,
		UsageFunc: d.DefaultUsageFunc,
		Subcommands: []*ffcli.Command{
			packageCommand(d),
			submitCommand(d),
			stapleCommand(d),
			validateStapleCommand(d),
			statusCommand(d),
			logCommand(d),
			listCommand(d),
		},
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

// stapleCommand returns the local ticket stapling subcommand.
func stapleCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("notarization staple", flag.ExitOnError)

	filePath := bindSingleStringFlag(fs, "file", "Path to a notarized app bundle, disk image, or signed flat package (required; zip files must be recreated after stapling)")
	confirm := fs.Bool("confirm", false, "Confirm in-place ticket stapling (required)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "staple",
		ShortUsage: "asc notarization staple --file <path> --confirm [flags]",
		ShortHelp:  "Attach and validate a macOS notarization ticket locally.",
		LongHelp: `Attach Apple's notarization ticket to a local macOS artifact and
validate it immediately afterward. The target must be a notarized app bundle,
UDIF disk image, or signed flat installer package. ZIP archives cannot be
stapled directly; staple the contained item and recreate the archive. This
command runs on macOS only and Apple's stapler may require network access.

Examples:
  asc notarization staple --file ./MyApp.dmg --confirm
  asc notarization staple --file ./MyApp.pkg --confirm --output json
  asc notarization staple --file ./MyApp.app --confirm --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				return d.UsageError("notarization staple does not accept positional arguments")
			}
			if err := d.RequireConfirm(*confirm); err != nil {
				return err
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}
			target, err := validateStaplerDetailsFn(staplerTargetPath(d, filePath.String()))
			if err != nil {
				if isStaplerTargetUsageError(err) {
					return d.UsageErr(fmt.Errorf("notarization staple: %w", err))
				}
				return reportStaplerTargetFilesystemFailure(d.IO.ErrOut, "staple", err)
			}
			if target == nil {
				return reportStaplerTargetFilesystemFailure(d.IO.ErrOut, "staple", nil)
			}
			defer target.close()
			pathValue := target.path
			if err := target.verifyIdentity("before stapling"); err != nil {
				return reportStaplerTargetStageFailure(d.IO.ErrOut, "staple", "before stapling", err)
			}

			var expectedInventory staplerDirectoryInventory
			inventoryCaptured := false
			var expectedFingerprint staplerRegularFileFingerprint
			fingerprintCaptured := false
			result, runErr := runStaplerStaple(ctx, pathValue, d.IO.ErrOut, func(operation localxcode.StaplerOperation, before bool) error {
				stage := staplerStageDescription(operation, before)
				if err := target.verifyIdentity(stage); err != nil {
					return err
				}
				if !target.directory {
					switch {
					case operation == localxcode.StaplerOperationStaple && before:
						if _, err := target.captureRegularFileFingerprintAtStage(ctx, "before stapling"); err != nil {
							return err
						}
					case operation == localxcode.StaplerOperationStaple && !before:
						fingerprint, err := target.captureRegularFileFingerprintAtStage(ctx, "after stapling")
						if err != nil {
							return err
						}
						expectedFingerprint = fingerprint
						fingerprintCaptured = true
					case operation == localxcode.StaplerOperationValidate:
						if !fingerprintCaptured {
							return &staplerTargetVerifyError{stage: stage, err: errors.New("artifact file fingerprint is unavailable")}
						}
						return target.verifyRegularFileFingerprint(ctx, expectedFingerprint, stage)
					}
					return nil
				}
				switch {
				case operation == localxcode.StaplerOperationStaple && before:
					if _, err := target.captureDirectoryInventoryAtStage(ctx, "before stapling"); err != nil {
						return err
					}
				case operation == localxcode.StaplerOperationStaple && !before:
					inventory, err := target.captureDirectoryInventoryAtStage(ctx, "after stapling")
					if err != nil {
						return err
					}
					expectedInventory = inventory
					inventoryCaptured = true
				case operation == localxcode.StaplerOperationValidate && before:
					if !inventoryCaptured {
						return &staplerTargetVerifyError{stage: "before validation", err: errors.New("artifact directory inventory is unavailable")}
					}
					return target.verifyDirectoryInventory(ctx, expectedInventory, "before validation")
				case operation == localxcode.StaplerOperationValidate && !before:
					if !inventoryCaptured {
						return &staplerTargetVerifyError{stage: "after validation", err: errors.New("artifact directory inventory is unavailable")}
					}
					return target.verifyDirectoryInventory(ctx, expectedInventory, "after validation")
				}
				return nil
			})
			var partialErr *localxcode.StaplerPartialMutationError
			if runErr != nil && errors.As(runErr, &partialErr) {
				return reportStaplerFailure(d.IO.ErrOut, "staple", runErr)
			}
			stageErr := target.verifyIdentity("after stapling")
			if stageErr != nil {
				if runErr != nil {
					stageErr = errors.Join(runErr, stageErr)
				}
				return reportStaplerTargetStageFailure(d.IO.ErrOut, "staple", "after stapling", stageErr)
			}
			if runErr != nil && isStaplerTargetStageError(runErr) {
				return reportStaplerTargetStageFailure(d.IO.ErrOut, "staple", "after stapling", runErr)
			}
			if runErr != nil {
				return reportStaplerFailure(d.IO.ErrOut, "staple", runErr)
			}
			if result == nil {
				return reportStaplerFailure(d.IO.ErrOut, "staple", errors.New("local stapler returned no result"))
			}
			if !result.Stapled || !result.Validated {
				return reportStaplerFailure(d.IO.ErrOut, "staple", errors.New("local stapler did not report a verified ticket"))
			}
			return d.PrintOutput(&asc.NotarizationStapleResult{
				FilePath:  pathValue,
				Operation: "staple",
				Stapled:   result.Stapled,
				Validated: result.Validated,
			}, *output.Output, *output.Pretty)
		},
	}
}

// validateStapleCommand returns the local ticket validation subcommand.
func validateStapleCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("notarization validate", flag.ExitOnError)

	filePath := bindSingleStringFlag(fs, "file", "Path to an artifact with an existing notarization ticket (required; zip files must be validated after recreating them)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "validate",
		ShortUsage: "asc notarization validate --file <path> [flags]",
		ShortHelp:  "Validate a stapled macOS notarization ticket locally.",
		LongHelp: `Validate an existing stapled ticket on a local macOS artifact.
The target must be a notarized app bundle, UDIF disk image, or signed flat
installer package. ZIP archives cannot be validated directly; validate the
contained item after recreating the archive. This command never mutates the
target, runs on macOS only, and Apple's stapler may require network access.

Examples:
  asc notarization validate --file ./MyApp.dmg
  asc notarization validate --file ./MyApp.pkg --output json
  asc notarization validate --file ./MyApp.app --output markdown`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				return d.UsageError("notarization validate does not accept positional arguments")
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}
			target, err := validateStaplerDetailsFn(staplerTargetPath(d, filePath.String()))
			if err != nil {
				if isStaplerTargetUsageError(err) {
					return d.UsageErr(fmt.Errorf("notarization validate: %w", err))
				}
				return reportStaplerTargetFilesystemFailure(d.IO.ErrOut, "validate", err)
			}
			if target == nil {
				return reportStaplerTargetFilesystemFailure(d.IO.ErrOut, "validate", nil)
			}
			defer target.close()
			pathValue := target.path
			if err := target.verifyIdentity("before validation"); err != nil {
				return reportStaplerTargetStageFailure(d.IO.ErrOut, "validate", "before validation", err)
			}

			var expectedInventory staplerDirectoryInventory
			inventoryCaptured := false
			var expectedFingerprint staplerRegularFileFingerprint
			fingerprintCaptured := false
			result, runErr := runStaplerValidate(ctx, pathValue, d.IO.ErrOut, func(operation localxcode.StaplerOperation, before bool) error {
				stage := staplerStageDescription(operation, before)
				if err := target.verifyIdentity(stage); err != nil {
					return err
				}
				if !target.directory {
					switch {
					case operation == localxcode.StaplerOperationValidate && before:
						fingerprint, err := target.captureRegularFileFingerprintAtStage(ctx, "before validation")
						if err != nil {
							return err
						}
						expectedFingerprint = fingerprint
						fingerprintCaptured = true
					case operation == localxcode.StaplerOperationValidate && !before:
						if !fingerprintCaptured {
							return &staplerTargetVerifyError{stage: stage, err: errors.New("artifact file fingerprint is unavailable")}
						}
						return target.verifyRegularFileFingerprint(ctx, expectedFingerprint, "after validation")
					}
					return nil
				}
				switch {
				case operation == localxcode.StaplerOperationValidate && before:
					inventory, err := target.captureDirectoryInventoryAtStage(ctx, "before validation")
					if err != nil {
						return err
					}
					expectedInventory = inventory
					inventoryCaptured = true
				case operation == localxcode.StaplerOperationValidate && !before:
					if !inventoryCaptured {
						return &staplerTargetVerifyError{stage: "after validation", err: errors.New("artifact directory inventory is unavailable")}
					}
					return target.verifyDirectoryInventory(ctx, expectedInventory, "after validation")
				}
				return nil
			})
			stageErr := target.verifyIdentity("after validation")
			if stageErr != nil {
				if runErr != nil {
					stageErr = errors.Join(runErr, stageErr)
				}
				return reportStaplerTargetStageFailure(d.IO.ErrOut, "validate", "after validation", stageErr)
			}
			if runErr != nil && isStaplerTargetStageError(runErr) {
				return reportStaplerTargetStageFailure(d.IO.ErrOut, "validate", "after validation", runErr)
			}
			if runErr != nil {
				return reportStaplerFailure(d.IO.ErrOut, "validate", runErr)
			}
			if result == nil {
				return reportStaplerFailure(d.IO.ErrOut, "validate", errors.New("local stapler returned no result"))
			}
			if !result.Validated {
				return reportStaplerFailure(d.IO.ErrOut, "validate", errors.New("local stapler did not report a valid ticket"))
			}
			return d.PrintOutput(&asc.NotarizationValidateResult{
				FilePath:  pathValue,
				Operation: "validate",
				Validated: result.Validated,
			}, *output.Output, *output.Pretty)
		},
	}
}

// staplerTargetPath is pathValue under d's working directory when that is not
// the process one. It keeps the value's separators and dot components, which
// decide what the target checks accept and are lost by d.OSPath's join.
func staplerTargetPath(d *shared.Deps, pathValue string) string {
	if strings.TrimSpace(pathValue) == "" || filepath.IsAbs(pathValue) || d.OSPath(pathValue) == pathValue {
		return pathValue
	}
	workingDirectory, err := d.Getwd()
	if err != nil {
		return pathValue
	}
	return strings.TrimRight(workingDirectory, string(filepath.Separator)) + string(filepath.Separator) + pathValue
}

type staplerTargetUsageError struct {
	err error
}

func (e *staplerTargetUsageError) Error() string {
	if e == nil || e.err == nil {
		return "invalid notarization artifact target"
	}
	return e.err.Error()
}

func (e *staplerTargetUsageError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func newStaplerTargetUsageError(err error) error {
	if err == nil {
		return nil
	}
	return &staplerTargetUsageError{err: err}
}

func isStaplerTargetUsageError(err error) bool {
	var usageErr *staplerTargetUsageError
	return errors.As(err, &usageErr)
}

func validateStaplerTarget(pathValue string) (string, error) {
	target, err := validateStaplerTargetDetails(pathValue)
	if err != nil {
		return "", err
	}
	target.close()
	return target.path, nil
}

type validatedStaplerTarget struct {
	path     string
	root     rootfs.Root
	relative string
	// workingDirectory is retained for relative operator paths. Holding the
	// descriptor prevents the original cwd identity from being recycled while
	// the command runs; workingDirectoryPath is checked before every stage so a
	// renamed/replaced cwd cannot redirect the child pathname to another tree.
	workingDirectory     *os.File
	workingDirectoryPath string
	directory            bool
	identity             os.FileInfo
	// handle stays open for the whole operation. Retaining the descriptor
	// keeps the artifact's inode allocated, so a replacement cannot receive
	// the recycled file ID and then satisfy os.SameFile against the recorded
	// identity. The retained rootfs.Root pins only the filesystem root.
	handle *os.File
	// regularAccess is populated only when a regular file must be traversed
	// through search-only parent descriptors. Directory bundles continue to use
	// rootfs.Root so their read/inventory semantics remain unchanged.
	regularAccess *staplerRegularFileAccess
}

func (target *validatedStaplerTarget) close() {
	if target == nil {
		return
	}
	if target.regularAccess != nil {
		_ = target.regularAccess.close()
	} else if target.handle != nil {
		_ = target.handle.Close()
	}
	if target.workingDirectory != nil {
		_ = target.workingDirectory.Close()
	}
	if target.regularAccess == nil {
		_ = target.root.Close()
	}
}

// pinnedIdentity reports the retained descriptor's current metadata. It fails
// when the artifact handle was not retained, which would leave the recorded
// identity vulnerable to inode reuse.
func (target *validatedStaplerTarget) pinnedIdentity() (os.FileInfo, error) {
	if target == nil || target.handle == nil {
		return nil, errors.New("artifact target descriptor is not retained")
	}
	return target.handle.Stat()
}

type staplerTargetIdentityError struct {
	stage string
}

func (e *staplerTargetIdentityError) Error() string {
	if e == nil || e.stage == "" {
		return "artifact target changed"
	}
	return "artifact target changed " + e.stage
}

// staplerTargetVerifyError marks a stage boundary that could not be evaluated
// because reopening or inspecting the artifact failed operationally. It is
// deliberately distinct from staplerTargetIdentityError: a revoked permission,
// a descriptor limit, or an I/O error must not be reported to the operator as
// a replaced artifact, because the corrective action differs.
type staplerTargetVerifyError struct {
	stage string
	err   error
}

func (e *staplerTargetVerifyError) Error() string {
	if e == nil || e.stage == "" {
		return "could not verify artifact target"
	}
	return "could not verify artifact target " + e.stage
}

func (e *staplerTargetVerifyError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func (target *validatedStaplerTarget) verifyIdentity(stage string) error {
	if target == nil || target.identity == nil {
		return &staplerTargetIdentityError{stage: stage}
	}
	if err := target.verifyWorkingDirectory(); err != nil {
		if errors.Is(err, errStaplerWorkingDirectoryChanged) {
			return &staplerTargetIdentityError{stage: stage}
		}
		return &staplerTargetVerifyError{stage: stage, err: err}
	}
	pinned, err := target.pinnedIdentity()
	if err != nil {
		return &staplerTargetVerifyError{stage: stage, err: err}
	}
	if !os.SameFile(target.identity, pinned) {
		return &staplerTargetIdentityError{stage: stage}
	}
	opened, err := target.open()
	if err != nil {
		return target.classifyStageOpenFailure(stage, err)
	}
	defer opened.Close()
	current, err := opened.Stat()
	if err != nil {
		return &staplerTargetVerifyError{stage: stage, err: err}
	}
	if !os.SameFile(target.identity, current) || current.IsDir() != target.directory || (!target.directory && !current.Mode().IsRegular()) {
		return &staplerTargetIdentityError{stage: stage}
	}
	return nil
}

// classifyStageOpenFailure decides whether a failed stage reopen proves the
// target changed or only that the filesystem could not be inspected. It probes
// the final component with a rooted no-follow Lstat rather than reading the
// open error's text, so a vanished target, a kind flip, or a replacement by a
// symlink stays an identity failure while every other cause stays operational.
func (target *validatedStaplerTarget) classifyStageOpenFailure(stage string, openErr error) error {
	info, probeErr := target.probeKind()
	if probeErr != nil {
		if errors.Is(probeErr, errStaplerWorkingDirectoryChanged) ||
			errors.Is(probeErr, rootfs.ErrSymlink) ||
			errors.Is(probeErr, errStaplerTargetRaced) {
			return &staplerTargetIdentityError{stage: stage}
		}
		if errors.Is(probeErr, os.ErrNotExist) || errors.Is(probeErr, syscall.ENOTDIR) {
			return &staplerTargetIdentityError{stage: stage}
		}
		return &staplerTargetVerifyError{stage: stage, err: probeErr}
	}
	if info == nil {
		return &staplerTargetIdentityError{stage: stage}
	}
	// A non-directory target was validated as a regular file. If the current
	// no-follow probe sees a FIFO, socket, device, or symlink instead, that is a
	// stage-specific replacement rather than an inability to inspect the
	// filesystem, even when the subsequent open reports an operational error.
	if !target.directory && !info.Mode().IsRegular() {
		return &staplerTargetIdentityError{stage: stage}
	}
	if info.IsDir() != target.directory {
		return &staplerTargetIdentityError{stage: stage}
	}
	if errors.Is(openErr, rootfs.ErrSymlink) || errors.Is(openErr, errStaplerTargetRaced) {
		return &staplerTargetIdentityError{stage: stage}
	}
	return &staplerTargetVerifyError{stage: stage, err: openErr}
}

func staplerStageDescription(operation localxcode.StaplerOperation, before bool) string {
	if before {
		return "before " + string(operation)
	}
	return "after " + string(operation)
}

func (target *validatedStaplerTarget) open() (*os.File, error) {
	if target == nil {
		return nil, errors.New("artifact target is missing")
	}
	if target.directory {
		return openStaplerTargetDirectoryFn(target.root, target.relative)
	}
	if target.regularAccess != nil {
		return target.regularAccess.open()
	}
	return openStaplerTargetFileFn(target.root, target.relative)
}

func (target *validatedStaplerTarget) probeKind() (os.FileInfo, error) {
	if target == nil {
		return nil, errors.New("artifact target is missing")
	}
	if err := target.verifyWorkingDirectory(); err != nil {
		return nil, err
	}
	if target.regularAccess != nil {
		return target.regularAccess.probe()
	}
	return probeStaplerTargetKindFn(target.root, target.relative)
}

func (target *validatedStaplerTarget) verifyWorkingDirectory() error {
	if target == nil || target.workingDirectory == nil {
		return nil
	}
	return verifyStaplerWorkingDirectory(target.workingDirectory, target.workingDirectoryPath)
}

var errStaplerWorkingDirectoryChanged = errors.New("current working directory changed during artifact validation")

func verifyStaplerWorkingDirectory(handle *os.File, pathValue string) error {
	if handle == nil || pathValue == "" {
		return nil
	}
	expected, err := handle.Stat()
	if err != nil {
		return fmt.Errorf("stat retained current working directory: %w", err)
	}
	if !expected.IsDir() {
		return errors.New("retained current working directory is not a directory")
	}
	current, err := statStaplerWorkingDirectoryPathFn(pathValue)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return errStaplerWorkingDirectoryChanged
		}
		return fmt.Errorf("stat current working directory path: %w", err)
	}
	if !current.IsDir() || !os.SameFile(expected, current) {
		return errStaplerWorkingDirectoryChanged
	}
	return nil
}

// errStaplerTargetRaced marks a target that changed between the kind probe and
// the open that followed it. The probe already proved the semantic
// preconditions, so a later disagreement is an operational race rather than
// invalid operator input.
var errStaplerTargetRaced = errors.New("artifact target changed during inspection")

// errStaplerSearchFallbackEligible marks an EACCES returned by the default
// rooted traversal. Test seams and arbitrary operational EACCES values do not
// carry this marker, so they cannot accidentally bypass their injected
// behavior through the search-only capability.
var errStaplerSearchFallbackEligible = errors.New("rooted traversal denied search fallback")

// staplerTargetWrongKindError reports that the final component exists but is
// not a directory bundle. It carries the probed identity so the caller can
// both decide between the regular-file fallback and a semantic rejection and
// bind the later open to the same filesystem object without matching error
// text.
type staplerTargetWrongKindError struct {
	info os.FileInfo
}

func (*staplerTargetWrongKindError) Error() string {
	return "stapler target is not a directory"
}

type staplerTargetDirectoryOpenError struct {
	err error
}

func (*staplerTargetDirectoryOpenError) Error() string {
	return "opening stapler target directory failed"
}

func (e *staplerTargetDirectoryOpenError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// staplerTargetTraversalError marks failures while checking the path leading
// to the final artifact component. A traversal failure must remain
// operational, even when its underlying syscall happens to be ENOTDIR; only
// a successful final-component kind probe may authorize file fallback.
type staplerTargetTraversalError struct {
	err error
}

func (*staplerTargetTraversalError) Error() string {
	return "checking stapler target path failed"
}

func (e *staplerTargetTraversalError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func probeStaplerTargetKind(root rootfs.Root, relative string) (os.FileInfo, error) {
	rooted, err := root.OpenRoot()
	if err != nil {
		if errors.Is(err, syscall.EACCES) {
			return nil, fmt.Errorf("%w: %w", errStaplerSearchFallbackEligible, err)
		}
		return nil, err
	}
	info, err := rooted.Lstat(relative)
	closeErr := rooted.Close()
	if err != nil {
		if errors.Is(err, syscall.EACCES) {
			return nil, fmt.Errorf("%w: %w", errStaplerSearchFallbackEligible, err)
		}
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return info, nil
}

// openStaplerTargetDir classifies the final component through a rooted
// no-follow Lstat before opening a directory. This keeps the regular-file
// fallback tied to an explicit local result rather than parsing an arbitrary
// operational error string returned by a directory open.
func openStaplerTargetDir(root rootfs.Root, relative string) (*os.File, error) {
	if err := checkStaplerTargetContainedFn(root, relative); err != nil {
		if errors.Is(err, syscall.EACCES) {
			err = fmt.Errorf("%w: %w", errStaplerSearchFallbackEligible, err)
		}
		return nil, &staplerTargetTraversalError{err: err}
	}
	info, err := probeStaplerTargetKindFn(root, relative)
	if err != nil {
		return nil, &staplerTargetTraversalError{err: err}
	}
	if info == nil {
		return nil, errors.New("stapler target kind probe returned no result")
	}
	if !info.IsDir() {
		return nil, &staplerTargetWrongKindError{info: info}
	}
	opened, err := openStaplerTargetDirectoryFn(root, relative)
	if err != nil {
		return nil, &staplerTargetDirectoryOpenError{err: err}
	}
	openedInfo, err := opened.Stat()
	if err != nil {
		_ = opened.Close()
		return nil, &staplerTargetDirectoryOpenError{err: err}
	}
	if !openedInfo.IsDir() || !os.SameFile(info, openedInfo) {
		_ = opened.Close()
		return nil, &staplerTargetDirectoryOpenError{err: errStaplerTargetRaced}
	}
	return opened, nil
}

// validateStaplerRegularFileThroughSearch is used only after the rooted
// directory probe reports EACCES. It keeps the existing rootfs path as the
// default while allowing a regular artifact behind search-only parents to be
// opened through retained descriptor capabilities.
func validateStaplerRegularFileThroughSearch(absolute, workingDirectoryPath string, workingDirectory *os.File, requiresDirectory bool) (*validatedStaplerTarget, error) {
	access, err := newStaplerRegularFileAccess(absolute, workingDirectoryPath, workingDirectory)
	if err != nil {
		return nil, err
	}
	info := access.identity
	if info == nil || !info.Mode().IsRegular() {
		_ = access.close()
		return nil, &staplerRegularFileNotRegularError{info: info}
	}
	if requiresDirectory {
		_ = access.close()
		return nil, newStaplerTargetUsageError(errors.New("artifact path requires a directory bundle"))
	}
	if info.Size() <= 0 {
		_ = access.close()
		return nil, newStaplerTargetUsageError(errors.New("artifact file must not be empty"))
	}
	if info.Size() > staplerInventoryMaxBytes {
		_ = access.close()
		return nil, &staplerTargetVerifyError{
			stage: "before operation",
			err:   errStaplerRegularFileFingerprintTooLarge,
		}
	}
	return &validatedStaplerTarget{
		path:                 absolute,
		directory:            false,
		identity:             info,
		handle:               access.final,
		workingDirectory:     workingDirectory,
		workingDirectoryPath: workingDirectoryPath,
		regularAccess:        access,
	}, nil
}

func validateStaplerTargetDetails(pathValue string) (*validatedStaplerTarget, error) {
	if strings.TrimSpace(pathValue) == "" {
		return nil, newStaplerTargetUsageError(&shared.MissingFlagError{Flag: "--file"})
	}
	if strings.ContainsRune(pathValue, 0) {
		return nil, newStaplerTargetUsageError(errors.New("--file must not contain a NUL byte"))
	}
	requiresDirectory := staplerPathRequiresDirectory(pathValue)
	absolute, workingDirectoryPath, workingDirectory, err := resolveStaplerPathWithWorkingDirectory(pathValue)
	if err != nil {
		return nil, fmt.Errorf("resolve --file: %w", err)
	}
	keepWorkingDirectory := false
	defer func() {
		if !keepWorkingDirectory && workingDirectory != nil {
			_ = workingDirectory.Close()
		}
	}()
	if err := rejectSymlinkedLexicalParentTraversal(absolute); err != nil {
		if errors.Is(err, rootfs.ErrSymlink) {
			return nil, newStaplerTargetUsageError(errors.New("artifact path contains a symlinked component before lexical parent traversal"))
		}
		if errors.Is(err, errStaplerMissingLexicalParent) {
			return nil, newStaplerTargetUsageError(errors.New("artifact path contains a missing component before lexical parent traversal"))
		}
		if errors.Is(err, errStaplerNonDirectoryLexicalParent) {
			return nil, newStaplerTargetUsageError(errors.New("artifact path contains a non-directory component before lexical parent traversal"))
		}
		return nil, fmt.Errorf("inspect artifact path: %w", err)
	}
	absolute = filepath.Clean(absolute)
	if strings.EqualFold(filepath.Ext(absolute), ".zip") {
		return nil, newStaplerTargetUsageError(errors.New("zip archives cannot be stapled or validated directly; staple the contained item and recreate the archive"))
	}
	if workingDirectory != nil && afterStaplerPathResolutionFn != nil {
		afterStaplerPathResolutionFn()
	}
	if workingDirectory != nil {
		if err := verifyStaplerWorkingDirectory(workingDirectory, workingDirectoryPath); err != nil {
			if errors.Is(err, errStaplerWorkingDirectoryChanged) {
				return nil, &staplerTargetIdentityError{stage: "resolving current directory"}
			}
			return nil, &staplerTargetVerifyError{stage: "resolving current directory", err: err}
		}
	}

	root, relative, err := newStaplerTargetRoot(absolute)
	if err != nil {
		if errors.Is(err, syscall.EACCES) {
			if target, accessErr := validateStaplerRegularFileThroughSearch(absolute, workingDirectoryPath, workingDirectory, requiresDirectory); accessErr == nil {
				keepWorkingDirectory = true
				return target, nil
			} else if isStaplerTargetUsageError(accessErr) {
				return nil, accessErr
			}
		}
		return nil, fmt.Errorf("open artifact root: %w", err)
	}
	keepRoot := false
	defer func() {
		if !keepRoot {
			_ = root.Close()
		}
	}()

	opened, openErr := openStaplerTargetDirFn(root, relative)
	if openErr == nil {
		keepHandle := false
		defer func() {
			if !keepHandle {
				_ = opened.Close()
			}
		}()
		openedInfo, statErr := opened.Stat()
		if statErr != nil {
			return nil, fmt.Errorf("stat artifact directory: %w", statErr)
		}
		if !openedInfo.IsDir() {
			return nil, newStaplerTargetUsageError(errors.New("artifact target is not a directory bundle"))
		}
		keepRoot = true
		keepHandle = true
		keepWorkingDirectory = true
		return &validatedStaplerTarget{
			path:                 absolute,
			root:                 root,
			relative:             relative,
			directory:            true,
			identity:             openedInfo,
			handle:               opened,
			workingDirectory:     workingDirectory,
			workingDirectoryPath: workingDirectoryPath,
		}, nil
	}

	var wrongKindErr *staplerTargetWrongKindError
	if !errors.As(openErr, &wrongKindErr) {
		var traversalErr *staplerTargetTraversalError
		if errors.As(openErr, &traversalErr) && errors.Is(openErr, errStaplerSearchFallbackEligible) {
			if target, accessErr := validateStaplerRegularFileThroughSearch(absolute, workingDirectoryPath, workingDirectory, requiresDirectory); accessErr == nil {
				keepWorkingDirectory = true
				return target, nil
			} else if isStaplerTargetUsageError(accessErr) {
				return nil, accessErr
			} else if !errors.Is(accessErr, errStaplerRegularFileDirectory) && !errors.Is(accessErr, errStaplerRegularFileUnsupported) {
				var notRegularErr *staplerRegularFileNotRegularError
				switch {
				case errors.Is(accessErr, os.ErrNotExist):
					return nil, newStaplerTargetUsageError(fmt.Errorf("%q does not exist", absolute))
				case errors.Is(accessErr, errStaplerRegularFileParentNotDirectory), errors.Is(accessErr, syscall.ENOTDIR):
					return nil, newStaplerTargetUsageError(errors.New("artifact path contains a non-directory component before lexical parent traversal"))
				case errors.As(accessErr, &notRegularErr):
					return nil, newStaplerTargetUsageError(fmt.Errorf("%q is not a regular file or directory bundle", absolute))
				case errors.Is(accessErr, rootfs.ErrSymlink):
					return nil, newStaplerTargetUsageError(fmt.Errorf("refusing to read symlink %q", absolute))
				}
			}
		}
		if semanticErr := staplerTargetSemanticError(openErr, absolute); semanticErr != nil {
			return nil, semanticErr
		}
		return nil, fmt.Errorf("open artifact directory: %w", openErr)
	}
	// The probe already established the final component's kind, so a special
	// file is rejected here instead of being inferred from the text of a
	// failed regular-file open.
	if wrongKindErr.info == nil || !wrongKindErr.info.Mode().IsRegular() {
		return nil, newStaplerTargetUsageError(fmt.Errorf("%q is not a regular file or directory bundle", absolute))
	}
	if requiresDirectory {
		return nil, newStaplerTargetUsageError(errors.New("artifact path requires a directory bundle"))
	}

	// Past this point the target was proven to exist, to not be a symlink, and
	// to be a regular file. Any failure here is a replacement race or another
	// operational fault, so it must keep runtime classification instead of
	// being reported as invalid input with the artifact path attached.
	opened, openErr = openStaplerTargetFileFn(root, relative)
	if openErr != nil {
		return nil, fmt.Errorf("open artifact: %w", openErr)
	}
	keepHandle := false
	defer func() {
		if !keepHandle {
			_ = opened.Close()
		}
	}()
	openedInfo, statErr := opened.Stat()
	if statErr != nil {
		return nil, fmt.Errorf("stat artifact: %w", statErr)
	}
	if !openedInfo.Mode().IsRegular() || !os.SameFile(wrongKindErr.info, openedInfo) {
		return nil, fmt.Errorf("artifact changed kind during open: %w", errStaplerTargetRaced)
	}
	if openedInfo.Size() <= 0 {
		return nil, newStaplerTargetUsageError(errors.New("artifact file must not be empty"))
	}
	if openedInfo.Size() < 0 || openedInfo.Size() > staplerInventoryMaxBytes {
		return nil, &staplerTargetVerifyError{
			stage: "before operation",
			err:   errStaplerRegularFileFingerprintTooLarge,
		}
	}
	keepRoot = true
	keepHandle = true
	keepWorkingDirectory = true
	return &validatedStaplerTarget{
		path:                 absolute,
		root:                 root,
		relative:             relative,
		identity:             openedInfo,
		handle:               opened,
		workingDirectory:     workingDirectory,
		workingDirectoryPath: workingDirectoryPath,
	}, nil
}

// staplerPathRequiresDirectory preserves the kernel's directory-qualified
// pathname semantics before filepath.Clean removes the qualification. A
// trailing separator or a final "." component requires the preceding target
// to be a directory; a trailing backslash is intentionally not a separator on
// Unix.
func staplerPathRequiresDirectory(pathValue string) bool {
	trimmed := strings.TrimRightFunc(pathValue, isStaplerPathSeparator)
	if trimmed != pathValue {
		return true
	}
	if trimmed == "." {
		return true
	}
	separator := strings.LastIndexFunc(trimmed, isStaplerPathSeparator)
	return separator >= 0 && trimmed[separator+1:] == "."
}

func staplerPhysicalWorkingDirectory() (string, error) {
	_, physicalCWD, currentDir, err := resolveStaplerPathWithWorkingDirectory(".")
	if err != nil {
		return "", err
	}
	if currentDir != nil {
		defer currentDir.Close()
	}
	return physicalCWD, nil
}

// resolveStaplerPathWithWorkingDirectory resolves a relative artifact path
// against the physical cwd while retaining the descriptor used to establish
// that identity. The descriptor remains open with the validated target, so a
// cwd rename/replacement cannot silently select a different tree between path
// resolution and the stage checks that precede each child invocation.
func resolveStaplerPathWithWorkingDirectory(pathValue string) (string, string, *os.File, error) {
	if filepath.IsAbs(pathValue) {
		return pathValue, "", nil, nil
	}
	currentDir, err := os.Open(".")
	if err != nil {
		if !errors.Is(err, syscall.EACCES) {
			return "", "", nil, fmt.Errorf("open current directory: %w", err)
		}
		currentDir, err = openStaplerSearchableDirectoryNoFollow(".")
		if err != nil {
			return "", "", nil, fmt.Errorf("open current directory for search: %w", err)
		}
	}
	currentInfo, err := currentDir.Stat()
	if err != nil {
		_ = currentDir.Close()
		return "", "", nil, fmt.Errorf("stat current directory: %w", err)
	}
	logicalCWD, err := os.Getwd()
	if err != nil {
		_ = currentDir.Close()
		return "", "", nil, err
	}
	physicalCWD, err := filepath.EvalSymlinks(logicalCWD)
	if err != nil {
		_ = currentDir.Close()
		return "", "", nil, fmt.Errorf("resolve physical current directory: %w", err)
	}
	physicalCWD = filepath.Clean(physicalCWD)
	physicalInfo, err := os.Stat(physicalCWD)
	if err != nil {
		_ = currentDir.Close()
		return "", "", nil, fmt.Errorf("stat physical current directory: %w", err)
	}
	if !os.SameFile(currentInfo, physicalInfo) {
		_ = currentDir.Close()
		return "", "", nil, errors.New("current directory changed while resolving its physical path")
	}
	return physicalCWD + string(filepath.Separator) + pathValue, physicalCWD, currentDir, nil
}

type lexicalStaplerPathComponent struct {
	path     string
	provided bool
}

var errStaplerMissingLexicalParent = errors.New("artifact path contains a missing component before lexical parent traversal")

var errStaplerNonDirectoryLexicalParent = errors.New("artifact path contains a non-directory component before lexical parent traversal")

// rejectSymlinkedLexicalParentTraversal protects the distinction between the
// user-supplied path and filepath.Clean. A path such as link/../artifact can
// resolve through link before the kernel applies .., while filepath.Clean
// erases that component and makes it look like a direct artifact path. Inspect
// the raw components first and reject a provided symlink only when the current
// .. would pop that component from the lexical stack.
func rejectSymlinkedLexicalParentTraversal(pathValue string) error {
	wasAbsolute := filepath.IsAbs(pathValue)
	cwd := ""
	if !wasAbsolute {
		var err error
		cwd, err = staplerPhysicalWorkingDirectory()
		if err != nil {
			return err
		}
		pathValue = cwd + string(filepath.Separator) + pathValue
	}
	volume := filepath.VolumeName(pathValue)
	root := volume + string(filepath.Separator)
	if volume == "" {
		root = string(filepath.Separator)
	}
	if len(pathValue) < len(volume) {
		return errors.New("invalid absolute path")
	}
	components := make([]lexicalStaplerPathComponent, 0, len(pathValue))
	pathComponents := strings.FieldsFunc(strings.TrimLeftFunc(pathValue[len(volume):], isStaplerPathSeparator), isStaplerPathSeparator)
	providedFrom := 0
	if !wasAbsolute {
		providedFrom = len(strings.FieldsFunc(strings.TrimLeftFunc(cwd[len(volume):], isStaplerPathSeparator), isStaplerPathSeparator))
	}
	for index, component := range pathComponents {
		switch component {
		case "", ".":
			continue
		case "..":
			if len(components) == 0 {
				continue
			}
			popped := components[len(components)-1]
			if popped.provided {
				info, err := os.Lstat(popped.path)
				if err != nil {
					if errors.Is(err, os.ErrNotExist) {
						return errStaplerMissingLexicalParent
					}
					return err
				}
				if info.Mode()&os.ModeSymlink != 0 {
					return rootfs.ErrSymlink
				}
				if !info.IsDir() {
					return errStaplerNonDirectoryLexicalParent
				}
				opened, err := openStaplerLexicalDirectoryFn(popped.path)
				if err != nil {
					return err
				}
				if opened == nil {
					return errors.New("lexical parent directory open returned no handle")
				}
				openedInfo, statErr := opened.Stat()
				closeErr := opened.Close()
				if statErr != nil {
					return statErr
				}
				if !openedInfo.IsDir() || !os.SameFile(info, openedInfo) {
					return errors.New("lexical parent directory changed while checking search access")
				}
				if closeErr != nil {
					return closeErr
				}
			}
			components = components[:len(components)-1]
		default:
			provided := wasAbsolute || index >= providedFrom
			parent := root
			if len(components) > 0 {
				parent = components[len(components)-1].path
			}
			components = append(components, lexicalStaplerPathComponent{
				path:     appendStaplerPathComponent(parent, component),
				provided: provided,
			})
		}
	}
	return nil
}

func isStaplerPathSeparator(r rune) bool {
	if r == rune(filepath.Separator) {
		return true
	}
	return runtime.GOOS == "windows" && r == '/'
}

func appendStaplerPathComponent(prefix, component string) string {
	if strings.HasSuffix(prefix, string(filepath.Separator)) {
		return prefix + component
	}
	return prefix + string(filepath.Separator) + component
}

func newStaplerTargetRoot(absolute string) (rootfs.Root, string, error) {
	rootPath := filepath.VolumeName(absolute) + string(os.PathSeparator)
	root, err := rootfs.New(rootPath)
	if err != nil {
		return rootfs.Root{}, "", err
	}
	inspectionPath := staplerNoFollowPath(absolute)
	relative, err := filepath.Rel(rootPath, inspectionPath)
	if err != nil {
		_ = root.Close()
		return rootfs.Root{}, "", err
	}
	if relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		_ = root.Close()
		return rootfs.Root{}, "", fmt.Errorf("%w: artifact path escapes filesystem root", rootfs.ErrEscapesRoot)
	}
	return root, relative, nil
}

func staplerNoFollowPath(absolute string) string {
	if runtime.GOOS != "darwin" {
		return absolute
	}
	for _, alias := range []string{"/etc", "/tmp", "/var"} {
		if absolute == alias || strings.HasPrefix(absolute, alias+string(os.PathSeparator)) {
			return filepath.Join("/private", strings.TrimPrefix(absolute, string(os.PathSeparator)))
		}
	}
	return absolute
}

// staplerTargetSemanticError maps a pre-probe traversal failure to an operator
// input error. Only error values are inspected; no branch reads an error's
// message text. A directory-open failure is deliberately excluded because it
// happens after the target's kind was already proven, which makes it
// operational.
func staplerTargetSemanticError(err error, absolute string) error {
	if err == nil {
		return nil
	}
	var directoryOpenErr *staplerTargetDirectoryOpenError
	if errors.As(err, &directoryOpenErr) {
		return nil
	}
	if errors.Is(err, rootfs.ErrSymlink) {
		return newStaplerTargetUsageError(fmt.Errorf("refusing to read symlink %q", absolute))
	}
	if errors.Is(err, os.ErrNotExist) {
		return newStaplerTargetUsageError(fmt.Errorf("%q does not exist", absolute))
	}
	return nil
}

func reportStaplerFailure(stderr io.Writer, command string, err error) error {
	var partialErr *localxcode.StaplerPartialMutationError
	partialMutation := command == "staple" && errors.As(err, &partialErr)
	if !partialMutation && localxcode.IsStaplerOperationAttemptedCancellation(err) {
		if errors.Is(err, context.DeadlineExceeded) {
			fmt.Fprintf(stderr, "Error: notarization %s timed out\n", command)
		} else {
			fmt.Fprintf(stderr, "Error: notarization %s was canceled\n", command)
		}
		return shared.NewStderrReportedError(err)
	}
	var commandErr *localxcode.StaplerCommandError
	if errors.As(err, &commandErr) {
		if partialMutation {
			reportStaplerPartialMutation(stderr, partialErr)
			if partialErr != nil && partialErr.Interrupted {
				if commandErr.ExitCode > 0 {
					return shared.NewStderrReportedError(shared.NewProcessExitErrorWithCause(commandErr.ExitCode, err))
				}
				return shared.NewStderrReportedError(err)
			}
			if commandErr.ExitCode > 0 {
				failure := shared.NewProcessExitErrorWithCause(commandErr.ExitCode, err)
				if hint := staplerStapleHint(commandErr); hint != "" && !isStaplerTargetStageError(err) {
					fmt.Fprintf(stderr, "Hint: %s\n", hint)
					failure = shared.WithJSONRecoveryHint(failure, hint)
				}
				return shared.NewStderrReportedError(failure)
			}
			if errors.Is(err, localxcode.ErrStaplerDiagnosticOutput) && !isStaplerTargetStageError(err) {
				// The child already reported a successful process status, so the
				// partial-mutation warning above is the complete diagnosis. Adding
				// the missing-exit-status message would misreport a working child.
				return shared.NewStderrReportedError(err)
			}
			if staplerStapleChildFailure(err) {
				// The staple child ran and failed without an ordinary status. The
				// partial-mutation warning above already names that stage, so the
				// generic missing-status line would only repeat it.
				return shared.NewStderrReportedError(err)
			}
		}
		if commandErr.ExitCode > 0 {
			if command == "staple" && commandErr.Operation == string(localxcode.StaplerOperationValidate) && !partialMutation {
				fmt.Fprintln(stderr, "Error: notarization staple completed, but follow-up validation failed; the artifact may have been modified but was not verified")
			} else if commandErr.Operation == string(localxcode.StaplerOperationResolve) {
				fmt.Fprintf(stderr, "Error: notarization %s could not resolve Apple's stapler tool (exit status %d)\n", command, commandErr.ExitCode)
			} else if !partialMutation || commandErr.Operation != string(localxcode.StaplerOperationValidate) {
				fmt.Fprintf(stderr, "Error: notarization %s failed during %s (exit status %d)\n", command, commandErr.Operation, commandErr.ExitCode)
			}
			return shared.NewStderrReportedError(shared.NewProcessExitErrorWithCause(commandErr.ExitCode, err))
		}
		if errors.Is(err, localxcode.ErrStaplerDiagnosticOutput) && !isStaplerTargetStageError(err) {
			// The child reported success; only copying its output to the
			// diagnostic writer failed. Report the delivery failure without
			// claiming the operation itself lacked a usable status.
			if commandErr.Operation == command {
				fmt.Fprintf(stderr, "Error: notarization %s completed, but its diagnostic output could not be written\n", command)
			} else {
				fmt.Fprintf(stderr, "Error: notarization %s completed, but the %s diagnostic output could not be written\n", command, commandErr.Operation)
			}
			return shared.NewStderrReportedError(err)
		}
		fmt.Fprintf(stderr, "Error: notarization %s failed during %s before a usable exit status was available\n", command, commandErr.Operation)
		return shared.NewStderrReportedError(err)
	}
	if partialMutation {
		reportStaplerPartialMutation(stderr, partialErr)
		return shared.NewStderrReportedError(err)
	}
	if errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "Error: notarization %s was canceled\n", command)
		return shared.NewStderrReportedError(err)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		fmt.Fprintf(stderr, "Error: notarization %s timed out\n", command)
		return shared.NewStderrReportedError(err)
	}
	fmt.Fprintf(stderr, "Error: notarization %s: %v\n", command, err)
	return shared.NewStderrReportedError(err)
}

// staplerStapleHint names the next step for a failed staple from the exit codes
// that stapler(1) documents, which are those of sysexits(3).
func staplerStapleHint(failure *localxcode.StaplerCommandError) shared.JSONHint {
	if failure.Operation != string(localxcode.StaplerOperationStaple) {
		return ""
	}
	switch failure.ExitCode {
	case 65, 68: // EX_DATAERR, EX_NOHOST
		return "Apple's ticket service returned no usable ticket for this file. Check its submission with asc notarization status --id SUBMISSION_ID; a file that was changed or signed again after it was submitted needs a new submission."
	case 66: // EX_NOINPUT
		return "stapler could not find the file, or the file is not signed, or stapler does not support its format."
	case 73: // EX_CANTCREAT
		return "Apple has a ticket for this file, but stapler could not write it. Check that the file and its folder are writable."
	case 77: // EX_NOPERM
		return "Apple revoked the ticket for this file, so this build cannot be stapled."
	}
	return ""
}

func reportStaplerPartialMutation(stderr io.Writer, err *localxcode.StaplerPartialMutationError) {
	if err != nil && err.Interrupted {
		fmt.Fprintln(stderr, "Error: notarization staple was interrupted; the artifact may have been modified but was not verified")
		return
	}
	var commandErr *localxcode.StaplerCommandError
	staplerChildFailure := err != nil && errors.As(err, &commandErr) &&
		commandErr.Operation == string(localxcode.StaplerOperationStaple)
	if staplerChildFailure && commandErr.ExitCode > 0 {
		fmt.Fprintf(stderr, "Error: notarization staple failed during staple (exit status %d); the artifact may have been modified but was not verified\n", commandErr.ExitCode)
		return
	}
	if staplerChildFailure && errors.Is(err, localxcode.ErrStaplerDiagnosticOutput) && !isStaplerTargetStageError(err) {
		// The staple child reported success but its output could not be copied
		// to the diagnostic writer, so the runner stopped before follow-up
		// validation. Do not claim that a validation ran and failed. A joined
		// stage-verification failure is the stronger signal and keeps its own
		// diagnostic.
		fmt.Fprintln(stderr, "Error: notarization staple ran, but its diagnostic output could not be written and follow-up validation was not attempted; the artifact may have been modified but was not verified")
		return
	}
	if staplerChildFailure {
		// The staple child itself failed without an ordinary exit status, so no
		// follow-up validation ran. Name the stage that failed instead of
		// claiming a completed staple with a failed validation.
		fmt.Fprintln(stderr, "Error: notarization staple failed during staple before a usable exit status was available; the artifact may have been modified but was not verified")
		return
	}
	if err != nil && err.Operation == localxcode.StaplerOperationStaple {
		var stageErr *localxcode.StaplerStageVerificationError
		if errors.As(err, &stageErr) {
			reportStaplerPartialStageVerification(stderr, stageErr)
			return
		}
	}
	fmt.Fprintln(stderr, "Error: notarization staple completed, but follow-up validation failed; the artifact may have been modified but was not verified")
}

func reportStaplerPartialStageVerification(stderr io.Writer, stageErr *localxcode.StaplerStageVerificationError) {
	stage := staplerStageVerificationDescription(stageErr)
	var identityErr *staplerTargetIdentityError
	if errors.As(stageErr, &identityErr) {
		fmt.Fprintf(stderr, "Error: notarization staple completed, but artifact target changed %s; the artifact may have been modified but was not verified\n", stage)
		return
	}
	var verifyErr *staplerTargetVerifyError
	if errors.As(stageErr, &verifyErr) {
		fmt.Fprintf(stderr, "Error: notarization staple completed, but could not inspect artifact filesystem %s; the artifact may have been modified but was not verified\n", stage)
		return
	}
	fmt.Fprintf(stderr, "Error: notarization staple completed, but stapler verification failed %s; the artifact may have been modified but was not verified\n", stage)
}

func staplerStageVerificationDescription(stageErr *localxcode.StaplerStageVerificationError) string {
	if stageErr == nil {
		return "at an unknown stage"
	}
	switch {
	case stageErr.Operation == localxcode.StaplerOperationStaple && stageErr.Before:
		return "before stapling"
	case stageErr.Operation == localxcode.StaplerOperationStaple:
		return "after stapling"
	case stageErr.Operation == localxcode.StaplerOperationValidate && stageErr.Before:
		return "before validation"
	case stageErr.Operation == localxcode.StaplerOperationValidate:
		return "after validation"
	default:
		position := "after"
		if stageErr.Before {
			position = "before"
		}
		return position + " " + string(stageErr.Operation)
	}
}

// staplerStapleChildFailure reports whether err carries a stapler child failure
// from the staple stage itself rather than from the follow-up validation.
func staplerStapleChildFailure(err error) bool {
	var commandErr *localxcode.StaplerCommandError
	return errors.As(err, &commandErr) && commandErr.Operation == string(localxcode.StaplerOperationStaple)
}

// reportStaplerTargetFilesystemFailure leaves out cause's text, which can hold
// the artifact's path, and names only a denied permission.
func reportStaplerTargetFilesystemFailure(stderr io.Writer, command string, cause error) error {
	message := fmt.Sprintf("notarization %s: could not inspect artifact filesystem", command)
	err := errors.New(message)
	if errors.Is(cause, fs.ErrPermission) {
		message += ": permission denied"
		err = shared.ClassifyLocalFileError(shared.NewErrorWithCause(errors.New(message), fs.ErrPermission), "--file", "")
	}
	fmt.Fprintln(stderr, "Error: "+message)
	return shared.NewStderrReportedError(err)
}

// isStaplerTargetStageError reports whether err came from a stage boundary
// check, whether the target was proven replaced or merely could not be
// inspected.
func isStaplerTargetStageError(err error) bool {
	var identityErr *staplerTargetIdentityError
	var verifyErr *staplerTargetVerifyError
	return errors.As(err, &identityErr) || errors.As(err, &verifyErr)
}

// reportStaplerTargetStageFailure emits the diagnostic that matches the cause:
// a proven replacement names the stage it was detected at, while a boundary
// that could not be evaluated reports the sanitized filesystem failure.
func reportStaplerTargetStageFailure(stderr io.Writer, command, fallbackStage string, err error) error {
	message := staplerTargetStageFailureMessage(command, fallbackStage, err)
	var commandErr *localxcode.StaplerCommandError
	if errors.As(err, &commandErr) && commandErr.ExitCode > 0 {
		detail := strings.TrimPrefix(message, "notarization "+command+": ")
		fmt.Fprintf(stderr, "Error: notarization %s failed during %s (exit status %d): %s\n", command, commandErr.Operation, commandErr.ExitCode, detail)
		return shared.NewStderrReportedError(shared.NewProcessExitErrorWithCause(commandErr.ExitCode, err))
	}
	fmt.Fprintln(stderr, "Error: "+message)
	return shared.NewStderrReportedError(errors.Join(errors.New(message), err))
}

func staplerTargetStageFailureMessage(command, fallbackStage string, err error) string {
	var verifyErr *staplerTargetVerifyError
	if errors.As(err, &verifyErr) {
		return fmt.Sprintf("notarization %s: could not inspect artifact filesystem", command)
	}
	var identityErr *staplerTargetIdentityError
	if errors.As(err, &identityErr) && identityErr.stage != "" {
		return fmt.Sprintf("notarization %s: artifact target changed %s", command, identityErr.stage)
	}
	return fmt.Sprintf("notarization %s: artifact target changed %s", command, fallbackStage)
}

// submitCommand returns the submit subcommand.
func submitCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("notarization submit", flag.ExitOnError)

	filePath := fs.String("file", "", "Path to the file to notarize (required, zip/dmg/pkg)")
	wait := fs.Bool("wait", false, "Wait for notarization to complete")
	pollInterval := fs.String("poll-interval", "15s", "Polling interval when using --wait")
	timeout := fs.String("timeout", "30m", "Timeout when using --wait")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "submit",
		ShortUsage: "asc notarization submit --file <path> [flags]",
		ShortHelp:  "Submit software for notarization.",
		LongHelp: `Submit a file for macOS notarization via the Apple Notary API.

The file must be a zip, dmg, or pkg archive. The command computes the file's
SHA-256 hash, creates a submission, uploads the file to Apple's S3 bucket,
and optionally waits for the notarization to complete.

Examples:
  asc notarization submit --file ./MyApp.zip
  asc notarization submit --file ./MyApp.zip --wait
  asc notarization submit --file ./MyApp.zip --wait --poll-interval 30s --timeout 1h
  asc notarization submit --file ./MyApp.zip --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			// A name can start or end with a space, so the path is used as given.
			pathValue := *filePath
			if strings.TrimSpace(pathValue) == "" {
				return d.RequiredFlag("--file")
			}

			interval, err := time.ParseDuration(strings.TrimSpace(*pollInterval))
			if err != nil || interval <= 0 {
				return d.InvalidUsageError("notarization submit: --poll-interval must be a valid positive duration (e.g. 15s, 1m)")
			}

			timeoutDuration, err := time.ParseDuration(strings.TrimSpace(*timeout))
			if err != nil || timeoutDuration <= 0 {
				return d.InvalidUsageError("notarization submit: --timeout must be a valid positive duration (e.g. 30m, 1h)")
			}
			if !*wait && shared.FlagProvided(fs, "poll-interval", "timeout") {
				return d.UsageError("notarization submit: --timeout and --poll-interval require --wait")
			}

			// Preserve the explicit symlink error while relying on the no-follow
			// open below for the actual security boundary.
			osPath := d.OSPath(pathValue)
			pathInfo, err := os.Lstat(osPath)
			if err != nil {
				return shared.ClassifyLocalFileError(fmt.Errorf("notarization submit: %w", err), "--file", "")
			}
			if pathInfo.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("notarization submit: refusing to read symlink %q", pathValue)
			}
			if pathInfo.IsDir() {
				return fmt.Errorf("notarization submit: %q is a directory", pathValue)
			}
			if !pathInfo.Mode().IsRegular() {
				return fmt.Errorf("notarization submit: %q is not a regular file", pathValue)
			}

			fileHandle, err := secureopen.OpenExistingNoFollow(osPath)
			if err != nil {
				return shared.ClassifyLocalFileError(fmt.Errorf("notarization submit: failed to open file: %w", err), "--file", "")
			}
			defer fileHandle.Close()

			info, err := fileHandle.Stat()
			if err != nil {
				return fmt.Errorf("notarization submit: failed to stat opened file: %w", err)
			}
			if err := validateOpenedNotarizationArtifactIdentity(pathInfo, info); err != nil {
				return fmt.Errorf("notarization submit: %w", err)
			}
			if info.IsDir() {
				return fmt.Errorf("notarization submit: %q is a directory", pathValue)
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("notarization submit: %q is not a regular file", pathValue)
			}
			if info.Size() <= 0 {
				return fmt.Errorf("notarization submit: file must not be empty")
			}

			ext := strings.ToLower(filepath.Ext(pathValue))
			if ext != ".zip" && ext != ".dmg" && ext != ".pkg" {
				return fmt.Errorf("notarization submit: unsupported file type %q (must be .zip, .dmg, or .pkg)", ext)
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("notarization submit: %w", err)
			}

			// Snapshot and compute SHA-256 before any remote mutation. The upload
			// must consume the same operation-owned bytes as the submitted hash.
			if d.ProgressEnabled() {
				fmt.Fprintf(d.IO.ErrOut, "Computing SHA-256 hash of %s...\n", pathValue)
			}
			snapshot, snapshotSize, sha256Hash, cleanupSnapshot, err := snapshotNotarizationArtifact(ctx, fileHandle, info.Size())
			if err != nil {
				return fmt.Errorf("notarization submit: failed to snapshot and compute SHA-256: %w", err)
			}
			snapshotReleased := false
			releaseSnapshot := func() {
				if snapshotReleased {
					return
				}
				snapshotReleased = true
				cleanupSnapshot()
			}
			defer releaseSnapshot()

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			// Submit to Notary API
			// The request trims the name, so the receipt shows it trimmed too.
			submissionName := strings.TrimSpace(info.Name())
			if d.ProgressEnabled() {
				fmt.Fprintf(d.IO.ErrOut, "Submitting %s for notarization...\n", submissionName)
			}

			submitResp, err := client.SubmitNotarization(requestCtx, sha256Hash, submissionName)
			if err != nil {
				return fmt.Errorf("notarization submit: %w", err)
			}

			submissionID := strings.TrimSpace(submitResp.Data.ID)
			if submissionID == "" {
				return shared.WithRecoveryTemplate(errors.New("notarization submit: Apple's answer has no submission ID, so nothing was uploaded"),
					"Apple may have created the submission. Check asc notarization list before submitting the file again.",
					"asc", shared.NextCommandPrefix())
			}
			if d.ProgressEnabled() {
				fmt.Fprintf(d.IO.ErrOut, "Submission created: %s\n", submissionID)
			}

			// Upload file to S3
			if d.ProgressEnabled() {
				fmt.Fprintf(d.IO.ErrOut, "Uploading %s to Apple...\n", submissionName)
			}

			uploadCtx, uploadCancel := d.UploadTimeout(ctx)
			defer uploadCancel()

			creds := asc.S3Credentials{
				AccessKeyID:     submitResp.Data.Attributes.AwsAccessKeyID,
				SecretAccessKey: submitResp.Data.Attributes.AwsSecretAccessKey,
				SessionToken:    submitResp.Data.Attributes.AwsSessionToken,
				Bucket:          submitResp.Data.Attributes.Bucket,
				Object:          submitResp.Data.Attributes.Object,
			}

			contentType := notaryContentType(pathValue)
			if err := asc.UploadToS3(uploadCtx, creds, snapshot, sha256Hash, snapshotSize, contentType); err != nil {
				err = fmt.Errorf("notarization submit: upload for submission %s failed: %w", submissionID, err)
				if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
					return shared.WithRecoveryHints(err, fmt.Sprintf(uploadUnconfirmedHint, shared.NextCommandPrefix(), shared.ShellQuoteFlagValueOr(submissionID, "SUBMISSION_ID")), "Apple's upload storage did not confirm the file. Check its submission with asc notarization list before submitting it again.")
				}
				return err
			}
			releaseSnapshot()

			if d.ProgressEnabled() {
				fmt.Fprintln(d.IO.ErrOut, "Upload complete.")
			}

			// If not waiting, print the submission response and exit
			if !*wait {
				if d.ProgressEnabled() {
					fmt.Fprintf(d.IO.ErrOut, "Use `%s notarization status --id %s` to check progress.\n", shared.NextCommandPrefix(), submissionID)
				}
				resp := &asc.NotarySubmissionStatusResponse{
					Data: asc.NotarySubmissionStatusData{
						ID:   submissionID,
						Type: "submissions",
						Attributes: asc.NotarySubmissionStatusAttributes{
							Status:      asc.NotaryStatusInProgress,
							Name:        submissionName,
							CreatedDate: "",
						},
					},
				}
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			// Wait for notarization to complete
			if d.ProgressEnabled() {
				fmt.Fprintf(d.IO.ErrOut, "Waiting for notarization (polling every %s, timeout %s)...\n", interval, timeoutDuration)
			}

			waitCtx, waitCancel := context.WithTimeout(ctx, timeoutDuration)
			defer waitCancel()

			statusResp, err := waitForNotarization(waitCtx, d, client, submissionID, interval)
			if err != nil {
				return fmt.Errorf("notarization submit: the file is uploaded; check it with `%s notarization status --id %s` instead of submitting it again: %w", shared.NextCommandPrefix(), submissionID, err)
			}

			if err := d.PrintOutput(statusResp, *output.Output, *output.Pretty); err != nil {
				return err
			}

			switch statusResp.Data.Attributes.Status {
			case asc.NotaryStatusAccepted:
				if d.ProgressEnabled() {
					fmt.Fprintln(d.IO.ErrOut, "Notarization complete! Status: Accepted")
				}
				return nil
			case asc.NotaryStatusInvalid, asc.NotaryStatusRejected:
				if d.ProgressEnabled() {
					fmt.Fprintf(d.IO.ErrOut, "Notarization failed. Status: %s\n", statusResp.Data.Attributes.Status)
				}
				rejected := shared.WithDiagnostic(shared.NewValidationError(fmt.Errorf("notarization %s: %s", submissionID, statusResp.Data.Attributes.Status)), shared.DiagnosticStateNotReady, "")
				return shared.NewReportedError(shared.WithRecoveryHints(rejected,
					fmt.Sprintf("Read what Apple refused with `%s notarization log --id %s --fetch`, then submit a corrected file.", shared.NextCommandPrefix(), submissionID),
					"Read what Apple refused with asc notarization log --id SUBMISSION_ID --fetch, using data.id from the submission on stdout, then submit a corrected file.",
				))
			default:
				return nil
			}
		},
	}
}

func validateOpenedNotarizationArtifactIdentity(pathInfo, openedInfo os.FileInfo) error {
	if pathInfo == nil || openedInfo == nil || !os.SameFile(pathInfo, openedInfo) {
		return fmt.Errorf("file changed while being opened")
	}
	return nil
}

// statusCommand returns the status subcommand.
func statusCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		FlagSetName: "notarization status",
		Name:        "status",
		ShortUsage:  "asc notarization status --id \"SUBMISSION_ID\"",
		ShortHelp:   "Get the status of a notarization submission.",
		LongHelp: `Get the status of a notarization submission.

Status values: Accepted, In Progress, Invalid, Rejected.

Examples:
  asc notarization status --id "SUBMISSION_ID"
  asc notarization status --id "SUBMISSION_ID" --output table`,
		IDUsage: "Submission ID (required)",
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetNotarizationStatus(ctx, id)
		},
		Deps: d,
	})
}

// logCommand returns the log subcommand.
func logCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("notarization log", flag.ExitOnError)

	submissionID := fs.String("id", "", "Submission ID (required)")
	fetch := fs.Bool("fetch", false, "Fetch the log JSON instead of printing its URL")
	path := fs.String("path", "", "With --fetch, write the log JSON to this file and print a receipt")
	overwrite := fs.Bool("overwrite", false, "With --path, replace an existing file")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "log",
		ShortUsage: "asc notarization log --id \"SUBMISSION_ID\" [--fetch [--path ./log.json [--overwrite]]]",
		ShortHelp:  "Get the developer log URL or content for a notarization submission.",
		LongHelp: `Get the developer log URL for a notarization submission, or its content.

The log contains detailed information about the notarization result,
including any issues found during the scan.

By default the command prints the presigned log URL. With --fetch it downloads
the log and prints it as JSON, whatever the default output format. With --path
it writes the log to that file instead and prints a receipt, which honors
--output. The URL must be HTTPS on an Apple host or a signed URL on an AWS host,
App Store Connect credentials are never sent to it, redirects are not followed,
and logs over 64 MiB are refused.

Examples:
  asc notarization log --id "SUBMISSION_ID"
  asc notarization log --id "SUBMISSION_ID" --output table
  asc notarization log --id "SUBMISSION_ID" --fetch
  asc notarization log --id "SUBMISSION_ID" --fetch --path ./log.json
  asc notarization log --id "SUBMISSION_ID" --fetch --path ./log.json --overwrite`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			idValue := strings.TrimSpace(*submissionID)
			if idValue == "" {
				return d.RequiredFlag("--id")
			}

			provided := map[string]bool{}
			fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })
			if provided["path"] && !*fetch {
				return d.UsageError("--path requires --fetch")
			}
			if *overwrite && !provided["path"] {
				return d.UsageError("--overwrite requires --path")
			}
			if *fetch && !provided["path"] && provided["output"] && shared.NormalizeOutputFormat(*output.Output) != "json" {
				return d.UsageError("--fetch prints JSON; use --output json or write to a file with --path")
			}

			var destination *notarizationLogDestination
			if provided["path"] {
				if strings.TrimSpace(*path) == "" || os.IsPathSeparator((*path)[len(*path)-1]) {
					return d.InvalidUsageError("--path must be a file path")
				}
				var err error
				destination, err = newNotarizationLogDestination(d, *path, *overwrite)
				if err != nil {
					return fmt.Errorf("notarization log: %w", err)
				}
				defer destination.root.Close()
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("notarization log: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.GetNotarizationLogs(requestCtx, idValue)
			if err != nil {
				return fmt.Errorf("notarization log: failed to fetch: %w", err)
			}

			if !*fetch {
				return d.PrintOutput(resp, *output.Output, *output.Pretty)
			}

			downloadCtx, cancelDownload := d.DownloadTimeout(ctx)
			defer cancelDownload()

			logJSON, err := client.DownloadNotarizationLog(downloadCtx, resp.Data.Attributes.DeveloperLogURL)
			if err != nil {
				return shared.WithDownloadTimeoutHint(ctx, downloadCtx, fmt.Errorf("notarization log: %w", err))
			}
			if destination == nil {
				return d.PrintOutput(json.RawMessage(logJSON), "json", *output.Pretty)
			}

			if err := destination.write(logJSON); err != nil {
				return fmt.Errorf("notarization log: %w", err)
			}
			return d.PrintOutput(&asc.NotarizationLogDownloadResult{
				ID:           idValue,
				OutputPath:   *path,
				BytesWritten: int64(len(logJSON)),
			}, *output.Output, *output.Pretty)
		},
	}
}

// notarizationLogDestination is a file checked before any request is sent.
type notarizationLogDestination struct {
	root  rootfs.Root
	write func(data []byte) error
}

func newNotarizationLogDestination(d *shared.Deps, path string, overwrite bool) (*notarizationLogDestination, error) {
	absolute, err := d.Abs(path)
	if err != nil {
		return nil, err
	}
	root, err := rootfs.New(filepath.Dir(absolute))
	if err != nil {
		return nil, err
	}
	name := filepath.Base(absolute)
	check, write := root.CheckCreateNewFile, root.CreateNewFile
	if overwrite {
		check, write = root.CheckWriteFile, root.WriteFile
	}
	if err := check(name); err != nil {
		_ = root.Close()
		return nil, err
	}
	return &notarizationLogDestination{
		root:  root,
		write: func(data []byte) error { return write(name, data, 0o600) },
	}, nil
}

// listCommand returns the list subcommand.
func listCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("notarization list", flag.ExitOnError)

	limit := fs.Int("limit", 0, "Maximum number of results to display (0 = all)")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "list",
		ShortUsage: "asc notarization list [flags]",
		ShortHelp:  "List previous notarization submissions.",
		LongHelp: `List previous notarization submissions.

Examples:
  asc notarization list
  asc notarization list --limit 5
  asc notarization list --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if *limit < 0 {
				return d.InvalidUsageError("notarization list: --limit must not be negative")
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("notarization list: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			resp, err := client.ListNotarizations(requestCtx)
			if err != nil {
				return fmt.Errorf("notarization list: failed to fetch: %w", err)
			}

			if *limit > 0 && len(resp.Data) > *limit {
				resp.Data = resp.Data[:*limit]
			}

			return d.PrintOutput(resp, *output.Output, *output.Pretty)
		},
	}
}

// notarizationPollMaxBackoff caps the delay applied after repeated transient
// status-check failures.
const notarizationPollMaxBackoff = 2 * time.Minute

// waitForNotarization polls the notarization status until the submission reaches
// a terminal state, the wait deadline expires, or a status check fails for a
// reason that will not resolve on its own. Transient failures (transport errors,
// request timeouts, and retryable HTTP statuses) are reported on stderr and
// retried with backoff, or after the server's Retry-After when that is longer,
// because the archive is already uploaded and the submission keeps progressing
// server-side. This loop owns retry timing, so each status check is sent once.
func waitForNotarization(ctx context.Context, d *shared.Deps, client *asc.Client, submissionID string, pollInterval time.Duration) (*asc.NotarySubmissionStatusResponse, error) {
	consecutiveFailures := 0
	var lastTransientErr error

	for {
		requestCtx, cancel := d.Timeout(ctx)
		resp, err := client.PollNotarizationStatus(requestCtx, submissionID)
		cancel()

		delay := pollInterval
		switch {
		case err == nil:
			consecutiveFailures = 0
			lastTransientErr = nil

			switch resp.Data.Attributes.Status {
			case asc.NotaryStatusAccepted, asc.NotaryStatusInvalid, asc.NotaryStatusRejected:
				return resp, nil
			default:
				// Treat unknown statuses (including InProgress) as non-terminal and continue polling
				if d.ProgressEnabled() {
					fmt.Fprintf(d.IO.ErrOut, "Status: %s (checking again in %s)\n", resp.Data.Attributes.Status, pollInterval)
				}
			}
		case ctx.Err() != nil:
			// The wait deadline expired (or the caller cancelled) while the
			// status request was still in flight.
			return nil, notarizationWaitEndedError(ctx, lastTransientErr)
		case isTransientNotarizationPollError(err):
			consecutiveFailures++
			lastTransientErr = err
			delay = max(notarizationPollBackoff(pollInterval, consecutiveFailures), asc.GetRetryAfter(err))
			if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < delay {
				return nil, shared.MarkTimeoutFlagDeadline(fmt.Errorf("timed out waiting for notarization: the next status check would start in %s, after the --timeout deadline (last status check failed: %w): %w", delay, err, context.DeadlineExceeded))
			}
			fmt.Fprintf(d.IO.ErrOut, "Warning: notarization status check failed (%v); retrying in %s\n", err, delay)
		default:
			return nil, fmt.Errorf("failed to check status: %w", err)
		}

		if !waitBeforeNextNotarizationPoll(ctx, d, delay) {
			return nil, notarizationWaitEndedError(ctx, lastTransientErr)
		}
	}
}

// waitBeforeNextNotarizationPoll sleeps for delay and reports whether the wait
// context is still live.
func waitBeforeNextNotarizationPoll(ctx context.Context, d *shared.Deps, delay time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-d.After(delay):
		return true
	}
}

// notarizationWaitEndedError explains why the wait stopped once the wait context
// finished, preserving the most recent transient status-check failure.
func notarizationWaitEndedError(ctx context.Context, lastTransientErr error) error {
	reason := "timed out waiting for notarization (--timeout reached)"
	if errors.Is(ctx.Err(), context.Canceled) {
		reason = "canceled while waiting for notarization"
	}
	if lastTransientErr != nil {
		return shared.MarkTimeoutFlagDeadline(fmt.Errorf("%s (last status check failed: %w): %w", reason, lastTransientErr, ctx.Err()))
	}
	return shared.MarkTimeoutFlagDeadline(fmt.Errorf("%s: %w", reason, ctx.Err()))
}

// isTransientNotarizationPollError reports whether a status-check failure is
// worth retrying. Each status read is sent once, so the wait loop classifies
// transient HTTP statuses, transport failures, and per-request timeouts itself.
func isTransientNotarizationPollError(err error) bool {
	if err == nil {
		return false
	}
	if asc.IsRetryable(err) {
		return true
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		// Only the per-request timeout reaches here; callers check the wait
		// context before classifying.
		return true
	}

	var statusErr interface{ HTTPStatusCode() int }
	if errors.As(err, &statusErr) {
		switch statusErr.HTTPStatusCode() {
		case http.StatusRequestTimeout,
			http.StatusTooManyRequests,
			http.StatusInternalServerError,
			http.StatusBadGateway,
			http.StatusServiceUnavailable,
			http.StatusGatewayTimeout:
			return true
		default:
			return false
		}
	}

	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed)
}

// notarizationPollBackoff spaces out retries after consecutive transient
// failures without ever polling faster than the caller's interval.
func notarizationPollBackoff(pollInterval time.Duration, consecutiveFailures int) time.Duration {
	maxBackoff := notarizationPollMaxBackoff
	if pollInterval > maxBackoff {
		maxBackoff = pollInterval
	}

	delay := pollInterval
	for i := 1; i < consecutiveFailures; i++ {
		if delay >= maxBackoff {
			return maxBackoff
		}
		delay *= 2
	}
	if delay > maxBackoff {
		return maxBackoff
	}
	return delay
}

func notaryContentType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".zip":
		return "application/zip"
	case ".dmg":
		return "application/x-apple-diskimage"
	case ".pkg":
		return "application/octet-stream"
	default:
		return "application/octet-stream"
	}
}
