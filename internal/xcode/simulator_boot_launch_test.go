package xcode

import (
	"context"
	"debug/macho"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"howett.net/plist"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
)

const simulatorFixtureUDID = "11111111-1111-1111-1111-111111111111"

func stubSimulatorTools(t *testing.T, state string, run func(args []string) ([]byte, error)) *[]string {
	t.Helper()
	oldGOOS, oldList, oldRun := runtimeGOOS, simulatorInstallList, simulatorInstallRun
	t.Cleanup(func() { runtimeGOOS, simulatorInstallList, simulatorInstallRun = oldGOOS, oldList, oldRun })
	runtimeGOOS = "darwin"
	simulatorInstallList = func(context.Context) ([]byte, error) {
		return []byte(`{"devicetypes":[{"identifier":"phone","productFamily":"iPhone"}],
			"runtimes":[{"identifier":"com.apple.CoreSimulator.SimRuntime.iOS-27-2","version":"27.2","supportedArchitectures":["arm64"]}],
			"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-27-2":[{"udid":"` + simulatorFixtureUDID + `","state":"` + state + `","isAvailable":true,"deviceTypeIdentifier":"phone"}]}}`), nil
	}
	calls := &[]string{}
	simulatorInstallRun = func(_ context.Context, args ...string) ([]byte, error) {
		*calls = append(*calls, strings.Join(args, " "))
		return run(args)
	}
	return calls
}

func TestInstallSimulatorBootsAndLaunchesOnlyOnRequest(t *testing.T) {
	app := simulatorFixtureApp(t, "iphonesimulator", "1.0")
	const (
		boot      = "simctl bootstatus " + simulatorFixtureUDID + " -b"
		container = "simctl get_app_container " + simulatorFixtureUDID + " com.example.fixture app"
		launch    = "simctl launch " + simulatorFixtureUDID + " com.example.fixture"
	)
	install := "simctl install " + simulatorFixtureUDID + " " + app
	for _, tc := range []struct {
		name         string
		state        string
		boot, launch bool
		fail, cancel string
		wantCalls    []string
		wantBoot     *asc.XcodeSimulatorInstallBoot
		wantLaunch   *asc.XcodeInstallLaunch
		wantErr      string
	}{
		{name: "shut down without --boot", state: "Shutdown", launch: true, wantErr: "--boot"},
		{
			name: "boot and launch", state: "Shutdown", boot: true, launch: true,
			wantCalls: []string{boot, install, container, launch},
			wantBoot:  &asc.XcodeSimulatorInstallBoot{Booted: true}, wantLaunch: &asc.XcodeInstallLaunch{Started: true},
		},
		{
			name: "already booted", state: "Booted", boot: true,
			wantCalls: []string{boot, install, container},
			wantBoot:  &asc.XcodeSimulatorInstallBoot{Booted: true, AlreadyBooted: true},
		},
		{
			name: "boot fails", state: "Shutdown", boot: true, launch: true, fail: "bootstatus",
			wantCalls: []string{boot}, wantBoot: &asc.XcodeSimulatorInstallBoot{}, wantErr: "could not be booted",
		},
		{
			name: "verification fails", state: "Booted", launch: true, fail: "get_app_container",
			wantCalls: []string{install, container}, wantErr: "could not be inspected",
		},
		{
			name: "launch fails", state: "Booted", launch: true, fail: "launch",
			wantCalls:  []string{install, container, launch},
			wantLaunch: &asc.XcodeInstallLaunch{}, wantErr: "could not launch",
		},
		{
			name: "cancelled during launch", state: "Booted", launch: true, cancel: "launch",
			wantCalls:  []string{install, container, launch},
			wantLaunch: &asc.XcodeInstallLaunch{}, wantErr: context.Canceled.Error(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := stubSimulatorTools(t, tc.state, func(args []string) ([]byte, error) {
				if args[1] == tc.cancel {
					cancel()
				}
				if args[1] == tc.fail {
					return nil, errors.New("simctl failed")
				}
				return []byte(app + "\n"), nil
			})
			result, err := InstallSimulator(ctx, SimulatorInstallOptions{AppPath: app, UDID: simulatorFixtureUDID, Timeout: time.Minute, Boot: tc.boot, Launch: tc.launch})
			if (err == nil) != (tc.wantErr == "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err=%v, want %q", err, tc.wantErr)
			}
			if strings.Join(*calls, ",") != strings.Join(tc.wantCalls, ",") {
				t.Fatalf("calls=%q want=%q", *calls, tc.wantCalls)
			}
			if tc.wantCalls == nil {
				return
			}
			if !reflect.DeepEqual(result.Boot, tc.wantBoot) || !reflect.DeepEqual(result.Launch, tc.wantLaunch) {
				t.Fatalf("boot=%+v launch=%+v", result.Boot, result.Launch)
			}
			if (tc.fail == "launch" || tc.cancel == "launch") && (!result.Installed || !result.Verified) {
				t.Fatalf("launch failure lost the installation: %+v", result)
			}
		})
	}
}

func TestSimulatorBootProgressIsNotLimited(t *testing.T) {
	originalCommandContext := commandContextFn
	t.Cleanup(func() { commandContextFn = originalCommandContext })
	useTrustedTestCommandNames(t)
	commandContextFn = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "sh", "-c", "head -c 200000 /dev/zero; head -c 200000 /dev/zero >&2")
	}
	if _, err := runSimulatorInstallCommand(context.Background(), "simctl", "bootstatus", simulatorFixtureUDID, "-b"); err != nil {
		t.Fatalf("long boot progress failed the boot: %v", err)
	}
}

func TestInstallSimulatorExplainsIncompatibleAppBeforeTouchingSimulator(t *testing.T) {
	for _, tc := range []struct {
		name     string
		minimum  string
		families []int
		cpu      macho.Cpu
		second   macho.Cpu
		want     []string
	}{
		{name: "compatible", minimum: "27.2.0", families: []int{1, 2}, cpu: macho.CpuArm64},
		{name: "newer iOS", minimum: "27.10", families: []int{1}, cpu: macho.CpuArm64, want: []string{"needs iOS 27.10 or later and the simulator runs iOS 27.2"}},
		{name: "iPad only", minimum: "18.0", families: []int{2}, cpu: macho.CpuArm64, want: []string{"iPad only"}},
		{name: "architecture", minimum: "18.0", families: []int{1}, cpu: macho.CpuAmd64, want: []string{"built for x86_64 and the simulator runs arm64"}},
		{name: "universal with a usable slice", minimum: "18.0", families: []int{1}, cpu: macho.CpuAmd64, second: macho.CpuArm64},
		{name: "universal without one", minimum: "18.0", families: []int{1}, cpu: macho.CpuAmd64, second: macho.Cpu386, want: []string{"built for x86_64, i386 and the simulator runs arm64"}},
		{name: "all", minimum: "28", families: []int{2}, cpu: macho.CpuAmd64, want: []string{"iOS 28", "iPad only", "x86_64"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := simulatorFixtureApp(t, "iphonesimulator", "1.0")
			data, err := plist.Marshal(map[string]any{
				"CFBundleIdentifier": "com.example.fixture", "CFBundleExecutable": "Fixture", "CFBundleShortVersionString": "1.0", "CFBundleVersion": "1",
				"DTPlatformName": "iphonesimulator", "MinimumOSVersion": tc.minimum, "UIDeviceFamily": tc.families,
			}, plist.BinaryFormat)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(app, "Info.plist"), data, 0o600); err != nil {
				t.Fatal(err)
			}
			header := make([]byte, 32)
			binary.LittleEndian.PutUint32(header, macho.Magic64)
			binary.LittleEndian.PutUint32(header[4:], uint32(tc.cpu))
			binary.LittleEndian.PutUint32(header[12:], uint32(macho.TypeExec))
			if tc.second != 0 {
				header = make([]byte, 48)
				binary.BigEndian.PutUint32(header, macho.MagicFat)
				binary.BigEndian.PutUint32(header[4:], 2)
				binary.BigEndian.PutUint32(header[8:], uint32(tc.cpu))
				binary.BigEndian.PutUint32(header[28:], uint32(tc.second))
			}
			if err := os.WriteFile(filepath.Join(app, "Fixture"), header, 0o700); err != nil {
				t.Fatal(err)
			}
			calls := stubSimulatorTools(t, "Shutdown", func([]string) ([]byte, error) { return []byte(app), nil })

			_, err = InstallSimulator(context.Background(), SimulatorInstallOptions{AppPath: app, UDID: simulatorFixtureUDID, Timeout: time.Minute, Boot: true})
			if len(tc.want) == 0 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var incompatible *SimulatorIncompatibleError
			if !errors.As(err, &incompatible) || len(incompatible.Reasons) != len(tc.want) || len(*calls) != 0 {
				t.Fatalf("err=%v calls=%q", err, *calls)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("err=%v, want %q", err, want)
				}
			}
		})
	}
}
