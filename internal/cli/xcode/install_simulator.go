package xcode

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	localxcode "github.com/rudrankriyam/App-Store-Connect-CLI/internal/xcode"
)

// A first boot can take longer than the installation itself.
const simulatorBootDefaultTimeout = 5 * time.Minute

var runInstallSimulator = localxcode.InstallSimulator

func newXcodeInstallSimulatorCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("xcode install-simulator", flag.ExitOnError)
	app := fs.String("app", "", "Path to a built iOS Simulator .app (required)")
	udid := fs.String("udid", "", "Exact UUID of an available iOS simulator, booted unless --boot is set (required)")
	boot := fs.Bool("boot", false, "Boot the simulator first if it is not booted, without opening the Simulator app")
	launch := fs.Bool("launch", false, "Launch the verified installed bundle after installation")
	timeout := fs.Duration("timeout", time.Minute, "Maximum duration of the whole command, 5s through 10m (5m when --boot is set)")
	output := d.BindOutputFlags(fs)
	return &ffcli.Command{
		Name: "install-simulator", ShortUsage: "asc xcode install-simulator --app PATH.app --udid UUID [flags]",
		ShortHelp: "Install and verify a local app on one iOS simulator.",
		LongHelp: `Install a built iOS Simulator .app before screenshot capture.

The app must declare a bundle identifier, version, build and executable.
The exact --udid must identify one available iOS simulator. This command never
creates a simulator, opens the Simulator app, or captures screenshots.

Before installing, asc compares the app with the simulator and names each
mismatch: the app needs a newer iOS, it is built for iPad only and the
simulator is an iPhone, or it is built for another architecture.

The simulator must be booted already. Use --boot to boot it and wait until it
is ready; it stays booted afterwards. --timeout then defaults to 5m.

Use --launch to start the verified installed bundle. Launch is never attempted
after an install or verification failure. The receipt records that the
simulator started the app, not its health or continued execution. A launch
failure exits nonzero while preserving installed=true and verified=true.

The command verifies the installed bundle identifier, version and build by
reading the app container returned by simctl. A failed verification returns a
receipt with installed=true and verified=false. Local paths and raw simulator
identifiers are omitted from output. Requires macOS and Xcode.

Examples:
  asc xcode install-simulator --app .asc/artifacts/App.app --udid SIMULATOR_UUID --output json
  asc xcode install-simulator --app .asc/artifacts/App.app --udid SIMULATOR_UUID --boot --launch`,
		FlagSet: fs, UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			opts := localxcode.SimulatorInstallOptions{AppPath: osPath(d, *app), UDID: *udid, Timeout: *timeout, Boot: *boot, Launch: *launch}
			if *boot && !shared.FlagProvided(fs, "timeout") {
				opts.Timeout = simulatorBootDefaultTimeout
			}
			if err := localxcode.ValidateSimulatorInstallOptions(opts); err != nil {
				return d.UsageErr(err)
			}
			if _, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty); err != nil {
				return d.UsageErr(err)
			}
			result, err := runInstallSimulator(ctx, opts)
			if errors.Is(err, context.DeadlineExceeded) {
				err = shared.MarkTimeoutFlagDeadline(fmt.Errorf("xcode install-simulator: timed out after %s; rerun with a longer --timeout: %w", opts.Timeout, err))
			}
			var inputErr *localxcode.InstallInputError
			if errors.As(err, &inputErr) {
				return d.UsageErr(inputErr)
			}
			var incompatible *localxcode.SimulatorIncompatibleError
			if errors.As(err, &incompatible) {
				err = shared.WithDiagnostic(shared.NewValidationError(err), shared.DiagnosticInvalidInput, "--app")
			}
			if result != nil {
				if outputErr := d.PrintOutput(result, *output.Output, *output.Pretty); outputErr != nil {
					return errors.Join(outputErr, err)
				}
			}
			return err
		},
	}
}
