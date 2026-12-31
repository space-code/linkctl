package debug

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/space-code/linkctl/internal/appcheck"
	"github.com/space-code/linkctl/pkg/cmdutil"
	"github.com/space-code/linkctl/pkg/iostreams"
)

const (
	fixture = "../../../cmd/testdata/ios"
	aasa    = `{"applinks": {"details": [{"appIDs": ["ABCDE12345.com.example.myapp"], "components": [{"/": "/*"}]}]}}`
)

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func execute(t *testing.T, args ...string) (*bytes.Buffer, error) {
	t.Helper()
	ios, _, stdout, _ := iostreams.Test()
	cmd := newCmdDebug(&cmdutil.Factory{IOStreams: ios}, roundTripper(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(aasa)),
			Request:    r,
		}, nil
	}))
	cmd.SetArgs(args)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	return stdout, cmd.Execute()
}

func TestDebugCmd_JSON(t *testing.T) {
	stdout, err := execute(t, "https://example.com/a", "-p", fixture, "-c", "Release", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		App struct {
			Summary struct{ OK bool }
		}
		Servers []struct {
			Valid  bool
			AppIDs []string `json:"app_ids"`
		}
		Match []struct{ Status string }
		OK    bool
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	if !got.OK || !got.App.Summary.OK || len(got.Servers) != 1 || !got.Servers[0].Valid || len(got.Servers[0].AppIDs) != 1 ||
		len(got.Match) != 3 || got.Match[0].Status != "PASS" || got.Match[1].Status != "PASS" || got.Match[2].Status != "PASS" {
		t.Errorf("unexpected report: %s", stdout)
	}
}

func TestDebugCmd_Text(t *testing.T) {
	tests := map[string][]string{
		"https://example.com/a": {"APP CONFIG CHECK", "Validation report", "APP AND SERVER MATCH", "'/a' is allowed", "The link should open the app"},
		"myapp://profile":       {"APP CONFIG CHECK", "need no server configuration", "The link should open the app"},
	}
	for link, sections := range tests {
		t.Run(link, func(t *testing.T) {
			t.Parallel()
			stdout, err := execute(t, link, "-p", fixture)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range sections {
				if !strings.Contains(stdout.String(), s) {
					t.Errorf("output does not contain %q:\n%s", s, stdout)
				}
			}
		})
	}
}

func TestDebugCmd_Errors(t *testing.T) {
	if _, err := execute(t, ""); err == nil {
		t.Error("expected an error for an empty link")
	}

	android := t.TempDir()
	if err := os.WriteFile(filepath.Join(android, "AndroidManifest.xml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := execute(t, "https://example.com/a", "-p", android); !errors.Is(err, appcheck.ErrAndroidNotSupported) {
		t.Errorf("expected ErrAndroidNotSupported, got: %v", err)
	}
}

func TestDebugCmd_Project(t *testing.T) {
	stdout, err := execute(t, "-p", fixture, "-c", "Release")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"PROJECT CHECK", "MyApp", "example.com", "These links open the app: /*", "Links should open the app"} {
		if !strings.Contains(stdout.String(), s) {
			t.Errorf("output does not contain %q:\n%s", s, stdout)
		}
	}

	stdout, err = execute(t, "-p", fixture, "-c", "Release", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Targets []struct {
			Schemes []string `json:"url_schemes"`
			Domains []struct {
				Domain string
				Opens  []string
				OK     bool
			}
		}
		OK bool
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	if !got.OK || len(got.Targets) != 1 || len(got.Targets[0].Schemes) != 1 || len(got.Targets[0].Domains) != 1 ||
		!got.Targets[0].Domains[0].OK || got.Targets[0].Domains[0].Opens[0] != "/*" {
		t.Errorf("unexpected report: %s", stdout)
	}

	if _, err := execute(t, "https://example.com/a", "https://example.com/b", "-p", fixture); err == nil {
		t.Error("expected an error for two links")
	}
}
