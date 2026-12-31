package debug

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/space-code/linkctl/internal/models"
	"github.com/space-code/linkctl/internal/parser"
	"github.com/space-code/linkctl/internal/validator"
)

const fixture = "../../cmd/testdata/ios" // com.example.myapp, applinks:example.com, myapp://

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// serve answers requests with an AASA file listing the app ID of the requested host, and
// with 404 for other hosts.
func serve(appIDs map[string]string) roundTripper {
	return func(r *http.Request) (*http.Response, error) {
		res := &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Header: http.Header{}, Request: r}
		if appID, ok := appIDs[r.URL.Host]; ok {
			res.StatusCode = http.StatusOK
			res.Header.Set("Content-Type", "application/json")
			res.Body = io.NopCloser(strings.NewReader(
				`{"applinks": {"details": [{"appIDs": ["` + appID + `"], "components": [{"/": "/*"}]}]}}`))
		}
		return res, nil
	}
}

// mirrorCDN answers requests to Apple's CDN with the file that transport has for the host.
func mirrorCDN(transport http.RoundTripper) roundTripper {
	return func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == validator.CDNHost {
			r = r.Clone(r.Context())
			r.URL.Host = strings.TrimPrefix(r.URL.Path, "/a/v1/")
			r.URL.Path = "/.well-known/apple-app-site-association"
		}
		return transport.RoundTrip(r)
	}
}

// withoutCDN leaves out the results about Apple's CDN, which have their own tests.
func withoutCDN(results []models.ValidationResult) []models.ValidationResult {
	return slices.DeleteFunc(slices.Clone(results), func(r models.ValidationResult) bool {
		return strings.HasSuffix(r.Check, "Apple CDN")
	})
}

func runDebug(t *testing.T, rawLink, project string, transport http.RoundTripper) *Report {
	t.Helper()
	link, err := parser.Parse(rawLink)
	if err != nil {
		t.Fatal(err)
	}
	report, err := Run(link, Options{Project: project, Configuration: "Release"}, mirrorCDN(transport))
	if err != nil {
		t.Fatal(err)
	}
	return report
}

// statuses returns "<check>=<status>" for every result.
func statuses(results []models.ValidationResult) []string {
	var out []string
	for _, r := range withoutCDN(results) {
		out = append(out, r.Check+"="+string(r.Status))
	}
	return out
}

func TestRun(t *testing.T) {
	const listed, other = "ABCDE12345.com.example.myapp", "ABCDE12345.com.example.other"

	tests := []struct {
		name, link, servedBy, appID string
		ok                          bool
		match                       []string
	}{
		{"everything matches", "https://example.com/a", "example.com", listed, true, []string{"[MyApp] App ID=PASS", "[MyApp] Link Path=PASS"}},
		{"port is not used for AASA", "https://example.com:8443/a", "example.com", listed, true, []string{"[MyApp] App ID=PASS", "[MyApp] Link Path=PASS"}},
		{"AASA only on the port", "https://example.com:8443/a", "example.com:8443", listed, false, []string{"[MyApp] App ID=SKIP"}},
		{"another app on the server", "https://example.com/a", "example.com", other, false, []string{"[MyApp] App ID=FAIL"}},
		{"placeholder team on the server", "https://example.com/a", "example.com", "TEAMID.com.example.myapp", false, []string{"[MyApp] App ID=FAIL"}},
		{"no AASA", "https://example.com/a", "elsewhere.com", listed, false, []string{"[MyApp] App ID=SKIP"}},
		{"domain missing in the app", "https://other.com/a", "other.com", listed, false, []string{"[MyApp] App ID=PASS", "[MyApp] Link Path=PASS"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			report := runDebug(t, tt.link, fixture, serve(map[string]string{tt.servedBy: tt.appID}))
			if report.OK != tt.ok {
				t.Errorf("ok = %v, want %v, server: %+v", report.OK, tt.ok, report.Servers[0])
			}
			if got := statuses(report.Match); !slices.Equal(got, tt.match) {
				t.Errorf("match = %v, want %v", got, tt.match)
			}
		})
	}
}

func TestRun_CustomSchemeSkipsServer(t *testing.T) {
	report := runDebug(t, "myapp://profile", fixture, roundTripper(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request to %s", r.URL)
		return nil, http.ErrServerClosed
	}))
	if !report.OK || report.Servers != nil || report.Match != nil {
		t.Errorf("unexpected report: %+v", report)
	}
}

// Targets that cover a host differently load AASA from different hosts.
func TestCheckServers_PerTargetHost(t *testing.T) {
	link, err := parser.Parse("https://shop.example.com/a")
	if err != nil {
		t.Fatal(err)
	}
	target := func(name, bundleID, domain string) models.XcodeTarget {
		return models.XcodeTarget{Name: name, BundleID: bundleID, AssociatedDomains: []string{domain}}
	}
	targets := []models.XcodeTarget{
		target("Exact", "com.example.app", "applinks:shop.example.com"),
		target("Wildcard", "com.example.app.dev", "applinks:*.example.com"),
		target("Wildcard2", "com.example.app.dev", "applinks:*.example.com"),
	}

	tests := []struct {
		name, shop, base string
		want             []string
	}{
		{"each file lists its app", "ABCDE12345.com.example.app", "ABCDE12345.com.example.app.dev", []string{
			"[Exact] App ID=PASS", "[Exact] Link Path=PASS",
			"[Wildcard] AASA Host=INFO", "[Wildcard] App ID=PASS", "[Wildcard] Link Path=PASS",
			"[Wildcard2] AASA Host=INFO", "[Wildcard2] App ID=PASS", "[Wildcard2] Link Path=PASS",
		}},
		{"files are swapped", "ABCDE12345.com.example.app.dev", "ABCDE12345.com.example.app", []string{
			"[Exact] App ID=FAIL",
			"[Wildcard] AASA Host=INFO", "[Wildcard] App ID=FAIL",
			"[Wildcard2] AASA Host=INFO", "[Wildcard2] App ID=FAIL",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := &Report{App: &models.AppCheckReport{Link: link, CheckedTargets: targets}}
			if err := report.checkServers(mirrorCDN(serve(map[string]string{"shop.example.com": tt.shop, "example.com": tt.base}))); err != nil {
				t.Fatal(err)
			}
			if len(report.Servers) != 2 {
				t.Errorf("expected every host to be checked once, got %d results", len(report.Servers))
			}
			if got := statuses(report.Match); !slices.Equal(got, tt.want) {
				t.Errorf("match = %v, want %v", got, tt.want)
			}
		})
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
		{"placeholder team", bundle, "ABCDE12345", []string{"TEAMID." + bundle}, models.StatusFail, "Change it to 'ABCDE12345.com.example.app'"},
		{"empty prefix", bundle, "", []string{"." + bundle}, models.StatusFail, "not a valid app ID"},
		{"placeholder next to a valid ID", bundle, "", []string{"TEAMID." + bundle, "ABCDE12345." + bundle}, models.StatusPass, "'ABCDE12345.com.example.app' is listed"},
		{"placeholder team in the project", bundle, "TEAMID", []string{"ABCDE12345." + bundle}, models.StatusPass, "team was not compared"},
		{"no app IDs", bundle, "ABCDE12345", nil, models.StatusSkip, "no app IDs were read from AASA on example.com"},
		{"long list", bundle, "", []string{"A.1", "A.2", "A.3", "A.4", "A.5", "A.6", "A.7"}, models.StatusFail, "A.5 and 2 more"},
		{"unknown bundle ID", "", "ABCDE12345", []string{"ABCDE12345."}, models.StatusWarning, "bundle ID of the target is unknown"},
		{"unresolved bundle ID", "$(ID).app", "ABCDE12345", []string{"A.b"}, models.StatusWarning, "bundle ID of the target is unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _ := matchApp(models.XcodeTarget{BundleID: tt.bundleID, TeamID: tt.teamID}, "example.com", "applinks.details", tt.appIDs)
			if got.Status != tt.want || !strings.Contains(got.Message+" "+got.Detail, tt.text) {
				t.Errorf("got %+v, want %s with %q", got, tt.want, tt.text)
			}
		})
	}
}

func TestRun_LinkPath(t *testing.T) {
	const appID = "ABCDE12345.com.example.myapp"
	entry := func(id, rules string) string { return `{"appID": "` + id + `", ` + rules + `}` }

	tests := []struct {
		name, link, details string
		ok                  bool
		status              models.Status
		text                string
	}{
		{"allowed", "https://example.com/buy/1?a=b#c", entry(appID, `"components": [{"/": "/buy/*"}]`), true, models.StatusPass, `'/buy/1?a=b#c' is allowed by the rule {"/":"/buy/*"}`},
		{"not covered", "https://example.com/profile", entry(appID, `"components": [{"/": "/buy/*"}]`), false, models.StatusFail, `The rules for the app: {"/":"/buy/*"}`},
		{"excluded", "https://example.com/a", entry(appID, `"paths": ["NOT /a", "*"]`), false, models.StatusFail, "'/a' is excluded by the rule NOT /a"},
		{"no path", "https://example.com", entry(appID, `"paths": ["/"]`), true, models.StatusPass, "'/' is allowed"},
		{"no path but a query", "https://example.com?a=b", entry(appID, `"paths": ["/"]`), true, models.StatusPass, "'/?a=b' is allowed"},
		{"empty rules", "https://example.com/a", entry(appID, `"paths": []`), false, models.StatusFail, "no valid rules"},
		{"directory itself", "https://example.com/buy", entry(appID, `"paths": ["/buy/*"]`), true, models.StatusPass, "'/buy' is allowed"},
		{"no rules", "https://example.com/a", `{"appID": "` + appID + `"}`, true, models.StatusWarning, "has no 'components' or 'paths'"},
		{"another prefix allows", "https://example.com/a", entry("ZZZZZ12345.com.example.myapp", `"paths": ["/b"]`) + "," + entry(appID, `"paths": ["/a"]`), true, models.StatusPass, "'/a' is allowed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			report := runDebug(t, tt.link, fixture, roundTripper(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"applinks": {"details": [` + tt.details + `]}}`)),
					Request:    r,
				}, nil
			}))
			match := withoutCDN(report.Match)
			got := match[len(match)-1]
			if report.OK != tt.ok || got.Check != "[MyApp] Link Path" || got.Status != tt.status || !strings.Contains(got.Message+" "+got.Detail, tt.text) {
				t.Errorf("ok = %v, got %+v, want ok = %v, %s with %q", report.OK, got, tt.ok, tt.status, tt.text)
			}
		})
	}
}

// An exact domain has priority over a wildcard one, whose rules are used only when the
// exact one has no matching rule.
func TestCheckServers_FallsBackToWildcard(t *testing.T) {
	const listed, other = `"appID": "ABCDE12345.com.example.app"`, `"appID": "ABCDE12345.com.example.other"`
	target := models.XcodeTarget{
		Name: "MyApp", BundleID: "com.example.app",
		AssociatedDomains: []string{"applinks:*.example.com", "applinks:shop.example.com"},
	}

	tests := []struct {
		name, shop, base string // entries of the AASA files, "" for 404
		ok               bool
		want             []string
	}{
		{"exact allows", listed + `, "paths": ["/a"]`, "", true, []string{"App ID=PASS", "Link Path=PASS"}},
		{"exact excludes", listed + `, "paths": ["NOT /a"]`, listed + `, "paths": ["*"]`, false, []string{"App ID=PASS", "Link Path=FAIL"}},
		{"base allows", listed + `, "paths": ["/b"]`, listed + `, "paths": ["*"]`, true, []string{"App ID=PASS", "Link Path=WARN", "AASA Host=INFO", "App ID=PASS", "Link Path=PASS"}},
		{"base excludes", listed + `, "paths": ["/b"]`, listed + `, "paths": ["NOT /a"]`, false, []string{"App ID=PASS", "Link Path=WARN", "AASA Host=INFO", "App ID=PASS", "Link Path=FAIL"}},
		{"app only in base", other + `, "paths": ["*"]`, listed + `, "paths": ["*"]`, true, []string{"App ID=WARN", "AASA Host=INFO", "App ID=PASS", "Link Path=PASS"}},
		{"only base has a file", "", listed + `, "paths": ["*"]`, true, []string{"App ID=WARN", "AASA Host=INFO", "App ID=PASS", "Link Path=PASS"}},
		{"nothing matches", listed + `, "paths": ["/b"]`, listed + `, "paths": ["/c"]`, false, []string{"App ID=PASS", "Link Path=FAIL", "AASA Host=INFO", "App ID=PASS", "Link Path=FAIL"}},
		{"no files", "", "", false, []string{"App ID=SKIP", "AASA Host=INFO", "App ID=SKIP"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			link, err := parser.Parse("https://shop.example.com/a")
			if err != nil {
				t.Fatal(err)
			}
			entries := map[string]string{"shop.example.com": tt.shop, "example.com": tt.base}
			transport := roundTripper(func(r *http.Request) (*http.Response, error) {
				res := &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Header: http.Header{}, Request: r}
				if e := entries[r.URL.Host]; e != "" {
					res.StatusCode = http.StatusOK
					res.Header.Set("Content-Type", "application/json")
					res.Body = io.NopCloser(strings.NewReader(`{"applinks": {"details": [{` + e + `}]}}`))
				}
				return res, nil
			})

			report := &Report{App: &models.AppCheckReport{Link: link, CheckedTargets: []models.XcodeTarget{target}}, OK: true}
			if err := report.checkServers(mirrorCDN(transport)); err != nil {
				t.Fatal(err)
			}
			want := make([]string, len(tt.want))
			for i, w := range tt.want {
				want[i] = "[MyApp] " + w
			}
			if got := statuses(report.Match); report.OK != tt.ok || !slices.Equal(got, want) {
				t.Errorf("ok = %v, match = %v, want ok = %v, %v", report.OK, got, tt.ok, want)
			}
		})
	}
}

func TestRun_AppleCDN(t *testing.T) {
	file := func(rules string) string {
		return `{"applinks": {"details": [{"appID": "ABCDE12345.com.example.myapp", ` + rules + `}]}}`
	}
	allows, blocks := file(`"paths": ["*"]`), file(`"paths": ["NOT *"]`)
	otherApp := `{"applinks": {"details": [{"appID": "ABCDE12345.com.example.other", "paths": ["*"]}]}}`

	tests := []struct {
		name, server, cdn string // AASA files, "" for 404
		cdnStatus         int
		ok                bool
		want              models.Status // "" for no result about the CDN
		text              string
	}{
		{"same file", allows, allows, 200, true, models.StatusPass, "the same result"},
		{"another file, same result", allows, file(`"paths": ["/a"]`), 200, true, models.StatusPass, "the same result"},
		{"old rules", allows, blocks, 200, true, models.StatusWarning, "does not open the app yet '/a' is excluded by the rule NOT *"},
		{"old file without the app", allows, otherApp, 200, true, models.StatusWarning, "'com.example.myapp' is not listed in AASA on Apple CDN"},
		{"no copy", allows, "", 404, true, models.StatusWarning, "no usable copy for example.com: AASA HTTP status 404 (expected 200): SWCERR00101"},
		{"broken copy", allows, "<html>", 200, true, models.StatusWarning, "AASA is not valid JSON"},
		{"old file with another team", allows, strings.ReplaceAll(allows, "ABCDE12345", "ZZZZZ12345"), 200, true, models.StatusWarning, "still lists 'ZZZZZ12345.com.example.myapp'"},
		{"CDN is down", allows, "", 503, true, models.StatusSkip, "HTTP status 503"},
		{"no response", allows, "", 0, true, models.StatusSkip, "Failed to fetch AASA"},
		{"old copy still works", blocks, allows, 200, false, models.StatusWarning, "still opens the app"},
		{"broken in both", blocks, blocks, 200, false, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			link, err := parser.Parse("https://example.com/a")
			if err != nil {
				t.Fatal(err)
			}
			report, err := Run(link, Options{Project: fixture, Configuration: "Release"}, roundTripper(func(r *http.Request) (*http.Response, error) {
				status, body := http.StatusOK, tt.server
				header := http.Header{"Content-Type": {"application/json"}}
				if r.URL.Host == validator.CDNHost {
					if r.URL.Path != "/a/v1/example.com" {
						t.Errorf("unexpected CDN path: %s", r.URL.Path)
					}
					if status, body = tt.cdnStatus, tt.cdn; status == 0 {
						return nil, http.ErrHandlerTimeout
					}
					if status == http.StatusNotFound {
						header.Set("Apple-Failure-Reason", "SWCERR00101 Bad HTTP Response: 404 Not Found")
					}
				}
				return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			}))
			if err != nil {
				t.Fatal(err)
			}

			var got models.ValidationResult
			if last := report.Match[len(report.Match)-1]; last.Check == "[MyApp] Apple CDN" {
				got = last
			}
			if report.OK != tt.ok || got.Status != tt.want || !strings.Contains(got.Message+" "+got.Detail, tt.text) {
				t.Errorf("ok = %v, got %+v, want ok = %v, %q with %q", report.OK, got, tt.ok, tt.want, tt.text)
			}
		})
	}
}

// Apple's CDN follows redirects, but the CDN is not used for domains with a mode.
func TestCheckServers_Redirect(t *testing.T) {
	const path = "/.well-known/apple-app-site-association"
	link, err := parser.Parse("https://example.com/a")
	if err != nil {
		t.Fatal(err)
	}
	files := serve(map[string]string{"www.example.com": "ABCDE12345.com.example.app"})
	transport := mirrorCDN(roundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "example.com" {
			return &http.Response{
				StatusCode: http.StatusMovedPermanently,
				Header:     http.Header{"Location": {"https://www.example.com" + path}},
				Body:       http.NoBody,
				Request:    r,
			}, nil
		}
		return files(r)
	}))

	for domain, want := range map[string]struct {
		ok   bool
		last string
	}{
		"applinks:example.com":                {true, "[MyApp] Apple CDN=PASS"},
		"applinks:example.com?mode=developer": {false, "[MyApp] AASA Redirect=FAIL"},
	} {
		target := models.XcodeTarget{Name: "MyApp", BundleID: "com.example.app", AssociatedDomains: []string{domain}}
		report := &Report{App: &models.AppCheckReport{Link: link, CheckedTargets: []models.XcodeTarget{target}}, OK: true}
		if err := report.checkServers(transport); err != nil {
			t.Fatal(err)
		}
		last := report.Match[len(report.Match)-1]
		if got := last.Check + "=" + string(last.Status); report.OK != want.ok || got != want.last {
			t.Errorf("%s: ok = %v, last result %s, want ok = %v, %s", domain, report.OK, got, want.ok, want.last)
		}
	}
}
