package devices

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/space-code/linkctl/pkg/cmdutil"
	"github.com/space-code/linkctl/pkg/iostreams"
)

func newFactory(t *testing.T) (*cmdutil.Factory, *bytes.Buffer) {
	t.Helper()

	ios, _, stdout, _ := iostreams.Test()

	f := &cmdutil.Factory{
		AppVersion:     "1.0.0",
		ExecutableName: "linkctl",
		IOStreams:      ios,
	}

	return f, stdout
}

func oneBooted(...string) ([]byte, error) {
	return []byte(`{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-27-2":[{"udid":"AAA","name":"iPhone 17","state":"Booted","isAvailable":true}]}}`), nil
}

func TestDevicesCmd_LookupFailure(t *testing.T) {
	broken := func(...string) ([]byte, error) { return nil, errors.New("simctl is broken") }

	f, stdout := newFactory(t)
	cmd := newCmdDevices(f, broken)
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "simctl is broken") {
		t.Errorf("unexpected error: %v", err)
	}
	if strings.Contains(stdout.String(), "No iOS devices found") {
		t.Error("a failed lookup must not be reported as an empty list")
	}

	f, stdout = newFactory(t)
	cmd = newCmdDevices(f, broken)
	cmd.SilenceUsage = true // cobra prints usage to the process stdout otherwise
	cmd.SetArgs([]string{"--json"})
	if err := cmd.Execute(); err == nil {
		t.Error("expected an error in JSON mode")
	}
	var result devicesJSON
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("output is not valid JSON: %v\ngot: %s", err, stdout)
	}
	if result.IOS == nil || !strings.Contains(result.Error, "simctl is broken") {
		t.Errorf("unexpected result: %+v", result)
	}
}

func TestDevicesCmd_NoError(t *testing.T) {
	f, _ := newFactory(t)
	cmd := newCmdDevices(f, oneBooted)
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDevicesCmd_JSONOutput_HasAllKeys(t *testing.T) {
	f, stdout := newFactory(t)
	cmd := newCmdDevices(f, oneBooted)
	cmd.SetArgs([]string{"--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	raw := stdout.String()
	for _, key := range []string{"ios", "tools"} {
		if !strings.Contains(raw, key) {
			t.Errorf("JSON output missing key %s\ngot: %s", key, raw)
		}
	}
}

func TestDevicesCmd_UnknownFlag(t *testing.T) {
	f, _ := newFactory(t)
	cmd := newCmdDevices(f, oneBooted)
	cmd.SetArgs([]string{"--unknown"})
	if err := cmd.Execute(); err == nil {
		t.Fatalf("unexpected error for unknown flag")
	}
}

func TestDevicesCmd_JSONOutput_Shape(t *testing.T) {
	f, stdout := newFactory(t)
	cmd := newCmdDevices(f, oneBooted)
	cmd.SetArgs([]string{"--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var payload struct {
		IOS   []string        `json:"ios"`
		Tools map[string]bool `json:"tools"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("output is not valid JSON: %v\ngot: %s", err, stdout.String())
	}

	if len(payload.IOS) != 1 || payload.IOS[0] != "iPhone 17 (AAA)" {
		t.Errorf("unexpected devices: %v", payload.IOS)
	}

	for _, key := range []string{"xcrun"} {
		if _, ok := payload.Tools[key]; !ok {
			t.Errorf("uexpected tools map to contain key %q", key)
		}
	}
}
