package validator

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/space-code/linkctl/internal/build"
	"github.com/space-code/linkctl/internal/parser"
)

const (
	maxAASASizeBytes = 128 * 1024 // 128 KB limit according to Apple spec
	maxRedirects     = 5
)

const (
	wellKnownPath = "/.well-known/apple-app-site-association"
	oldPath       = "/apple-app-site-association"
)

// CDNHost serves the copies of AASA files that devices use.
const CDNHost = "app-site-association.cdn-apple.com"

var appIDRegex = regexp.MustCompile(`^[A-Z0-9]{10}\.[a-zA-Z0-9_.-]+$`)

// IsAppID reports whether id has the form "<Prefix>.<BundleID>" of a signed app.
func IsAppID(id string) bool {
	return appIDRegex.MatchString(id)
}

type Issue struct {
	Level   string `json:"level"`
	Message string `json:"message"`

	// applinks marks an issue of the "applinks" section, which other services do not use.
	applinks bool
}

type Result struct {
	URL        string `json:"url"`
	Domain     string `json:"domain"`
	FileType   string `json:"file_type,omitempty"`
	ConfigURL  string `json:"config_url,omitempty"`
	StatusCode int    `json:"status_code,omitempty"`
	// RedirectedTo is the URL the file was read from, if ConfigURL redirects.
	RedirectedTo string `json:"redirected_to,omitempty"`
	// AppIDs are the apps listed in the "applinks" section: "<Prefix>.<BundleID>".
	AppIDs []string `json:"app_ids,omitempty"`
	// WebCredentials are the apps listed in the "webcredentials" section, which share
	// passwords and passkeys with the site.
	WebCredentials []string `json:"webcredentials,omitempty"`
	Issues         []Issue  `json:"issues"`

	rules []appRules // see MatchLink

	Valid bool `json:"valid"`
}

func (r *Result) HasErrors() bool {
	for _, issue := range r.Issues {
		if issue.Level == "error" {
			return true
		}
	}
	return false
}

// FileIssues returns the issues of loading the file, without those of its "applinks"
// section. The file can be used for other services when none of them is an error.
func (r *Result) FileIssues() []Issue {
	return slices.DeleteFunc(slices.Clone(r.Issues), func(i Issue) bool { return i.applinks })
}

func (r *Result) firstError() string {
	for _, issue := range r.Issues {
		if issue.Level == "error" {
			return issue.Message
		}
	}
	return ""
}

// ValidateDeepLink checks the server-side configuration for a link. A nil transport
// means http.DefaultTransport.
func ValidateDeepLink(rawURL string, transport http.RoundTripper) (*Result, error) {
	link, err := parser.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid link: %w", err)
	}
	rawURL = link.Raw // the scheme may have been omitted

	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid link: %w", err)
	}

	if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		return &Result{
			URL:    rawURL,
			Valid:  true,
			Issues: []Issue{{Level: "info", Message: "Custom scheme detected, no server-side validation needed"}},
		}, nil
	}

	// iOS fetches the file over HTTPS only, whatever the scheme of the link is. The
	// port of an http link belongs to another service.
	host := parsedURL.Host
	if parsedURL.Scheme == "http" {
		host = strings.TrimSuffix(host, ":"+parsedURL.Port())
	}
	client := newClient(transport)
	check := func(path string) *Result {
		aasaURL := url.URL{Scheme: "https", Host: host, Path: path}
		result := &Result{URL: rawURL, Domain: parsedURL.Hostname(), ConfigURL: aasaURL.String()}
		checkAASA(client, result.ConfigURL, result)
		result.Valid = !result.HasErrors()
		return result
	}

	result := check(wellKnownPath)
	if result.Valid || result.StatusCode == 0 || result.StatusCode == http.StatusOK && result.RedirectedTo == "" {
		return result, nil
	}
	// The file was read, it only has nothing for universal links.
	if !slices.ContainsFunc(result.FileIssues(), func(i Issue) bool { return i.Level == "error" }) {
		return result, nil
	}
	// Apple also accepts a file at the old location when there is none at the main one, or
	// when that redirects to something else, such as a page (wikipedia.org does it). A
	// broken file there is not reported: many sites answer any path with an HTML page.
	if old := check(oldPath); old.Valid || len(old.WebCredentials) > 0 {
		old.Issues = append(old.Issues, Issue{
			Level: "warning",
			Message: fmt.Sprintf("AASA is served only at the old location %s, move it to %s. The problem there: %s",
				oldPath, wellKnownPath, result.firstError()),
		})
		return old, nil
	}
	return result, nil
}

// CheckCDN checks the copy of the AASA file of host on Apple's CDN, where devices load
// the file from since iOS 14. StatusCode is 404 when the CDN has no copy and 0 when there
// was no response. A nil transport means http.DefaultTransport.
func CheckCDN(host string, transport http.RoundTripper) *Result {
	cdnURL := url.URL{Scheme: "https", Host: CDNHost, Path: "/a/v1/" + host}
	result := &Result{URL: cdnURL.String(), Domain: host}
	checkAASA(newClient(transport), result.URL, result)
	result.Valid = !result.HasErrors()
	return result
}

func newClient(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Transport: transport,
		Timeout:   10 * time.Second,
		// Apple's documentation does not allow redirects, but its CDN follows them.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" || len(via) > maxRedirects {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

func checkAASA(client *http.Client, targetURL string, res *Result) {
	req, err := http.NewRequest(http.MethodGet, targetURL, http.NoBody)
	if err != nil {
		res.Issues = append(res.Issues, Issue{Level: "error", Message: fmt.Sprintf("Failed to fetch AASA: %v", err)})
		return
	}
	// Some sites block the default User-Agent of Go or never answer to it.
	req.Header.Set("User-Agent", "linkctl/"+build.Version)

	resp, err := client.Do(req)
	if err != nil {
		message := fmt.Sprintf("Failed to fetch AASA: %v", err)
		var certErr *tls.CertificateVerificationError
		if errors.As(err, &certErr) {
			message = fmt.Sprintf("SSL certificate is not valid, iOS will not load AASA: %v", certErr.Err)
		}
		res.Issues = append(res.Issues, Issue{Level: "error", Message: message})
		return
	}
	defer resp.Body.Close()
	res.StatusCode = resp.StatusCode

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		res.Issues = append(res.Issues, Issue{
			Level: "error",
			Message: fmt.Sprintf("AASA endpoint redirected with status %d to '%s', which cannot be used (Apple requires direct 200 OK over HTTPS)",
				resp.StatusCode, resp.Header.Get("Location")),
		})
		return
	}

	if resp.Request != nil && resp.Request.URL.String() != targetURL {
		res.RedirectedTo = resp.Request.URL.String()
	}

	if resp.StatusCode != http.StatusOK {
		message := fmt.Sprintf("AASA HTTP status %d (expected 200)", resp.StatusCode)
		if res.RedirectedTo != "" {
			message += fmt.Sprintf(" at %s, redirected from %s", res.RedirectedTo, res.Domain)
		}
		if reason := resp.Header.Get("Apple-Failure-Reason"); reason != "" { // set by Apple's CDN
			message += ": " + reason
		}
		res.Issues = append(res.Issues, Issue{Level: "error", Message: message})
		return
	}

	if res.RedirectedTo != "" {
		res.Issues = append(res.Issues, Issue{
			Level:   "warning",
			Message: fmt.Sprintf("AASA is redirected to %s. Apple requires a file without redirects, although its CDN follows them", res.RedirectedTo),
		})
	}

	contentType := resp.Header.Get("Content-Type")
	if !strings.Contains(contentType, "application/json") {
		res.Issues = append(res.Issues, Issue{
			Level:   "warning",
			Message: fmt.Sprintf("AASA Content-Type is '%s' (expected 'application/json')", contentType),
		})
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAASASizeBytes+1))
	if err != nil {
		res.Issues = append(res.Issues, Issue{
			Level:   "error",
			Message: "Failed to read AASA response body",
		})
		return
	}

	if len(body) > maxAASASizeBytes {
		res.Issues = append(res.Issues, Issue{
			Level:   "error",
			Message: fmt.Sprintf("AASA file size exceeds the 128 KB limit (%d bytes)", len(body)),
		})
		return
	}

	var aasaContent map[string]interface{}
	if err := json.Unmarshal(body, &aasaContent); err != nil {
		res.Issues = append(res.Issues, Issue{
			Level:   "error",
			Message: "AASA is not valid JSON",
		})
		return
	}

	res.WebCredentials = webCredentials(aasaContent)

	loaded := len(res.Issues)
	validateAASAApplinks(aasaContent, res)
	for i := loaded; i < len(res.Issues); i++ {
		res.Issues[i].applinks = true
	}
}

// webCredentials returns the app IDs in the "webcredentials" section, if it has any.
func webCredentials(aasaContent map[string]interface{}) []string {
	section, _ := aasaContent["webcredentials"].(map[string]interface{})
	apps, _ := section["apps"].([]interface{})
	var appIDs []string
	for _, app := range apps {
		if id, ok := app.(string); ok {
			appIDs = append(appIDs, id)
		}
	}
	return appIDs
}

func validateAASAApplinks(aasaContent map[string]interface{}, res *Result) {
	applinksRaw, ok := aasaContent["applinks"]
	if !ok {
		res.Issues = append(res.Issues, Issue{
			Level:   "error",
			Message: "AASA JSON does not contain 'applinks' key, no universal link can open the app",
		})
		return
	}

	applinks, ok := applinksRaw.(map[string]interface{})
	if !ok {
		res.Issues = append(res.Issues, Issue{
			Level:   "error",
			Message: "'applinks' section must be a JSON object",
		})
		return
	}

	validateAASAApplinksDetails(applinks, res)
}

func validateAASAApplinksDetails(applinks map[string]interface{}, res *Result) {
	detailsRaw, ok := applinks["details"]
	if !ok {
		res.Issues = append(res.Issues, Issue{
			Level:   "error",
			Message: "'applinks' object is missing 'details' field",
		})
		return
	}

	var detailsList []map[string]interface{}

	switch v := detailsRaw.(type) {
	case []interface{}:
		for _, item := range v {
			if m, ok := item.(map[string]interface{}); ok {
				detailsList = append(detailsList, m)
			}
		}
	case map[string]interface{}:
		for appID, data := range v {
			if m, ok := data.(map[string]interface{}); ok {
				m["appID"] = appID
				detailsList = append(detailsList, m)
			}
		}
	default:
		res.Issues = append(res.Issues, Issue{
			Level:   "error",
			Message: "'details' field in AASA must be an array or object",
		})
		return
	}

	if len(detailsList) == 0 {
		res.Issues = append(res.Issues, Issue{
			Level:   "error",
			Message: "'details' in AASA lists no apps, no universal link can open the app",
		})
		return
	}

	for i, entry := range detailsList {
		validateAASAEntry(entry, i, res)
		res.rules = append(res.rules, parseRules(applinks, entry, i, res))
	}
}

func entryAppIDs(entry map[string]interface{}) []string {
	var appIDs []string
	if appIDStr, ok := entry["appID"].(string); ok {
		appIDs = append(appIDs, appIDStr)
	}
	if appIDsSlice, ok := entry["appIDs"].([]interface{}); ok {
		for _, id := range appIDsSlice {
			if idStr, ok := id.(string); ok {
				appIDs = append(appIDs, idStr)
			}
		}
	}

	return appIDs
}

func validateAASAEntry(entry map[string]interface{}, index int, res *Result) {
	appIDs := entryAppIDs(entry)
	res.AppIDs = append(res.AppIDs, appIDs...)

	if len(appIDs) == 0 {
		res.Issues = append(res.Issues, Issue{
			Level:   "error",
			Message: fmt.Sprintf("AASA details entry #%d does not specify 'appID' or 'appIDs'", index),
		})
	} else {
		for _, id := range appIDs {
			if !IsAppID(id) {
				res.Issues = append(res.Issues, Issue{
					Level:   "warning",
					Message: fmt.Sprintf("App ID '%s' in entry #%d does not match standard <TeamID>.<BundleID> pattern", id, index),
				})
			}
		}
	}

	_, hasComponents := entry["components"]
	_, hasPaths := entry["paths"]

	if !hasComponents && !hasPaths {
		res.Issues = append(res.Issues, Issue{
			Level:   "warning",
			Message: fmt.Sprintf("AASA details entry #%d has neither 'components' nor 'paths' defined", index),
		})
	}
}
