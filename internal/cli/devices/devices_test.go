package devices

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"strings"
	"testing"
	"time"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newTestDeps returns deps with buffered streams and the request timeout.
func newTestDeps() *shared.Deps {
	return &shared.Deps{
		IO:      &shared.IO{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}},
		Timeout: shared.ContextWithTimeout,
	}
}

func TestDevicesRegisterCommand_UDIDConflict(t *testing.T) {
	cmd := newDevicesRegisterCommand(newTestDeps())

	if err := cmd.FlagSet.Parse([]string{"--name", "Device", "--udid", "UDID", "--udid-from-system", "--platform", "MAC_OS"}); err != nil {
		t.Fatalf("failed to parse flags: %v", err)
	}

	if err := cmd.Exec(context.Background(), []string{}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp when udid flags conflict, got %v", err)
	}
}

func TestDevicePlatformContract(t *testing.T) {
	if got := strings.Join(devicePlatformList(), ", "); got != "IOS, MAC_OS, UNIVERSAL" {
		t.Fatalf("devicePlatformList() = %q, want %q", got, "IOS, MAC_OS, UNIVERSAL")
	}

	tests := []struct {
		name    string
		value   string
		want    string
		wantErr string
	}{
		{name: "iOS", value: " ios ", want: "IOS"},
		{name: "macOS", value: "mac_os", want: "MAC_OS"},
		{name: "universal", value: "universal", want: "UNIVERSAL"},
		{name: "reject tvOS", value: "TV_OS", wantErr: "--platform must be one of: IOS, MAC_OS, UNIVERSAL"},
		{name: "reject visionOS", value: "VISION_OS", wantErr: "--platform must be one of: IOS, MAC_OS, UNIVERSAL"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := normalizeDevicePlatform(tt.value)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("normalizeDevicePlatform(%q) error = %v, want %q", tt.value, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeDevicePlatform(%q) error = %v", tt.value, err)
			}
			if got != tt.want {
				t.Fatalf("normalizeDevicePlatform(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

func TestLocalMacUDID_RejectsNonDarwin(t *testing.T) {
	prevGOOS := localUDIDGOOS
	localUDIDGOOS = "linux"
	t.Cleanup(func() {
		localUDIDGOOS = prevGOOS
	})

	_, err := localMacUDID(context.Background())
	if err == nil {
		t.Fatal("expected error on non-macOS")
	}
	if !strings.Contains(err.Error(), "only supported on macOS") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLocalMacUDID_PrefersProvisioningUDID(t *testing.T) {
	const hardwareUUID = "A1B2C3D4-E5F6-7890-ABCD-1234567890EF"
	tests := []struct {
		name   string
		output string
		want   string
	}{
		{
			name:   "Apple silicon",
			output: `{"SPHardwareDataType":[{"platform_UUID":"` + hardwareUUID + `","provisioning_UDID":"00001111-000A1B2C3D4E5F60"}]}`,
			want:   "00001111-000A1B2C3D4E5F60",
		},
		{
			name:   "no provisioning UDID reported",
			output: `{"SPHardwareDataType":[{"platform_UUID":"` + hardwareUUID + `"}]}`,
			want:   hardwareUUID,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prevGOOS := localUDIDGOOS
			prevRunner := runLocalUDIDCommand
			localUDIDGOOS = "darwin"
			runLocalUDIDCommand = func(context.Context) ([]byte, error) {
				return []byte(tt.output), nil
			}
			t.Cleanup(func() {
				localUDIDGOOS = prevGOOS
				runLocalUDIDCommand = prevRunner
			})

			got, err := localMacUDID(context.Background())
			if err != nil {
				t.Fatalf("localMacUDID() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("localMacUDID() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLocalMacUDID_StopsWithTheCommand(t *testing.T) {
	prevGOOS, prevRunner := localUDIDGOOS, runLocalUDIDCommand
	t.Cleanup(func() { localUDIDGOOS, runLocalUDIDCommand = prevGOOS, prevRunner })
	localUDIDGOOS = "darwin"
	runLocalUDIDCommand = func(ctx context.Context) ([]byte, error) {
		if ctx.Err() != nil {
			return nil, errors.New("signal: killed")
		}
		return []byte(`{"SPHardwareDataType":[{"platform_UUID":"A1B2"}]}`), nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := newDevicesLocalUDIDCommand(newTestDeps())
	if err := cmd.Exec(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("local-udid error = %v, want context.Canceled", err)
	}
}

func TestLocalMacUDID_UsesContextTimeout(t *testing.T) {
	prevGOOS := localUDIDGOOS
	prevRunner := runLocalUDIDCommand
	prevTimeout := localUDIDCommandTimeout
	localUDIDGOOS = "darwin"
	localUDIDCommandTimeout = 3 * time.Second
	runLocalUDIDCommand = func(ctx context.Context) ([]byte, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("expected deadline in context")
		}
		if time.Until(deadline) <= 0 || time.Until(deadline) > 4*time.Second {
			t.Fatalf("unexpected deadline: %v", deadline)
		}
		return nil, context.DeadlineExceeded
	}
	t.Cleanup(func() {
		localUDIDGOOS = prevGOOS
		runLocalUDIDCommand = prevRunner
		localUDIDCommandTimeout = prevTimeout
	})

	_, err := localMacUDID(context.Background())
	if err == nil {
		t.Fatal("expected error when command fails")
	}
	if !strings.Contains(err.Error(), "failed to read local hardware UUID") {
		t.Fatalf("unexpected error: %v", err)
	}
}
