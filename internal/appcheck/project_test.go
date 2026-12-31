package appcheck

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/space-code/linkctl/internal/models"
	"github.com/space-code/linkctl/internal/pbxproj"
)

func TestDomains(t *testing.T) {
	got, credentials, problems := Domains(app("MyApp", []string{
		"applinks:example.com", "applinks:*.example.com?mode=developer", "applinks:example.com",
		"applinks:*.other.com", "applinks:dev.example.com?mode=developer",
		"webcredentials:example.com", "webcredentials:*.example.com?mode=developer", "appclips:example.com", "activitycontinuation:example.com", "authsrv:example.com",
	}, nil))
	want := []LinkDomain{
		{Host: "example.com", Entries: []string{"example.com", "*.example.com"}, UsesCDN: true},
		{Host: "other.com", Entries: []string{"*.other.com"}, UsesCDN: true},
		{Host: "dev.example.com", Entries: []string{"dev.example.com"}},
	}
	if len(problems) != 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, problems %+v, want %+v", got, problems, want)
	}
	want = []LinkDomain{{Host: "example.com", Entries: []string{"example.com", "*.example.com"}, UsesCDN: true}}
	if !reflect.DeepEqual(credentials, want) {
		t.Errorf("credentials = %+v, want %+v", credentials, want)
	}
	if !got[0].Covers("a.example.com") || got[0].Covers("example.com") || got[2].Covers("a.dev.example.com") {
		t.Error("only a wildcard covers subdomains")
	}
}

func TestDomains_Problems(t *testing.T) {
	tests := map[string]struct {
		status models.Status
		text   string
	}{
		"applink:example.com":             {models.StatusFail, "known service"},
		"example.com":                     {models.StatusFail, "known service"},
		"https://example.com":             {models.StatusFail, "known service"},
		"applinks:example.com:8443":       {models.StatusFail, "Change to 'applinks:example.com'"},
		"webcredentials:example.com:8443": {models.StatusFail, "Change to 'webcredentials:example.com'"},
		"webcredentials:example.com/":     {models.StatusFail, "Use 'webcredentials:example.com'"},
		"applinks:https://example.com":    {models.StatusFail, "not a valid domain"},
		"applinks:example.com/":           {models.StatusFail, "not a valid domain"},
		"applinks:":                       {models.StatusFail, "not a valid domain"},
		"applinks:$(DOMAIN)":              {models.StatusWarning, "was not checked"},
	}
	for entry, want := range tests {
		domains, credentials, problems := Domains(app("MyApp", []string{entry}, nil))
		if len(domains)+len(credentials) != 0 || len(problems) != 1 || problems[0].Status != want.status ||
			!strings.Contains(problems[0].Message+" "+problems[0].Detail, want.text) {
			t.Errorf("%s: domains %+v, problems %+v, want %s with %q", entry, domains, problems, want.status, want.text)
		}
	}

	target := app("MyApp", nil, nil)
	target.EntitlementsError = "no such file"
	if _, _, problems := Domains(target); len(problems) != 1 || problems[0].Status != models.StatusFail {
		t.Errorf("unreadable entitlements: %+v", problems)
	}
}

func TestSchemes(t *testing.T) {
	schemes, problems := Schemes(app("MyApp", nil, []string{"myapp", "$(SCHEME)"}))
	if len(schemes) != 2 || len(problems) != 1 || problems[0].Status != models.StatusWarning {
		t.Errorf("schemes %v, problems %+v", schemes, problems)
	}

	target := app("MyApp", nil, nil)
	target.InfoPlistError = "no such file"
	if _, problems := Schemes(target); len(problems) != 1 || problems[0].Status != models.StatusFail {
		t.Errorf("unreadable Info.plist: %+v", problems)
	}
}

func TestProjectTargets(t *testing.T) {
	const fixture = "../../cmd/testdata/ios"
	path, targets, err := ProjectTargets(fixture, "", pbxproj.Options{Configuration: "Release"})
	if err != nil || len(targets) != 1 || targets[0].Name != "MyApp" || !strings.HasSuffix(path, "project.pbxproj") {
		t.Errorf("path %q, targets %+v, error %v", path, targets, err)
	}
	if _, _, err := ProjectTargets(fixture, "Other", pbxproj.Options{Configuration: "Release"}); err == nil || !strings.Contains(err.Error(), "Available targets: MyApp") {
		t.Errorf("unknown target: %v", err)
	}

	android := t.TempDir()
	if err := os.WriteFile(filepath.Join(android, "AndroidManifest.xml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ProjectTargets(android, "", pbxproj.Options{}); !errors.Is(err, ErrAndroidNotSupported) {
		t.Errorf("Android project: %v", err)
	}
}
