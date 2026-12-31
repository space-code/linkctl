package simulator

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

// Runner executes xcrun with the given arguments and returns its stdout.
// Tests replace it to work without Xcode or a running simulator.
type Runner func(args ...string) ([]byte, error)

// Xcrun is the Runner backed by the real tool. Its errors include stderr.
func Xcrun(args ...string) ([]byte, error) {
	out, err := exec.Command("xcrun", args...).Output() //nolint:gosec // no shell involved
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
		return out, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
	}
	return out, err
}

// Device is an iOS simulator as reported by simctl.
type Device struct {
	UDID        string `json:"udid"`
	Name        string `json:"name"`
	State       string `json:"state"`
	IsAvailable bool   `json:"isAvailable"`
}

func (d Device) String() string {
	return fmt.Sprintf("%s (%s)", d.Name, d.UDID)
}

type simctlOutput struct {
	Devices map[string][]Device `json:"devices"`
}

func CheckToolsAvailable() map[string]bool {
	available := make(map[string]bool)
	for _, tool := range []string{"xcrun"} {
		_, err := exec.LookPath(tool)
		available[tool] = err == nil
	}
	return available
}

// BootedDevices returns the booted iOS simulators sorted by name.
func BootedDevices(run Runner) ([]Device, error) {
	out, err := run("simctl", "list", "devices", "booted", "--json")
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New("xcrun not found: iOS simulators require macOS with Xcode installed")
	}
	if err != nil {
		return nil, fmt.Errorf("xcrun simctl failed: %w", err)
	}

	var payload simctlOutput
	if err := json.Unmarshal(out, &payload); err != nil {
		return nil, fmt.Errorf("failed to parse simctl JSON: %w", err)
	}

	var booted []Device
	for runtime, runtimeDevices := range payload.Devices {
		// Keys look like "com.apple.CoreSimulator.SimRuntime.iOS-27-2". Skip watchOS,
		// tvOS and visionOS.
		if !strings.Contains(runtime, ".SimRuntime.iOS-") {
			continue
		}
		for _, d := range runtimeDevices {
			if strings.EqualFold(d.State, "Booted") && d.IsAvailable {
				booted = append(booted, d)
			}
		}
	}
	sort.Slice(booted, func(i, j int) bool { return booted[i].String() < booted[j].String() })
	return booted, nil
}

// SelectDevice picks the simulator matching the name or UDID in filter. With an
// empty filter it returns the only device and refuses to guess between several.
func SelectDevice(devices []Device, filter string) (Device, error) {
	if len(devices) == 0 {
		return Device{}, errors.New("no booted iOS simulators, start one in Simulator.app or with 'xcrun simctl boot <device>'")
	}

	matches := devices
	if filter != "" {
		matches = nil
		for _, d := range devices {
			if strings.EqualFold(d.UDID, filter) || strings.EqualFold(d.Name, filter) {
				matches = append(matches, d)
			}
		}
	}

	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return Device{}, fmt.Errorf("simulator %q is not booted, booted simulators:%s", filter, bulletList(devices))
	default:
		return Device{}, fmt.Errorf("several simulators match, choose one with --device <udid>:%s", bulletList(matches))
	}
}

// ErrNoHandler means that the simulator has no app for the link's scheme.
var ErrNoHandler = errors.New("no app installed on the simulator handles this link")

// OpenURL asks the simulator to open link, as if the user had tapped it.
func OpenURL(run Runner, udid, link string) error {
	_, err := run("simctl", "openurl", udid, link)
	if err != nil && strings.Contains(err.Error(), "LSApplicationWorkspaceErrorDomain error 115") {
		return ErrNoHandler
	}
	return err
}

func bulletList(devices []Device) string {
	var b strings.Builder
	for _, d := range devices {
		b.WriteString("\n  " + d.String())
	}
	return b.String()
}

// swcutilPath is the tool that manages the Universal Links database, relative to
// the root of the simulator runtime.
const swcutilPath = "/System/Library/PrivateFrameworks/SharedWebCredentials.framework/Support/swcutil"

// ResetUniversalLinksCache clears the simulator's database of associated domains
// and restarts the daemon that owns it. Other simulators and the Mac are not affected.
func ResetUniversalLinksCache(run Runner, udid string) error {
	// simctl spawn resolves absolute paths on the Mac, not inside the runtime.
	out, err := run("simctl", "getenv", udid, "SIMULATOR_ROOT")
	if err != nil {
		return fmt.Errorf("cannot locate the simulator runtime: %w", err)
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return errors.New("cannot locate the simulator runtime: SIMULATOR_ROOT is empty")
	}

	if _, err := run("simctl", "spawn", udid, root+swcutilPath, "reset"); err != nil {
		return fmt.Errorf("swcutil reset failed: %w", err)
	}
	return nil
}
