package open

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/space-code/linkctl/internal/models"
	"github.com/space-code/linkctl/pkg/cmdutil"
	"github.com/space-code/linkctl/pkg/iostreams"
)

const (
	iPhone = `{"udid":"AAA","name":"iPhone 17","state":"Booted","isAvailable":true}`
	iPad   = `{"udid":"BBB","name":"iPad Air","state":"Booted","isAvailable":true}`
	// Same name as iPhone, installed for another iOS version.
	iPhoneOldOS = `{"udid":"CCC","name":"iPhone 17","state":"Booted","isAvailable":true}`
)

// fakeXcrun lists the given devices and records openurl calls as "udid link".
type fakeXcrun struct {
	devices []string
	watches []string
	listErr error
	openErr error
	opened  []string
}

func (x *fakeXcrun) run(args ...string) ([]byte, error) {
	if args[1] == "openurl" {
		x.opened = append(x.opened, args[2]+" "+args[3])
		return nil, x.openErr
	}
	return []byte(fmt.Sprintf(
		`{"devices":{"com.apple.CoreSimulator.SimRuntime.iOS-27-2":[%s],"com.apple.CoreSimulator.SimRuntime.watchOS-27-0":[%s]}}`,
		strings.Join(x.devices, ","), strings.Join(x.watches, ","),
	)), x.listErr
}

func execute(x *fakeXcrun, args ...string) (*bytes.Buffer, error) {
	ios, _, stdout, _ := iostreams.Test()
	cmd := newCmdOpen(&cmdutil.Factory{IOStreams: ios}, x.run)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs(args)
	return stdout, cmd.Execute()
}

func TestOpen(t *testing.T) {
	tests := []struct {
		name       string
		devices    []string
		args       []string
		wantOpened string
		wantErr    string
	}{
		{name: "only device", devices: []string{iPhone}, args: []string{"myapp://profile"}, wantOpened: "AAA myapp://profile"},
		{name: "link is passed untouched", devices: []string{iPhone}, args: []string{"myapp:///Profile?A=b%20c"}, wantOpened: "AAA myapp:///Profile?A=b%20c"},
		{name: "host case is kept", devices: []string{iPhone}, args: []string{"myapp://Profile"}, wantOpened: "AAA myapp://Profile"},
		{name: "not a valid Go URL: port", devices: []string{iPhone}, args: []string{"myapp://room:lobby"}, wantOpened: "AAA myapp://room:lobby"},
		{name: "not a valid Go URL: escape", devices: []string{iPhone}, args: []string{"myapp://profile/100%"}, wantOpened: "AAA myapp://profile/100%"},
		{name: "scheme and digits", devices: []string{iPhone}, args: []string{"tel:5551234"}, wantOpened: "AAA tel:5551234"},
		{name: "invalid https link", devices: []string{iPhone}, args: []string{"https://example.com:x"}, wantErr: "invalid link"},
		{name: "missing scheme", devices: []string{iPhone}, args: []string{"example.com/a"}, wantOpened: "AAA https://example.com/a"},
		{name: "device by name", devices: []string{iPhone, iPad}, args: []string{"myapp://x", "--device", "ipad air"}, wantOpened: "BBB myapp://x"},
		{name: "device by udid", devices: []string{iPhone, iPhoneOldOS}, args: []string{"myapp://x", "-d", "ccc"}, wantOpened: "CCC myapp://x"},
		{name: "several devices", devices: []string{iPhone, iPad}, args: []string{"myapp://x"}, wantErr: "iPad Air (BBB)\n  iPhone 17 (AAA)"},
		{name: "ambiguous name", devices: []string{iPhone, iPhoneOldOS, iPad}, args: []string{"myapp://x", "-d", "iPhone 17"}, wantErr: "iPhone 17 (AAA)\n  iPhone 17 (CCC)"},
		{name: "unknown device", devices: []string{iPhone}, args: []string{"myapp://x", "-d", "Pixel"}, wantErr: `"Pixel" is not booted`},
		{name: "no devices", args: []string{"myapp://x"}, wantErr: "no booted iOS simulators"},
		{name: "empty link", devices: []string{iPhone}, args: []string{""}, wantErr: "invalid link"},
		{name: "malformed link", devices: []string{iPhone}, args: []string{"://x"}, wantErr: "invalid link"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			x := &fakeXcrun{devices: tt.devices}
			_, err := execute(x, tt.args...)

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error = %v, want it to contain %q", err, tt.wantErr)
				}
				if len(x.opened) != 0 {
					t.Errorf("nothing should be opened, got %v", x.opened)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := strings.Join(x.opened, "; "); got != tt.wantOpened {
				t.Errorf("opened %q, want %q", got, tt.wantOpened)
			}
		})
	}
}

func TestOpen_IgnoresWatchSimulators(t *testing.T) {
	watch := `{"udid":"WWW","name":"Apple Watch","state":"Booted","isAvailable":true}`

	x := &fakeXcrun{devices: []string{iPhone}, watches: []string{watch}}
	if _, err := execute(x, "myapp://x"); err != nil || len(x.opened) != 1 || x.opened[0] != "AAA myapp://x" {
		t.Errorf("opened %v, error: %v", x.opened, err)
	}

	x = &fakeXcrun{watches: []string{watch}}
	if _, err := execute(x, "myapp://x"); err == nil || !strings.Contains(err.Error(), "no booted iOS simulators") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestOpen_XcrunMissing(t *testing.T) {
	x := &fakeXcrun{listErr: &exec.Error{Name: "xcrun", Err: exec.ErrNotFound}}
	if _, err := execute(x, "myapp://x"); err == nil || !strings.Contains(err.Error(), "xcrun not found") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestOpen_JSON(t *testing.T) {
	tests := []struct {
		name    string
		openErr error
		want    models.SimulationResult
	}{
		{
			name: "success",
			want: models.SimulationResult{Platform: "iOS", DeviceID: "AAA", DeviceName: "iPhone 17", Success: true},
		},
		{
			name:    "no app for the scheme",
			openErr: errors.New("exit status 115: (LSApplicationWorkspaceErrorDomain error 115.)"),
			want: models.SimulationResult{
				Platform: "iOS", DeviceID: "AAA", DeviceName: "iPhone 17",
				Error: "no app installed on the simulator handles this link",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdout, err := execute(&fakeXcrun{devices: []string{iPhone}, openErr: tt.openErr}, "myapp://x", "--json")
			if (err != nil) != (tt.openErr != nil) {
				t.Errorf("unexpected error: %v", err)
			}

			var got models.SimulationResult
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("output is not valid JSON: %v\ngot: %s", err, stdout)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}
