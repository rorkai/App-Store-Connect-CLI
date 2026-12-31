package asc

import "fmt"

// XcodeSimulatorInstallResult reports installation separately from verification.
// Local paths and raw simulator identifiers are omitted.
type XcodeSimulatorInstallResult struct {
	BundleID                  string `json:"bundleId"`
	Version                   string `json:"version"`
	BuildNumber               string `json:"buildNumber"`
	SimulatorIdentifierSHA256 string `json:"simulatorIdentifierSha256"`
	Installed                 bool   `json:"installed"`
	Verified                  bool   `json:"verified"`
	// Boot is set only with --boot, Launch only when a launch was attempted.
	Boot   *XcodeSimulatorInstallBoot `json:"boot,omitempty"`
	Launch *XcodeInstallLaunch        `json:"launch,omitempty"`
}

// XcodeSimulatorInstallBoot says whether the simulator finished booting and
// whether it was already booted before the command.
type XcodeSimulatorInstallBoot struct {
	Booted        bool `json:"booted"`
	AlreadyBooted bool `json:"alreadyBooted"`
}

func xcodeSimulatorInstallResultRows(result *XcodeSimulatorInstallResult) ([]string, [][]string) {
	rows := [][]string{
		{"bundle_id", result.BundleID},
		{"version", result.Version},
		{"build_number", result.BuildNumber},
		{"simulator_identifier_sha256", result.SimulatorIdentifierSHA256},
		{"installed", fmt.Sprintf("%t", result.Installed)},
		{"verified", fmt.Sprintf("%t", result.Verified)},
	}
	if result.Boot != nil {
		rows = append(
			rows,
			[]string{"booted", fmt.Sprintf("%t", result.Boot.Booted)},
			[]string{"already_booted", fmt.Sprintf("%t", result.Boot.AlreadyBooted)},
		)
	}
	if result.Launch != nil {
		rows = append(rows, []string{"launch_started", fmt.Sprintf("%t", result.Launch.Started)})
	}
	return []string{"Field", "Value"}, rows
}
