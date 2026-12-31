package xcode

import (
	"debug/macho"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

// SimulatorIncompatibleError lists why an app cannot run on the simulator.
type SimulatorIncompatibleError struct {
	Reasons []string
}

func (e *SimulatorIncompatibleError) Error() string {
	return "the app cannot run on this simulator: " + strings.Join(e.Reasons, "; ")
}

// simulatorInventory is the part of `simctl list -j` an install needs.
type simulatorInventory struct {
	Devices map[string][]struct {
		UDID       string `json:"udid"`
		State      string `json:"state"`
		Available  bool   `json:"isAvailable"`
		DeviceType string `json:"deviceTypeIdentifier"`
	} `json:"devices"`
	DeviceTypes []struct {
		Identifier    string `json:"identifier"`
		ProductFamily string `json:"productFamily"`
	} `json:"devicetypes"`
	Runtimes []struct {
		Identifier    string   `json:"identifier"`
		Version       string   `json:"version"`
		Architectures []string `json:"supportedArchitectures"`
	} `json:"runtimes"`
}

type simulatorTarget struct {
	state, runtime, deviceType string
}

// incompatibilities compares the app with the simulator. Anything either side
// does not state is left for the installation itself to judge.
func (app *simulatorAppSnapshot) incompatibilities(list simulatorInventory, target simulatorTarget) []string {
	var reasons []string
	var architectures []string
	for _, runtime := range list.Runtimes {
		if runtime.Identifier != target.runtime {
			continue
		}
		if olderSystemVersion(runtime.Version, app.minimumOS) {
			reasons = append(reasons, fmt.Sprintf("it needs iOS %s or later and the simulator runs iOS %s", app.minimumOS, runtime.Version))
		}
		architectures = runtime.Architectures
	}
	for _, deviceType := range list.DeviceTypes {
		// iPhone apps also run on iPad, so only an iPad-only app can miss.
		if deviceType.Identifier == target.deviceType && deviceType.ProductFamily == "iPhone" &&
			slices.Contains(app.deviceFamilies, "2") && !slices.Contains(app.deviceFamilies, "1") {
			reasons = append(reasons, "it is built for iPad only and the simulator is an iPhone")
		}
	}
	if len(architectures) > 0 {
		built := machOArchitectures(app.executable)
		if len(built) > 0 && !slices.ContainsFunc(built, func(architecture string) bool {
			return slices.Contains(architectures, architecture)
		}) {
			reasons = append(reasons, fmt.Sprintf("it is built for %s and the simulator runs %s", strings.Join(built, ", "), strings.Join(architectures, ", ")))
		}
	}
	return reasons
}

// olderSystemVersion reports whether version is older than minimum. Versions
// that are not dotted numbers are never older.
func olderSystemVersion(version, minimum string) bool {
	have, haveOK := systemVersionParts(version)
	need, needOK := systemVersionParts(minimum)
	return haveOK && needOK && slices.Compare(have, need) < 0
}

func systemVersionParts(version string) ([]uint64, bool) {
	var parts []uint64
	for _, field := range strings.Split(version, ".") {
		part, err := strconv.ParseUint(field, 10, 32)
		if err != nil {
			return nil, false
		}
		parts = append(parts, part)
	}
	for len(parts) > 0 && parts[len(parts)-1] == 0 {
		parts = parts[:len(parts)-1]
	}
	return parts, true
}

// machOArchitectures names the architectures of an executable from its first
// bytes, or none when it is not one or holds one this check does not know.
func machOArchitectures(executable io.ReaderAt) []string {
	const (
		fatHeaderSize = 8
		fatEntrySize  = 20
		maxFatEntries = 16
	)
	header := make([]byte, fatHeaderSize+maxFatEntries*fatEntrySize)
	n, err := executable.ReadAt(header, 0)
	if err != nil && !errors.Is(err, io.EOF) || n < fatHeaderSize {
		return nil
	}

	var cpus []macho.Cpu
	switch magic := binary.LittleEndian.Uint32(header); {
	case magic == macho.Magic64 || magic == macho.Magic32:
		cpus = append(cpus, macho.Cpu(binary.LittleEndian.Uint32(header[4:])))
	case binary.BigEndian.Uint32(header) == macho.MagicFat:
		count := binary.BigEndian.Uint32(header[4:])
		if count > maxFatEntries {
			return nil
		}
		for entry := range int(count) {
			cpus = append(cpus, macho.Cpu(binary.BigEndian.Uint32(header[fatHeaderSize+entry*fatEntrySize:])))
		}
	}
	var names []string
	for _, cpu := range cpus {
		switch cpu {
		case macho.CpuArm64:
			names = append(names, "arm64")
		case macho.CpuAmd64:
			names = append(names, "x86_64")
		case macho.Cpu386:
			names = append(names, "i386")
		default:
			return nil
		}
	}
	return names
}
