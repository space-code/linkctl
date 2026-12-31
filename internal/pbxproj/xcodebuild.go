package pbxproj

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/bitrise-io/go-xcode/xcodeproject/serialized"
	"github.com/bitrise-io/go-xcode/xcodeproject/xcodeproj"
)

// xcodebuildSettings reads build settings with xcodebuild. It reads all targets at once,
// because every call takes seconds.
type xcodebuildSettings struct {
	project string
	targets map[string]map[string]serialized.Object // by configuration and target name
}

func (x *xcodebuildSettings) of(target xcodeproj.Target, configuration string) (serialized.Object, error) {
	if _, ok := x.targets[configuration]; !ok {
		targets, err := runXcodebuild(x.project, configuration)
		if err != nil {
			return nil, fmt.Errorf("cannot read build settings with xcodebuild: %w", err)
		}
		if x.targets == nil {
			x.targets = map[string]map[string]serialized.Object{}
		}
		x.targets[configuration] = targets
	}
	settings, ok := x.targets[configuration][target.Name]
	if !ok {
		return nil, fmt.Errorf("xcodebuild returned no build settings for target %q", target.Name)
	}
	return settings, nil
}

func runXcodebuild(project, configuration string) (map[string]serialized.Object, error) {
	//nolint:gosec // the arguments are not passed through a shell
	out, err := exec.Command("xcodebuild", "-project", project, "-alltargets", "-configuration", configuration, "-showBuildSettings", "-json").Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		// Log messages come before the error.
		if _, message, ok := strings.Cut(string(exitErr.Stderr), "xcodebuild: error: "); ok {
			return nil, errors.New(strings.TrimSpace(message))
		}
		return nil, fmt.Errorf("%w: %s", err, bytes.TrimSpace(exitErr.Stderr))
	}
	if err != nil {
		return nil, err
	}

	var entries []struct {
		Target        string            `json:"target"`
		BuildSettings map[string]string `json:"buildSettings"`
	}
	if err := json.Unmarshal(out, &entries); err != nil {
		return nil, fmt.Errorf("unexpected output: %w", err)
	}
	targets := map[string]serialized.Object{}
	for _, entry := range entries {
		settings := serialized.Object{}
		for name, value := range entry.BuildSettings {
			settings[name] = value
		}
		targets[entry.Target] = settings
	}
	return targets, nil
}
