package validator_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/space-code/linkctl/internal/validator"
)

func TestValidateDeepLink_CustomScheme(t *testing.T) {
	res, err := validator.ValidateDeepLink("myapp:///profile/123", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.HasErrors() {
		t.Errorf("expected custom scheme to be valid without errors")
	}
}

func TestValidateDeepLink_InvalidURL(t *testing.T) {
	_, err := validator.ValidateDeepLink("::not-a-url", nil)
	if err == nil {
		t.Fatal("expected error for invalid URL")
	}
}

const validAASA = `{"applinks": {"details": [{"appIDs": ["ABCDE12345.com.example.app"], "components": [{"/": "/*"}]}]}}`

func newAASAServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/apple-app-site-association" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, body)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestValidateDeepLink_AASA(t *testing.T) {
	tests := []struct {
		name, body string
		valid      bool
	}{
		{"valid", validAASA, true},
		{"empty object", `{}`, false},
		{"no applinks", `{"webcredentials": {"apps": ["ABCDE12345.com.example.app"]}}`, false},
		{"empty details", `{"applinks": {"details": []}}`, false},
		{"not JSON", `<html>`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newAASAServer(t, tt.body)
			res, err := validator.ValidateDeepLink(server.URL+"/test", server.Client().Transport)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if res.Valid != tt.valid {
				t.Errorf("valid = %v, want %v, issues: %+v", res.Valid, tt.valid, res.Issues)
			}
		})
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestValidateDeepLink_FetchesOverHTTPS(t *testing.T) {
	tests := map[string]string{
		"http://example.com/x":       "https://example.com/.well-known/apple-app-site-association",
		"http://example.com:80/x":    "https://example.com/.well-known/apple-app-site-association",
		"https://example.com:8443/x": "https://example.com:8443/.well-known/apple-app-site-association",
	}
	for link, want := range tests {
		var got string
		_, err := validator.ValidateDeepLink(link, roundTripper(func(r *http.Request) (*http.Response, error) {
			got = r.URL.String()
			return nil, errors.New("offline")
		}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != want {
			t.Errorf("%s: fetched %s, want %s", link, got, want)
		}
	}
}

func TestValidateDeepLink_UntrustedCertificate(t *testing.T) {
	server := newAASAServer(t, validAASA)

	res, err := validator.ValidateDeepLink(server.URL+"/test", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.Valid || !res.HasErrors() {
		t.Fatalf("expected an untrusted certificate to fail validation, got: %+v", res)
	}
	if !strings.Contains(res.Issues[0].Message, "SSL certificate is not valid") {
		t.Errorf("expected a certificate error, got: %s", res.Issues[0].Message)
	}
}

func TestValidateDeepLink_AddsMissingScheme(t *testing.T) {
	// Port 1 refuses connections, so no request leaves the machine.
	res, err := validator.ValidateDeepLink("127.0.0.1:1/profile", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := "https://127.0.0.1:1/profile"; res.URL != want {
		t.Errorf("URL = %q, want %q", res.URL, want)
	}
}

func TestValidateDeepLink_OldLocation(t *testing.T) {
	const wellKnown, old = "/.well-known/apple-app-site-association", "/apple-app-site-association"
	type file struct {
		status int
		body   string
	}
	tests := []struct {
		name           string
		wellKnown, old file
		valid          bool
		path           string // of the reported file
		issue          string // "" for none
	}{
		{"only the main one", file{200, validAASA}, file{404, ""}, true, wellKnown, ""},
		{"only the old one", file{404, ""}, file{200, validAASA}, true, old, "only at the old location"},
		{"the main one redirects", file{301, ""}, file{200, validAASA}, true, old, "status 301"},
		{"none", file{404, ""}, file{404, ""}, false, wellKnown, "HTTP status 404"},
		{"a page for any path", file{404, ""}, file{200, "<html>"}, false, wellKnown, "HTTP status 404"},
		{"a broken main one", file{200, "<html>"}, file{200, validAASA}, false, wellKnown, "not valid JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := validator.ValidateDeepLink("https://example.com/a", roundTripper(func(r *http.Request) (*http.Response, error) {
				f := map[string]file{wellKnown: tt.wellKnown, old: tt.old}[r.URL.Path]
				return &http.Response{
					StatusCode: f.status,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(f.body)),
					Request:    r,
				}, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			issues := fmt.Sprint(res.Issues)
			if res.Valid != tt.valid || res.ConfigURL != "https://example.com"+tt.path ||
				(tt.issue == "") != (len(res.Issues) == 0) || !strings.Contains(issues, tt.issue) {
				t.Errorf("valid = %v, file = %s, issues = %s", res.Valid, res.ConfigURL, issues)
			}
		})
	}
}

func TestUserAgent(t *testing.T) {
	requests := 0
	transport := roundTripper(func(r *http.Request) (*http.Response, error) {
		requests++
		if ua := r.UserAgent(); !strings.HasPrefix(ua, "linkctl/") {
			t.Errorf("%s: unexpected User-Agent %q", r.URL, ua)
		}
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Header: http.Header{}, Request: r}, nil
	})
	if _, err := validator.ValidateDeepLink("https://example.com/a", transport); err != nil {
		t.Fatal(err)
	}
	validator.CheckCDN("example.com", transport)
	if requests != 3 { // both locations and the CDN
		t.Errorf("expected 3 requests, got %d", requests)
	}
}

func TestValidateDeepLink_Redirects(t *testing.T) {
	const file = "/.well-known/apple-app-site-association"
	tests := []struct {
		name      string
		redirects map[string]string // URL → Location, other URLs serve body
		body      string
		valid     bool
		to, issue string
	}{
		{"to another host", map[string]string{"https://example.com" + file: "https://www.example.com" + file}, validAASA, true, "https://www.example.com" + file, "warning AASA is redirected to https://www.example.com"},
		{"relative", map[string]string{"https://example.com" + file: "/aasa.json"}, validAASA, true, "https://example.com/aasa.json", "warning AASA is redirected"},
		{"to a page", map[string]string{"https://example.com" + file: "/"}, "<html>", false, "https://example.com/", "not valid JSON"},
		{"to a page, with a file at the old location", map[string]string{
			"https://example.com" + file: "/404", "https://example.com/404": "https://example.com/page", "https://example.com/page": "page",
		}, validAASA, true, "", "warning AASA is served only at the old location"},
		{"to a missing file", map[string]string{
			"https://example.com" + file: "https://www.example.com" + file, "https://www.example.com" + file: "missing",
			"https://example.com/apple-app-site-association": "missing",
		}, validAASA, false, "https://www.example.com" + file, "error AASA HTTP status 404 (expected 200) at https://www.example.com" + file + ", redirected from example.com"},
		{"to HTTP", map[string]string{"https://example.com" + file: "http://example.com/a", "https://example.com/apple-app-site-association": "http://example.com/a"}, validAASA, false, "", "to 'http://example.com/a', which cannot be used"},
		{"in a loop", map[string]string{"https://example.com" + file: file, "https://example.com/apple-app-site-association": "/apple-app-site-association"}, validAASA, false, "", "which cannot be used"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := validator.ValidateDeepLink("https://example.com/a", roundTripper(func(r *http.Request) (*http.Response, error) {
				if r.URL.Scheme != "https" {
					t.Errorf("unexpected request to %s", r.URL)
				}
				header := http.Header{"Content-Type": {"application/json"}}
				location, ok := tt.redirects[r.URL.String()]
				if location == "page" {
					return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader("<html>")), Request: r}, nil
				}
				if location == "missing" {
					return &http.Response{StatusCode: http.StatusNotFound, Header: header, Body: http.NoBody, Request: r}, nil
				}
				if ok {
					header.Set("Location", location)
					return &http.Response{StatusCode: http.StatusMovedPermanently, Header: header, Body: http.NoBody, Request: r}, nil
				}
				return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(strings.NewReader(tt.body)), Request: r}, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			var issues []string
			for _, i := range res.Issues {
				issues = append(issues, i.Level+" "+i.Message)
			}
			if res.Valid != tt.valid || res.RedirectedTo != tt.to || !strings.Contains(strings.Join(issues, "; "), tt.issue) {
				t.Errorf("valid = %v, redirected to %q, issues: %v", res.Valid, res.RedirectedTo, issues)
			}
		})
	}
}

func TestValidateDeepLink_WebCredentialsAtOldLocation(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apple-app-site-association" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintln(w, `{"webcredentials": {"apps": ["ABCDE12345.com.example.app"]}}`)
	}))
	t.Cleanup(server.Close)

	res, err := validator.ValidateDeepLink(server.URL, server.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	// The file works for credentials, but no universal link can use it.
	if len(res.WebCredentials) != 1 || res.Valid {
		t.Errorf("unexpected result: %+v", res)
	}
	if issues := res.FileIssues(); len(issues) != 1 || issues[0].Level != "warning" {
		t.Errorf("file issues = %+v, want only the warning about the old location", issues)
	}
}

// A redirected file that has nothing for universal links is still the file iOS uses.
func TestValidateDeepLink_RedirectedWebCredentials(t *testing.T) {
	res, err := validator.ValidateDeepLink("https://example.com/", roundTripper(func(r *http.Request) (*http.Response, error) {
		res := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: http.NoBody, Request: r}
		switch {
		case r.URL.Host == "example.com":
			res.StatusCode = http.StatusMovedPermanently
			res.Header.Set("Location", "https://www.example.com"+r.URL.Path)
		case r.URL.Path == "/apple-app-site-association":
			res.Body = io.NopCloser(strings.NewReader(`{"webcredentials": {"apps": ["ABCDE12345.com.example.old"]}}`))
		default:
			res.Body = io.NopCloser(strings.NewReader(`{"webcredentials": {"apps": ["ABCDE12345.com.example.app"]}}`))
		}
		return res, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(res.WebCredentials) != "[ABCDE12345.com.example.app]" || !strings.HasSuffix(res.ConfigURL, "/.well-known/apple-app-site-association") {
		t.Errorf("read %v from %s", res.WebCredentials, res.ConfigURL)
	}
}
