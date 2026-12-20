package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	sessionBusHelperEnv = "ASC_TEST_SESSION_BUS_HELPER"
	sessionBusMarkerEnv = "ASC_TEST_DBUS_LAUNCH_MARKER"
	sessionBusAddress   = "DBUS_SESSION_BUS_ADDRESS"
)

func TestSessionBusHelperProcess(t *testing.T) {
	if os.Getenv(sessionBusHelperEnv) != "1" {
		return
	}
	fmt.Printf("address=%q\n", os.Getenv(sessionBusAddress))
}

func TestStartupDoesNotLaunchASessionBus(t *testing.T) {
	runtimeDirectory := filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
	for _, name := range []string{"bus", "dbus-session"} {
		if _, err := os.Stat(filepath.Join(runtimeDirectory, name)); !os.IsNotExist(err) {
			t.Skipf("%s exists, so the D-Bus client finds a session bus and never runs dbus-launch", filepath.Join(runtimeDirectory, name))
		}
	}

	unset := []string(nil)
	tests := []struct {
		name        string
		environment []string
		wantAddress string
	}{
		{name: "unset address", environment: unset, wantAddress: "disabled:"},
		{name: "empty address", environment: []string{sessionBusAddress + "="}, wantAddress: "disabled:"},
		{name: "autolaunch address", environment: []string{sessionBusAddress + "=autolaunch:"}, wantAddress: "disabled:"},
		{name: "explicit address is kept", environment: []string{sessionBusAddress + "=unix:path=/nonexistent/asc-test-bus"}, wantAddress: "unix:path=/nonexistent/asc-test-bus"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			binDirectory := t.TempDir()
			marker := filepath.Join(t.TempDir(), "launched")
			script := "#!/bin/sh\n: > \"$" + sessionBusMarkerEnv + "\"\nexit 1\n"
			if err := os.WriteFile(filepath.Join(binDirectory, "dbus-launch"), []byte(script), 0o755); err != nil {
				t.Fatalf("write fake dbus-launch: %v", err)
			}

			cmd := exec.Command(os.Args[0], "-test.run=^TestSessionBusHelperProcess$")
			cmd.Env = append([]string{
				"PATH=" + binDirectory,
				"HOME=" + t.TempDir(),
				sessionBusHelperEnv + "=1",
				sessionBusMarkerEnv + "=" + marker,
			}, test.environment...)
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("helper process error: %v\n%s", err, output)
			}

			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("startup ran dbus-launch (marker stat error = %v)", err)
			}
			want := fmt.Sprintf("address=%q\n", test.wantAddress)
			if !strings.Contains(string(output), want) {
				t.Fatalf("helper output = %q, want it to contain %q", output, want)
			}
		})
	}
}
