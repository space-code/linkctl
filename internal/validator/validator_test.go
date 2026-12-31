package validator_test

import (
	"errors"
	"fmt"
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
