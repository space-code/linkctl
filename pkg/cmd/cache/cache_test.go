package cache

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/space-code/linkctl/pkg/cmdutil"
	"github.com/space-code/linkctl/pkg/iostreams"
)

const (
	iPhone = `{"udid":"AAA","name":"iPhone 17","state":"Booted","isAvailable":true}`
	iPad   = `{"udid":"BBB","name":"iPad Air","state":"Booted","isAvailable":true}`

	swcutil = "/Runtimes/iOS 27.2/System/Library/PrivateFrameworks/SharedWebCredentials.framework/Support/swcutil"
)

// fakeXcrun lists the given devices and records spawn calls.
type fakeXcrun struct {
	devices  []string
	root     string
	rootErr  error
	spawnErr error
	spawned  []string
}

func (x *fakeXcrun) run(args ...string) ([]byte, error) {
	switch args[1] {
	case "getenv":
		return []byte(x.root + "\n"), x.rootErr
	case "spawn":
		x.spawned = append(x.spawned, strings.Join(args[2:], "|"))
		return nil, x.spawnErr
	default:
		return []byte(fmt.Sprintf(
			`{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-27-2":[%s]}}`, strings.Join(x.devices, ","),
		)), nil
	}
}

func execute(x *fakeXcrun, args ...string) (*bytes.Buffer, error) {
	ios, _, stdout, _ := iostreams.Test()
	cmd := newCmdCacheReset(&cmdutil.Factory{IOStreams: ios}, x.run)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs(append([]string{"--platform", "ios"}, args...))
	return stdout, cmd.Execute()
}

func TestCacheReset(t *testing.T) {
	const root = "/Runtimes/iOS 27.2"

	tests := []struct {
		name        string
		xcrun       fakeXcrun
		args        []string
		wantSpawned string
		wantErr     string
	}{
		{name: "only device", xcrun: fakeXcrun{devices: []string{iPhone}, root: root}, wantSpawned: "AAA|" + swcutil + "|reset"},
		{name: "device by name", xcrun: fakeXcrun{devices: []string{iPhone, iPad}, root: root}, args: []string{"-d", "ipad air"}, wantSpawned: "BBB|" + swcutil + "|reset"},
		{name: "several devices", xcrun: fakeXcrun{devices: []string{iPhone, iPad}, root: root}, wantErr: "choose one with --device"},
		{name: "unknown device", xcrun: fakeXcrun{devices: []string{iPhone}, root: root}, args: []string{"-d", "Pixel"}, wantErr: `"Pixel" is not booted`},
		{name: "no devices", xcrun: fakeXcrun{root: root}, wantErr: "no booted iOS simulators"},
		{name: "runtime lookup fails", xcrun: fakeXcrun{devices: []string{iPhone}, rootErr: errors.New("boom")}, wantErr: "boom"},
		{name: "runtime unknown", xcrun: fakeXcrun{devices: []string{iPhone}}, wantErr: "SIMULATOR_ROOT is empty"},
		{name: "reset fails", xcrun: fakeXcrun{devices: []string{iPhone}, root: root, spawnErr: errors.New("boom")}, wantSpawned: "AAA|" + swcutil + "|reset", wantErr: "iPhone 17 (AAA): swcutil reset failed: boom"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			x := tt.xcrun
			stdout, err := execute(&x, tt.args...)

			if got := strings.Join(x.spawned, "; "); got != tt.wantSpawned {
				t.Errorf("spawned %q, want %q", got, tt.wantSpawned)
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error = %v, want it to contain %q", err, tt.wantErr)
				}
				if stdout.Len() != 0 {
					t.Errorf("unexpected output: %s", stdout)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(stdout.String(), "Successfully reset") {
				t.Errorf("unexpected output: %s", stdout)
			}
		})
	}
}

func TestCacheReset_JSON(t *testing.T) {
	for _, spawnErr := range []error{nil, errors.New("boom")} {
		x := &fakeXcrun{devices: []string{iPhone}, root: "/r", spawnErr: spawnErr}
		stdout, err := execute(x, "--json")
		if (err != nil) != (spawnErr != nil) {
			t.Errorf("error = %v, want failure: %t", err, spawnErr != nil)
		}

		var got ResetResult
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout)
		}
		if got.Success != (spawnErr == nil) || (got.Error == "") != (spawnErr == nil) || got.Device != "AAA" || got.DeviceName != "iPhone 17" {
			t.Errorf("unexpected result: %+v", got)
		}
	}
}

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

func TestCacheResetCmd_MissingRequiredPlatformFlag(t *testing.T) {
	f, _ := newFactory(t)
	cmd := NewCmdCacheReset(f)
	cmd.SetArgs([]string{})

	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error when --platform flag is missing")
	}
}

func TestCacheResetCmd_UnknownFlag(t *testing.T) {
	f, _ := newFactory(t)
	cmd := NewCmdCacheReset(f)
	cmd.SetArgs([]string{"--platform", "ios", "--unknown-flag"})

	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error for unknown flag")
	}
}

func TestCacheResetCmd_InvalidPlatform(t *testing.T) {
	f, _ := newFactory(t)
	cmd := NewCmdCacheReset(f)
	cmd.SetArgs([]string{"--platform", "windows"})

	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error for unsupported platform")
	}
}
