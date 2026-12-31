package debug

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/space-code/linkctl/internal/models"
	"github.com/space-code/linkctl/internal/parser"
)

const fixture = "../../cmd/testdata/ios" // com.example.myapp, applinks:example.com, myapp://

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// serve answers requests to host with an AASA file listing appID, and others with 404.
func serve(host, appID string) roundTripper {
	return func(r *http.Request) (*http.Response, error) {
		res := &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Header: http.Header{}, Request: r}
		if r.URL.Host == host {
			res.StatusCode = http.StatusOK
			res.Header.Set("Content-Type", "application/json")
			res.Body = io.NopCloser(strings.NewReader(
				`{"applinks": {"details": [{"appIDs": ["` + appID + `"], "components": [{"/": "/*"}]}]}}`))
		}
		return res, nil
	}
}

func runDebug(t *testing.T, rawLink, project string, transport http.RoundTripper) *Report {
	t.Helper()
	link, err := parser.Parse(rawLink)
	if err != nil {
		t.Fatal(err)
	}
	report, err := Run(link, Options{Project: project, Configuration: "Release"}, transport)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func TestRun(t *testing.T) {
	const listed, other = "ABCDE12345.com.example.myapp", "ABCDE12345.com.example.other"

	tests := []struct {
		name, link, servedBy, appID string
		ok                          bool
		match                       models.Status
	}{
		{"everything matches", "https://example.com/a", "example.com", listed, true, models.StatusPass},
		{"another app on the server", "https://example.com/a", "example.com", other, false, models.StatusFail},
		{"no AASA", "https://example.com/a", "elsewhere.com", listed, false, models.StatusSkip},
		{"domain missing in the app", "https://other.com/a", "other.com", listed, false, models.StatusPass},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			report := runDebug(t, tt.link, fixture, serve(tt.servedBy, tt.appID))
			if report.OK != tt.ok {
				t.Errorf("ok = %v, want %v, server: %+v", report.OK, tt.ok, report.Server)
			}
			if len(report.Match) != 1 || report.Match[0].Status != tt.match {
				t.Errorf("match = %+v, want a single %s", report.Match, tt.match)
			}
		})
	}
}

func TestRun_CustomSchemeSkipsServer(t *testing.T) {
	report := runDebug(t, "myapp://profile", fixture, roundTripper(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request to %s", r.URL)
		return nil, http.ErrServerClosed
	}))
	if !report.OK || report.Server != nil || report.Match != nil {
		t.Errorf("unexpected report: %+v", report)
	}
}

func TestRun_WildcardDomainUsesBaseHost(t *testing.T) {
	project := t.TempDir()
	if err := os.CopyFS(project, os.DirFS(fixture)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(project, "MyApp.entitlements")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.ReplaceAll(string(data), "applinks:example.com", "applinks:*.example.com"))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	report := runDebug(t, "https://shop.example.com/a", project, serve("example.com", "ABCDE12345.com.example.myapp"))
	if !report.OK || report.Server.Domain != "example.com" {
		t.Errorf("ok = %v, server: %+v, app: %+v", report.OK, report.Server, report.App.Checks)
	}
}

func TestMatchApp(t *testing.T) {
	const bundle = "com.example.app"
	tests := []struct {
		name, bundleID, teamID string
		appIDs                 []string
		want                   models.Status
		text                   string
	}{
		{"same team", bundle, "ABCDE12345", []string{"ZZZZZ12345." + bundle, "ABCDE12345." + bundle}, models.StatusPass, "'ABCDE12345.com.example.app' is listed"},
		{"another prefix", bundle, "ABCDE12345", []string{"ZZZZZ12345." + bundle}, models.StatusWarning, "older App ID prefix"},
		{"unknown team", bundle, "", []string{"ZZZZZ12345." + bundle}, models.StatusPass, "team was not compared"},
		{"unresolved team", bundle, "$(TEAM)", []string{"ZZZZZ12345." + bundle}, models.StatusPass, "team was not compared"},
		{"not listed", bundle, "ABCDE12345", []string{"ABCDE12345.com.example.app.debug"}, models.StatusFail, "Add 'ABCDE12345.com.example.app'"},
		{"not listed, unknown team", bundle, "", []string{"A.b"}, models.StatusFail, "Add '<TeamID>.com.example.app'"},
		{"long list", bundle, "", []string{"A.1", "A.2", "A.3", "A.4", "A.5", "A.6", "A.7"}, models.StatusFail, "A.5 and 2 more"},
		{"unknown bundle ID", "", "ABCDE12345", []string{"ABCDE12345."}, models.StatusWarning, "bundle ID of the target is unknown"},
		{"unresolved bundle ID", "$(ID).app", "ABCDE12345", []string{"A.b"}, models.StatusWarning, "bundle ID of the target is unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := matchApp(models.XcodeTarget{BundleID: tt.bundleID, TeamID: tt.teamID}, tt.appIDs)
			if got.Status != tt.want || !strings.Contains(got.Message+" "+got.Detail, tt.text) {
				t.Errorf("got %+v, want %s with %q", got, tt.want, tt.text)
			}
		})
	}
}
