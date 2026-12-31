package debug

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/space-code/linkctl/internal/models"
	"github.com/space-code/linkctl/internal/validator"
)

const (
	listsApp = `"appID": "ABCDE12345.com.example.app", `
	listsDev = `"appID": "ABCDE12345.com.example.app.dev", `
)

// site serves AASA files with one entry each. Keys are hosts, and "cdn:<host>" for a copy
// on Apple's CDN that differs from the file of the host. Other files are missing.
func site(entries map[string]string) roundTripper {
	return func(r *http.Request) (*http.Response, error) {
		entry := entries[r.URL.Host]
		if r.URL.Host == validator.CDNHost {
			host := strings.TrimPrefix(r.URL.Path, "/a/v1/")
			var ok bool
			if entry, ok = entries["cdn:"+host]; !ok {
				entry = entries[host]
			}
		}
		res := &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Header: http.Header{}, Request: r}
		if entry != "" {
			res.StatusCode = http.StatusOK
			res.Header.Set("Content-Type", "application/json")
			body := `{"applinks": {"details": [{` + entry + `}]}}`
			if strings.HasPrefix(entry, "{") { // a whole file
				body = entry
			}
			res.Body = io.NopCloser(strings.NewReader(body))
		}
		return res, nil
	}
}

func projectTarget(name, bundleID string, domains, schemes []string) models.XcodeTarget {
	target := models.XcodeTarget{Name: name, BundleID: bundleID, TeamID: "ABCDE12345", AssociatedDomains: domains}
	if len(schemes) > 0 {
		target.URLSchemes = []models.URLScheme{{Schemes: schemes}}
	}
	return target
}

func checkStatuses(checks []models.ValidationResult) string {
	out := make([]string, len(checks))
	for i, c := range checks {
		out[i] = c.Check + "=" + string(c.Status)
	}
	return strings.Join(out, " ")
}

func TestCheckProject_Domain(t *testing.T) {
	tests := []struct {
		name    string
		domain  string
		entries map[string]string
		ok      bool
		want    string
		text    string
	}{
		{"works", "example.com", map[string]string{"example.com": listsApp + `"paths": ["NOT /a", "/b/*"]`}, true, "App ID=PASS Rules=PASS Apple CDN=PASS", "These links open the app: /b/* Excluded: /a"},
		{"wildcard uses the base domain", "*.example.com", map[string]string{"example.com": listsApp + `"paths": ["*"]`}, true, "App ID=PASS Rules=PASS Apple CDN=PASS", "same rules"},
		{"no file", "example.com", nil, false, "AASA=FAIL", "404"},
		{"another app", "example.com", map[string]string{"example.com": listsDev + `"paths": ["*"]`}, false, "App ID=FAIL", "is not listed"},
		{"everything is excluded", "example.com", map[string]string{"example.com": listsApp + `"paths": ["NOT *", "/a"]`}, false, "App ID=PASS Rules=FAIL", "No rule lets a link open the app"},
		{"no rules", "example.com", map[string]string{"example.com": `"appID": "ABCDE12345.com.example.app"`}, true, "AASA=WARN App ID=PASS Rules=WARN Apple CDN=PASS", "no 'components' or 'paths'"},
		{"no copy", "example.com", map[string]string{"example.com": listsApp + `"paths": ["*"]`, "cdn:example.com": ""}, true, "App ID=PASS Rules=PASS Apple CDN=WARN", "no usable copy: AASA HTTP status 404"},
		{"old copy without the app", "example.com", map[string]string{"example.com": listsApp + `"paths": ["*"]`, "cdn:example.com": listsDev + `"paths": ["*"]`}, true, "App ID=PASS Rules=PASS Apple CDN=WARN", "'com.example.app' is not listed in AASA on Apple CDN"},
		{"old copy excludes everything", "example.com", map[string]string{"example.com": listsApp + `"paths": ["*"]`, "cdn:example.com": listsApp + `"paths": []`}, true, "App ID=PASS Rules=PASS Apple CDN=WARN", "No rule there"},
		{"old copy with other rules", "example.com", map[string]string{"example.com": listsApp + `"paths": ["/new"]`, "cdn:example.com": listsApp + `"paths": ["/old"]`}, true, "App ID=PASS Rules=PASS Apple CDN=WARN", "open the app there: /old"},
		{"everything is excluded with a slash", "example.com", map[string]string{"example.com": listsApp + `"paths": ["NOT /*", "/a"]`}, false, "App ID=PASS Rules=FAIL", "No rule lets a link open the app"},
		{"old copy with another order", "example.com", map[string]string{"example.com": listsApp + `"paths": ["NOT /a/*", "/*"]`, "cdn:example.com": listsApp + `"paths": ["/*", "NOT /a/*"]`}, true, "App ID=PASS Rules=PASS Apple CDN=WARN", "which still has other rules"},
		{"old copy with other options", "example.com", map[string]string{"example.com": listsApp + `"components": [{"/": "/a", "caseSensitive": false}]`, "cdn:example.com": listsApp + `"components": [{"/": "/a"}]`}, true, "App ID=PASS Rules=PASS Apple CDN=WARN", "The order or the options of the rules differ"},
		{"old copy with another team", "example.com", map[string]string{"example.com": listsApp + `"paths": ["*"]`, "cdn:example.com": `"appID": "ZZZZZ12345.com.example.app", "paths": ["*"]`}, true, "App ID=PASS Rules=PASS Apple CDN=WARN", "still lists 'ZZZZZ12345.com.example.app'"},
		{"only the copy works", "example.com", map[string]string{"cdn:example.com": listsApp + `"paths": ["*"]`}, false, "AASA=FAIL Apple CDN=WARN", "still open the app"},
		{"CDN is not used", "example.com?mode=developer", map[string]string{"example.com": listsApp + `"paths": ["*"]`, "cdn:example.com": ""}, true, "App ID=PASS Rules=PASS", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			report := checkProject([]models.XcodeTarget{
				projectTarget("MyApp", "com.example.app", []string{"applinks:" + tt.domain}, nil),
			}, site(tt.entries))

			domain := report.Targets[0].Domains[0]
			var text strings.Builder
			for _, c := range domain.Checks {
				text.WriteString(c.Message + " " + c.Detail + " ")
			}
			if report.OK != tt.ok || domain.OK != tt.ok || checkStatuses(domain.Checks) != tt.want || !strings.Contains(text.String(), tt.text) {
				t.Errorf("ok = %v, %+v, want ok = %v, %s with %q", report.OK, domain, tt.ok, tt.want, tt.text)
			}
		})
	}
}

func TestCheckProject_Targets(t *testing.T) {
	var mu sync.Mutex
	requests := map[string]int{}
	files := site(map[string]string{
		"example.com": listsApp + `"paths": ["*"]}, {` + listsDev + `"paths": ["*"]`,
	})
	transport := roundTripper(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		requests[r.URL.String()]++
		mu.Unlock()
		return files(r)
	})

	report := checkProject([]models.XcodeTarget{
		projectTarget("App", "com.example.app", []string{"applinks:example.com"}, []string{"myapp", "app-only"}),
		projectTarget("Dev", "com.example.app.dev", []string{"applinks:example.com"}, []string{"MyApp"}),
		projectTarget("Tool", "com.example.tool", nil, nil),
	}, transport)

	if !report.OK {
		t.Errorf("unexpected failure: %+v", report)
	}
	for url, n := range requests {
		if n != 1 {
			t.Errorf("%s was requested %d times", url, n)
		}
	}
	var got []string
	for _, target := range report.Targets {
		got = append(got, checkStatuses(target.Checks))
	}
	want := []string{"URL Schemes=PASS Scheme Conflict=WARN", "URL Schemes=PASS Scheme Conflict=WARN", "Deep Links=INFO"}
	if !slices.Equal(got, want) {
		t.Errorf("checks = %q, want %q", got, want)
	}
}

// A project where nothing can be checked fails and says why.
func TestCheckProject_NothingToCheck(t *testing.T) {
	tests := []struct {
		domains    []string
		want, text string
	}{
		{nil, "Deep Links=FAIL", "registers no domains"},
		{[]string{"appclips:example.com"}, "Deep Links=FAIL", "was checked: appclips:example.com"},
		{[]string{"applinks:$(DOMAIN)"}, "Associated Domains=WARN Deep Links=FAIL", "was checked: applinks:$(DOMAIN)"},
		{[]string{"applinks:example.com/"}, "Associated Domains=FAIL", "is not a valid domain"},
	}
	for _, tt := range tests {
		report := checkProject([]models.XcodeTarget{projectTarget("App", "com.example.app", tt.domains, nil)}, site(nil))
		checks := report.Targets[0].Checks
		if report.OK || checkStatuses(checks) != tt.want || !strings.Contains(checks[len(checks)-1].Message, tt.text) {
			t.Errorf("%v: ok = %v, checks %+v, want %s with %q", tt.domains, report.OK, checks, tt.want, tt.text)
		}
	}
}

func TestCheckProject_UnknownBundleID(t *testing.T) {
	report := checkProject([]models.XcodeTarget{
		projectTarget("App", "$(BUNDLE)", []string{"applinks:example.com", "webcredentials:example.com"}, nil),
	}, site(map[string]string{"example.com": `{"applinks": {"details": [{` + listsApp + `"paths": ["*"]}]}, "webcredentials": {"apps": ["ABCDE12345.com.example.app"]}}`}))
	target := report.Targets[0]
	for _, d := range slices.Concat(target.Domains, target.WebCredentials) {
		if got := checkStatuses(d.Checks); got != "App ID=WARN" {
			t.Errorf("checks = %s, want only the warning about the bundle ID", got)
		}
	}
}

// iOS uses the rules of a wildcard when the file of an exact domain has none.
func TestCheckProject_WildcardCoversExactDomain(t *testing.T) {
	domains := []string{"applinks:shop.example.com", "applinks:*.example.com"}
	for name, tt := range map[string]struct {
		exact, base string
		ok          bool
		want        string
	}{
		"working wildcard":        {"", listsApp + `"paths": ["*"]`, true, "AASA=WARN"},
		"broken wildcard":         {"", listsDev + `"paths": ["*"]`, false, "AASA=FAIL"},
		"some links are excluded": {listsApp + `"paths": ["NOT /a"]`, listsApp + `"paths": ["*"]`, true, "App ID=PASS Rules=WARN"},
		"all links are excluded":  {listsApp + `"paths": ["NOT *"]`, listsApp + `"paths": ["*"]`, false, "App ID=PASS Rules=FAIL"},
	} {
		report := checkProject([]models.XcodeTarget{projectTarget("App", "com.example.app", domains, nil)}, site(map[string]string{"example.com": tt.base, "shop.example.com": tt.exact}))
		if got := checkStatuses(report.Targets[0].Domains[0].Checks); report.OK != tt.ok || got != tt.want {
			t.Errorf("%s: ok = %v, checks %s, want ok = %v, %s", name, report.OK, got, tt.ok, tt.want)
		}
	}
}

func TestRunProject(t *testing.T) {
	report, err := RunProject(Options{Project: fixture, Configuration: "Release"},
		site(map[string]string{"example.com": `"appID": "ABCDE12345.com.example.myapp", "paths": ["*"]`}))
	if err != nil {
		t.Fatal(err)
	}
	if !report.OK || len(report.Targets) != 1 || len(report.Targets[0].Domains) != 1 || !strings.HasSuffix(report.Project, "project.pbxproj") {
		t.Errorf("unexpected report: %+v", report)
	}
	if _, err := RunProject(Options{Project: t.TempDir()}, nil); err == nil {
		t.Error("expected an error for a directory without a project")
	}
}

func TestCheckProject_WebCredentials(t *testing.T) {
	const (
		lists  = `{"webcredentials": {"apps": ["ABCDE12345.com.example.app"]}}`
		others = `{"webcredentials": {"apps": ["ABCDE12345.com.example.other"]}}`
		none   = `{"applinks": {"details": [{"appID": "ABCDE12345.com.example.app", "paths": ["*"]}]}}`
	)
	tests := []struct {
		name    string
		domain  string
		entries map[string]string
		ok      bool
		want    string
		text    string
	}{
		{"works without applinks", "example.com", map[string]string{"example.com": lists}, true, "App ID=PASS Apple CDN=PASS", "lists the app too"},
		{"wildcard uses the base domain", "*.example.com", map[string]string{"example.com": lists}, true, "App ID=PASS Apple CDN=PASS", ""},
		{"no file", "example.com", nil, false, "AASA=FAIL", "404"},
		{"another app", "example.com", map[string]string{"example.com": others}, false, "App ID=FAIL", "to 'webcredentials.apps'"},
		{"no section", "example.com", map[string]string{"example.com": none}, false, "App ID=FAIL", "lists no apps in 'webcredentials.apps' Add 'ABCDE12345.com.example.app' to it"},
		{"malformed section", "example.com", map[string]string{"example.com": `{"webcredentials": ["ABCDE12345.com.example.app"]}`}, false, "App ID=FAIL", "lists no apps"},
		{"no copy", "example.com", map[string]string{"example.com": lists, "cdn:example.com": ""}, true, "App ID=PASS Apple CDN=WARN", "no usable copy: AASA HTTP status 404"},
		{"old copy", "example.com", map[string]string{"example.com": lists, "cdn:example.com": others}, true, "App ID=PASS Apple CDN=WARN", "does not list the app yet"},
		{"old copy with another team", "example.com", map[string]string{"example.com": lists, "cdn:example.com": `{"webcredentials": {"apps": ["ZZZZZ12345.com.example.app"]}}`}, true, "App ID=PASS Apple CDN=WARN", "still lists 'ZZZZZ12345.com.example.app'"},
		{"only the copy works", "example.com", map[string]string{"example.com": others, "cdn:example.com": lists}, false, "App ID=FAIL Apple CDN=WARN", "still lists the app"},
		{"CDN is not used", "example.com?mode=developer", map[string]string{"example.com": lists, "cdn:example.com": ""}, true, "App ID=PASS", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			report := checkProject([]models.XcodeTarget{
				projectTarget("MyApp", "com.example.app", []string{"webcredentials:" + tt.domain}, nil),
			}, site(tt.entries))

			target := report.Targets[0]
			if len(target.Domains) != 0 || len(target.WebCredentials) != 1 {
				t.Fatalf("unexpected domains: %+v", target)
			}
			domain := target.WebCredentials[0]
			var text strings.Builder
			for _, c := range domain.Checks {
				text.WriteString(c.Message + " " + c.Detail + " ")
			}
			if report.OK != tt.ok || domain.OK != tt.ok || checkStatuses(domain.Checks) != tt.want || !strings.Contains(text.String(), tt.text) {
				t.Errorf("ok = %v, %+v, want ok = %v, %s with %q", report.OK, domain, tt.ok, tt.want, tt.text)
			}
		})
	}
}

// The wildcard may not apply to credentials, see checkProject.
func TestCheckProject_WildcardDoesNotExcuseCredentials(t *testing.T) {
	report := checkProject([]models.XcodeTarget{
		projectTarget("App", "com.example.app", []string{"webcredentials:shop.example.com", "webcredentials:*.example.com"}, nil),
	}, site(map[string]string{"example.com": `{"webcredentials": {"apps": ["ABCDE12345.com.example.app"]}}`}))
	if got := report.Targets[0].WebCredentials; report.OK || got[0].OK || !got[1].OK {
		t.Errorf("ok = %v, domains %+v", report.OK, got)
	}
}
