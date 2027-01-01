package devices

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

const defaultLocalUDIDCommandTimeout = 10 * time.Second

var errExistingDeviceFound = errors.New("existing device found")

var (
	localUDIDGOOS           = runtime.GOOS
	localUDIDCommandTimeout = defaultLocalUDIDCommandTimeout
	runLocalUDIDCommand     = func(ctx context.Context) ([]byte, error) {
		return exec.CommandContext(ctx, "/usr/sbin/system_profiler", "SPHardwareDataType", "-json").Output()
	}
)

// NewDevicesCommand returns the devices command with subcommands built on d.
func NewDevicesCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "devices",
		ShortUsage: "asc devices <subcommand> [flags]",
		ShortHelp:  "Manage devices in App Store Connect.",
		LongHelp: `Manage devices in App Store Connect.

Examples:
  asc devices list
  asc devices view --id "DEVICE_ID"
  asc devices local-udid
  asc devices register --name "iPhone 15" --udid "UDID" --platform IOS
  asc devices register-batch --file "./devices.txt" --confirm
  asc devices update --id "DEVICE_ID" --status DISABLED`,
	},
		newDevicesListCommand(d),
		newDevicesGetCommand(d),
		newDevicesLocalUDIDCommand(d),
		newDevicesRegisterCommand(d),
		newDevicesRegisterBatchCommand(d),
		newDevicesUpdateCommand(d),
	)
}

// newDevicesListCommand returns the devices list subcommand.
func newDevicesListCommand(d *shared.Deps) *ffcli.Command {
	var (
		name, udid, ids, sort *string
		platformValues        []string
		statusValue           string
		fieldsValue           []string
	)

	return shared.BuildPaginatedListCommand(shared.PaginatedListCommandConfig{
		Deps:       d,
		Name:       "list",
		ShortUsage: "asc devices list [flags]",
		ShortHelp:  "List devices in App Store Connect.",
		LongHelp: `List devices in App Store Connect.

Examples:
  asc devices list
  asc devices list --platform IOS
  asc devices list --status ENABLED
  asc devices list --udid "UDID1,UDID2"
  asc devices list --fields "name,udid,platform,status"
  asc devices list --limit 50
  asc devices list --paginate`,
		TopLevel:             true,
		PaginateIgnoresLimit: true,
		NoSpinner:            true,
		NextConflicts:        []string{"name", "platform", "status", "udid", "id", "sort", "fields"},
		Flags: func(fs *flag.FlagSet) func() error {
			name = fs.String("name", "", "Filter by device name(s), comma-separated")
			platform := fs.String("platform", "", "Filter by platform(s), comma-separated: "+strings.Join(devicePlatformList(), ", "))
			status := fs.String("status", "", "Filter by status: ENABLED, DISABLED")
			udid = fs.String("udid", "", "Filter by UDID(s), comma-separated")
			ids = fs.String("id", "", "Filter by device ID(s), comma-separated")
			sort = fs.String("sort", "", "Sort by id, -id, name, -name, platform, -platform, status, -status, udid, -udid")
			fields := fs.String("fields", "", "Fields to include: addedDate, deviceClass, model, name, platform, status, udid")

			return func() error {
				if err := shared.ValidateSort(*sort, "id", "-id", "name", "-name", "platform", "-platform", "status", "-status", "udid", "-udid"); err != nil {
					return d.UsageErr(fmt.Errorf("devices list: %w", err))
				}
				var err error
				if platformValues, err = normalizeDevicePlatforms(shared.SplitCSV(*platform)); err != nil {
					return fmt.Errorf("devices list: %w", d.UsageErr(err))
				}
				if statusValue, err = normalizeDeviceStatus(*status); err != nil {
					return d.UsageErr(fmt.Errorf("devices list: %w", err))
				}
				if fieldsValue, err = normalizeDeviceFields(*fields); err != nil {
					return d.UsageErr(fmt.Errorf("devices list: %w", err))
				}
				return nil
			}
		},
		FetchPage: func(ctx context.Context, client *asc.Client, _ string, limit int, next string) (asc.PaginatedResponse, error) {
			opts := []asc.DevicesOption{
				asc.WithDevicesNames(shared.SplitCSV(*name)),
				asc.WithDevicesUDIDs(shared.SplitCSV(*udid)),
				asc.WithDevicesIDs(shared.SplitCSV(*ids)),
				asc.Limit[asc.DevicesOption](limit),
				asc.NextURL[asc.DevicesOption](next),
			}
			if len(platformValues) > 0 {
				opts = append(opts, asc.WithDevicesPlatforms(platformValues))
			}
			if statusValue != "" {
				opts = append(opts, asc.WithDevicesStatus(statusValue))
			}
			if strings.TrimSpace(*sort) != "" {
				opts = append(opts, asc.WithDevicesSort(*sort))
			}
			if len(fieldsValue) > 0 {
				opts = append(opts, asc.WithDevicesFields(fieldsValue))
			}
			return client.GetDevices(ctx, opts...)
		},
	})
}

// newDevicesGetCommand returns the devices view subcommand.
func newDevicesGetCommand(d *shared.Deps) *ffcli.Command {
	var fieldsValue []string

	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Deps:       d,
		Name:       "view",
		ShortUsage: "asc devices view --id DEVICE_ID",
		ShortHelp:  "View a device by ID.",
		LongHelp: `View a device by ID.

Examples:
  asc devices view --id "DEVICE_ID"
  asc devices view --id "DEVICE_ID" --fields "name,udid,platform,status"`,
		IDUsage: "Device ID",
		IDType:  "devices",
		Flags: func(fs *flag.FlagSet) func() error {
			fields := fs.String("fields", "", "Fields to include: addedDate, deviceClass, model, name, platform, status, udid")
			return func() (err error) {
				if fieldsValue, err = normalizeDeviceFields(*fields); err != nil {
					return d.UsageErr(fmt.Errorf("devices view: %w", err))
				}
				return nil
			}
		},
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetDevice(ctx, id, fieldsValue)
		},
	})
}

// newDevicesLocalUDIDCommand returns the devices local-udid subcommand.
func newDevicesLocalUDIDCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("local-udid", flag.ExitOnError)

	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "local-udid",
		ShortUsage: "asc devices local-udid [flags]",
		ShortHelp:  "Get the local macOS hardware UDID.",
		LongHelp: `Get the local macOS hardware UDID.

Examples:
  asc devices local-udid
  asc devices local-udid --output table`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			localUDID, err := localMacUDID(ctx)
			if err != nil {
				return fmt.Errorf("devices local-udid: %w", err)
			}

			result := &asc.DeviceLocalUDIDResult{
				UDID:     localUDID,
				Platform: "MAC_OS",
			}

			return d.PrintOutput(result, *output.Output, *output.Pretty)
		},
	}
}

// newDevicesRegisterCommand returns the devices register subcommand.
func newDevicesRegisterCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("register", flag.ExitOnError)

	name := fs.String("name", "", "Device name")
	udid := fs.String("udid", "", "Device UDID (required unless --udid-from-system or --via-url)")
	udidFromSystem := fs.Bool("udid-from-system", false, "Use this Mac's provisioning UDID (macOS only)")
	viaURL := fs.Bool("via-url", false, "Collect a remote device UDID from a registration URL")
	listen := fs.String("listen", "127.0.0.1:0", "Loopback address for the registration server")
	publicURL := fs.String("public-url", "", "Externally reachable URL printed in the profile and QR code")
	ttl := fs.Duration("ttl", 30*time.Minute, "How long to wait for device callbacks")
	outputFile := fs.String("output-file", "", "Collect-only TSV for register-batch when --confirm is not set")
	confirm := fs.Bool("confirm", false, "Register collected devices in App Store Connect")
	maxDevices := fs.Int("max-devices", 0, "With --via-url, end the session after N (at least 1) new devices are registered or collected; unbounded when unset")
	stream := fs.Bool("stream", false, "With --via-url, write one JSON receipt line per device arrival before the final summary (requires --output json)")
	platform := fs.String("platform", "", "Device platform: "+strings.Join(devicePlatformList(), ", "))
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "register",
		ShortUsage: "asc devices register --name NAME --udid UDID --platform " + strings.Join(devicePlatformList(), "|"),
		ShortHelp:  "Register a new device.",
		LongHelp: `Register a new device.

Examples:
  asc devices register --name "iPhone 15" --udid "UDID" --platform IOS
  asc devices register --name "My Mac" --udid-from-system --platform MAC_OS
  asc devices register --via-url --output-file ./devices.tsv
  asc devices register --via-url --confirm --stream --output json --public-url "https://tunnel.example"
  asc devices register --via-url --confirm --max-devices 5 --public-url "https://tunnel.example"`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			nameValue := strings.TrimSpace(*name)
			if !*viaURL {
				var unused string
				fs.Visit(func(f *flag.Flag) {
					switch f.Name {
					case "listen", "public-url", "ttl", "output-file", "confirm", "stream", "max-devices":
						if unused == "" {
							unused = f.Name
						}
					}
				})
				if unused != "" {
					return d.MissingUsageErrorf("--%s requires --via-url", unused)
				}
			}
			if *viaURL {
				format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
				if err != nil {
					return err
				}
				if *stream {
					if format != "json" {
						return d.UsageError("--stream requires --output json")
					}
					if *output.Pretty {
						return d.InvalidUsageError("--stream cannot be combined with --pretty")
					}
				}
				maxDevicesSet := shared.FlagProvided(fs, "max-devices")
				if maxDevicesSet && *maxDevices < 1 {
					return d.InvalidUsageError("--max-devices must be at least 1")
				}
				options := deviceURLServeOptions{
					Name:           nameValue,
					Listen:         strings.TrimSpace(*listen),
					ListenExplicit: shared.FlagProvided(fs, "listen"),
					PublicURL:      strings.TrimSpace(*publicURL),
					TTL:            *ttl,
					Confirm:        *confirm,
					OutputFile:     strings.TrimSpace(*outputFile),
					MaxDevices:     *maxDevices,
				}
				if err := validateDeviceURLServeOptions(d, options); err != nil {
					return err
				}
				if strings.TrimSpace(*udid) != "" || *udidFromSystem {
					return d.InvalidUsageError("--via-url cannot be combined with --udid or --udid-from-system")
				}
				platformValue := strings.TrimSpace(*platform)
				if platformValue == "" {
					platformValue = "IOS"
				}
				platformValue, err = normalizeDevicePlatform(platformValue)
				if err != nil {
					return fmt.Errorf("devices register: %w", d.UsageErr(err))
				}
				if !*confirm && strings.TrimSpace(*outputFile) == "" {
					fmt.Fprintln(d.IO.ErrOut, "Error: --output-file is required without --confirm")
					return shared.MissingRequiredUsageError("--output-file")
				}
				var client *asc.Client
				if *confirm {
					created, err := d.Client()
					if err != nil {
						return fmt.Errorf("devices register: %w", err)
					}
					client = created
				}
				options.Platform = platformValue
				options.Client = client
				if *stream {
					defer shared.ReportClosedPipes()()
					options.Stream = d.IO.Out
				}
				result, err := serveDeviceRegistration(ctx, d, options)
				if result != nil {
					if printErr := d.PrintOutput(result, *output.Output, *output.Pretty); printErr != nil && err == nil {
						return printErr
					}
				}
				return err
			}
			if nameValue == "" {
				return d.RequiredFlag("--name")
			}

			udidValue := strings.TrimSpace(*udid)
			if *udidFromSystem && udidValue != "" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --udid and --udid-from-system are mutually exclusive")
				return flag.ErrHelp
			}
			if *udidFromSystem {
				localUDID, err := localMacUDID(ctx)
				if err != nil {
					return fmt.Errorf("devices register: %w", err)
				}
				udidValue = localUDID
			}
			if udidValue == "" {
				return d.RequiredFlag("--udid")
			}

			platformValue := strings.TrimSpace(*platform)
			if *udidFromSystem && platformValue == "" {
				platformValue = "MAC_OS"
			}
			if platformValue == "" {
				return d.RequiredFlag("--platform")
			}
			if *udidFromSystem && strings.ToUpper(platformValue) != "MAC_OS" {
				fmt.Fprintln(d.IO.ErrOut, "Error: --udid-from-system requires --platform MAC_OS")
				return flag.ErrHelp
			}

			platformValue, err := normalizeDevicePlatform(platformValue)
			if err != nil {
				return fmt.Errorf("devices register: %w", d.UsageErr(err))
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("devices register: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			existingDevice, err := findExistingDeviceByNormalizedUDID(requestCtx, client, udidValue, platformValue)
			if err != nil {
				return fmt.Errorf("devices register: failed to check existing devices: %w", err)
			}
			if existingDevice != nil {
				warnDisabledDevice(d.IO.ErrOut, existingDevice.Data)
				return d.PrintOutput(existingDevice, *output.Output, *output.Pretty)
			}

			attrs := asc.DeviceCreateAttributes{
				Name:     nameValue,
				UDID:     udidValue,
				Platform: asc.DevicePlatform(platformValue),
			}

			device, err := client.CreateDevice(requestCtx, attrs)
			if err != nil {
				return fmt.Errorf("devices register: failed to register: %w", err)
			}

			return d.PrintOutput(device, *output.Output, *output.Pretty)
		},
	}
}

func findExistingDeviceByNormalizedUDID(ctx context.Context, client *asc.Client, udidValue, platformValue string) (*asc.DeviceResponse, error) {
	targetUDID := normalizeDeviceUDIDForComparison(udidValue)
	if targetUDID == "" {
		return nil, nil
	}

	firstPage, err := client.GetDevices(
		ctx,
		asc.WithDevicesPlatforms([]string{platformValue}),
		asc.WithDevicesFields([]string{"name", "udid", "platform", "status"}),
		asc.Limit[asc.DevicesOption](200),
	)
	if err != nil {
		return nil, err
	}

	var found *asc.DeviceResponse
	err = asc.PaginateEach(ctx, firstPage, func(ctx context.Context, nextURL string) (asc.PaginatedResponse, error) {
		return client.GetDevices(ctx, asc.NextURL[asc.DevicesOption](nextURL))
	}, func(page asc.PaginatedResponse) error {
		devices, ok := page.(*asc.DevicesResponse)
		if !ok || devices == nil {
			return nil
		}
		for _, device := range devices.Data {
			if normalizeDeviceUDIDForComparison(device.Attributes.UDID) == targetUDID {
				found = &asc.DeviceResponse{Data: device}
				return errExistingDeviceFound
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errExistingDeviceFound) {
		return nil, err
	}
	return found, nil
}

// warnDisabledDevice says when an already registered device is disabled:
// registering it again does not enable it.
func warnDisabledDevice(stderr io.Writer, device asc.Resource[asc.DeviceAttributes]) {
	if device.Attributes.Status != asc.DeviceStatusDisabled {
		return
	}
	id := asc.SanitizeTerminalText(device.ID)
	fmt.Fprintf(stderr, "Warning: device %q is already registered but disabled. Enable it with: asc devices update --id %q --status ENABLED\n", id, id)
}

func normalizeDeviceUDIDForComparison(value string) string {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "-", "")
	value = strings.ReplaceAll(value, ":", "")
	return strings.ToUpper(value)
}

// newDevicesUpdateCommand returns the devices update subcommand.
func newDevicesUpdateCommand(d *shared.Deps) *ffcli.Command {
	fs := d.NewFlagSet("update", flag.ExitOnError)

	id := shared.BindResourceIDFlag(fs, "id", "devices", "Device ID")
	name := fs.String("name", "", "Device name")
	status := fs.String("status", "", "Device status: ENABLED, DISABLED")
	output := d.BindOutputFlags(fs)

	return &ffcli.Command{
		Name:       "update",
		ShortUsage: "asc devices update --id DEVICE_ID [--name NAME] [--status ENABLED|DISABLED]",
		ShortHelp:  "Update a device.",
		LongHelp: `Update a device by ID.

Examples:
  asc devices update --id "DEVICE_ID" --name "My iPhone"
  asc devices update --id "DEVICE_ID" --status DISABLED`,
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			idValue := strings.TrimSpace(*id)
			if idValue == "" {
				return d.RequiredFlag("--id")
			}

			nameValue := strings.TrimSpace(*name)
			statusRaw := strings.TrimSpace(*status)
			if nameValue == "" && statusRaw == "" {
				return d.UpdateFlagRequired(fs, name, status)
			}

			statusValue, err := normalizeDeviceStatus(statusRaw)
			if err != nil {
				return d.UsageErr(fmt.Errorf("devices update: %w", err))
			}

			client, err := d.Client()
			if err != nil {
				return fmt.Errorf("devices update: %w", err)
			}

			requestCtx, cancel := d.Timeout(ctx)
			defer cancel()

			attrs := asc.DeviceUpdateAttributes{}
			if nameValue != "" {
				attrs.Name = &nameValue
			}
			if statusValue != "" {
				statusEnum := asc.DeviceStatus(statusValue)
				attrs.Status = &statusEnum
			}

			device, err := client.UpdateDevice(requestCtx, idValue, attrs)
			if err != nil {
				return fmt.Errorf("devices update: failed to update: %w", err)
			}

			return d.PrintOutput(device, *output.Output, *output.Pretty)
		},
	}
}

func normalizeDevicePlatform(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", nil
	}
	platform, err := shared.NormalizeBundleIDPlatform("--platform", trimmed)
	if err != nil {
		return "", err
	}
	return string(platform), nil
}

func normalizeDevicePlatforms(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}

	normalized := make([]string, 0, len(values))
	for _, value := range values {
		platform, err := normalizeDevicePlatform(value)
		if err != nil {
			return nil, err
		}
		if platform != "" {
			normalized = append(normalized, platform)
		}
	}
	if len(normalized) == 0 {
		return nil, nil
	}
	return normalized, nil
}

func normalizeDeviceStatus(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", nil
	}
	normalized := strings.ToUpper(trimmed)
	if slices.Contains(deviceStatusList(), normalized) {
		return normalized, nil
	}
	return "", fmt.Errorf("--status must be one of: %s", strings.Join(deviceStatusList(), ", "))
}

func normalizeDeviceFields(value string) ([]string, error) {
	fields := shared.SplitCSV(value)
	if len(fields) == 0 {
		return nil, nil
	}

	allowed := map[string]struct{}{}
	for _, field := range deviceFieldsList() {
		allowed[field] = struct{}{}
	}
	for _, field := range fields {
		if _, ok := allowed[field]; !ok {
			return nil, fmt.Errorf("--fields must be one of: %s", strings.Join(deviceFieldsList(), ", "))
		}
	}

	return fields, nil
}

func devicePlatformList() []string {
	return shared.BundleIDPlatformList()
}

func deviceStatusList() []string {
	return []string{"ENABLED", "DISABLED"}
}

func deviceFieldsList() []string {
	return []string{"addedDate", "deviceClass", "model", "name", "platform", "status", "udid"}
}

func localMacUDID(ctx context.Context) (string, error) {
	if localUDIDGOOS != "darwin" {
		return "", fmt.Errorf("--udid-from-system is only supported on macOS")
	}

	commandCtx, cancel := context.WithTimeout(ctx, localUDIDCommandTimeout)
	defer cancel()

	output, err := runLocalUDIDCommand(commandCtx)
	if err != nil {
		// The helper's own timeout is not the request timeout, so it stays out.
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		}
		return "", fmt.Errorf("failed to read local hardware UUID: %w", err)
	}

	var report struct {
		Hardware []struct {
			PlatformUUID     string `json:"platform_UUID"`
			ProvisioningUDID string `json:"provisioning_UDID"`
		} `json:"SPHardwareDataType"`
	}
	if err := json.Unmarshal(output, &report); err != nil {
		return "", fmt.Errorf("failed to parse system_profiler output: %w", err)
	}
	for _, hardware := range report.Hardware {
		// Profiles match a Mac by its provisioning UDID. On Apple silicon that
		// is not the hardware UUID.
		if udid := cmp.Or(strings.TrimSpace(hardware.ProvisioningUDID), strings.TrimSpace(hardware.PlatformUUID)); udid != "" {
			return udid, nil
		}
	}

	return "", fmt.Errorf("unable to locate the provisioning UDID in system_profiler output")
}
