// Package parser turns a raw string into a typed *models.DeepLink.
//
// Three link categories are handled:
//   - Universal Link / App Link  — https:// or http://
//   - Custom scheme              — anything else (myapp://, fb://, …)
package parser

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/space-code/linkctl/internal/models"
)

// Parse parses rawLink into a *models.DeepLink.
//
// Input rules:
//   - Empty / whitespace-only input → error.
//   - Input without a scheme is treated as a bare host and https:// is prepended,
//     so "example.com/path" becomes "https://example.com/path".
//   - Only http(s) links need a host: "myapp:///path" and "myapp:path" are valid.
//   - Scheme is lowercased; host is lowercased.
//   - For duplicate query keys only the first value is kept.
//   - Raw stores the normalised URL (scheme always present), never the
//     original bare input, so callers always have a valid URL string.
func Parse(rawLink string) (*models.DeepLink, error) {
	normalised := WithScheme(rawLink)
	if normalised == "" {
		return nil, fmt.Errorf("deep link cannot be empty")
	}

	u, err := url.Parse(normalised)
	if err != nil {
		return nil, fmt.Errorf("cannot parse %q: %w", normalised, err)
	}

	// url.Parse is extremely permissive — enforce the parts we require.
	if u.Scheme == "" {
		return nil, fmt.Errorf("no scheme in %q", rawLink)
	}
	if u.Hostname() == "" && classify(strings.ToLower(u.Scheme)) != models.LinkTypeCustomScheme {
		return nil, fmt.Errorf("no host in %q", rawLink)
	}

	// Normalise: scheme and host are always lowercase.
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)

	path := u.Path
	if u.Opaque != "" { // "myapp:path"
		path = u.Opaque
	}

	return &models.DeepLink{
		Raw:      u.String(),
		Scheme:   u.Scheme,
		Host:     u.Host,
		Path:     path,
		Query:    flattenQuery(u.Query()),
		Fragment: u.Fragment,
		Type:     classify(u.Scheme),
	}, nil
}

var (
	// "://" counts only before the path: "example.com/?u=https://x.com" has no scheme.
	schemeSeparator = regexp.MustCompile(`^[^/?#]*://`)
	schemePrefix    = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
	hostWithPort    = regexp.MustCompile(`^(?:localhost|[^:/?#]*\.[^:/?#]*):(\d+)(?:[/?#]|$)`)
)

// WithScheme trims rawLink and prepends https:// when it has no scheme. A link
// that has one is returned otherwise untouched. "example.com:8080" is a host with
// a port, not a link with the scheme "example.com", but "tel:5551234" is a link.
func WithScheme(rawLink string) string {
	rawLink = strings.TrimSpace(rawLink)
	hasScheme := schemeSeparator.MatchString(rawLink) ||
		schemePrefix.MatchString(rawLink) && !startsWithHostPort(rawLink)
	if rawLink == "" || hasScheme {
		return rawLink
	}
	return "https://" + rawLink
}

func startsWithHostPort(s string) bool {
	m := hostWithPort.FindStringSubmatch(s)
	if m == nil {
		return false
	}
	_, err := strconv.ParseUint(m[1], 10, 16)
	return err == nil
}

// HasCustomScheme reports whether link starts with a scheme other than http(s).
func HasCustomScheme(link string) bool {
	scheme := strings.ToLower(strings.TrimSuffix(schemePrefix.FindString(link), ":"))
	return scheme != "" && classify(scheme) == models.LinkTypeCustomScheme
}

// classify assigns a LinkType from the scheme alone.
//
// https / http → LinkTypeUniversalLink.
// The distinction between Universal Link (iOS) and App Link (Android) is
// resolved at validation time once the target platform is known; the parser
// has no project context.
//
// Everything else → LinkTypeCustomScheme.
func classify(scheme string) models.LinkType {
	switch scheme {
	case "https", "http":
		return models.LinkTypeUniversalLink
	default:
		return models.LinkTypeCustomScheme
	}
}

// flattenQuery converts url.Values (map[string][]string) → map[string]string
// by keeping the first value for each key, matching mobile deep link handler
// behaviour which does not expect multi-value params.
// Returns nil when there are no query parameters.
func flattenQuery(q url.Values) map[string]string {
	if len(q) == 0 {
		return nil
	}
	out := make(map[string]string, len(q))
	for k, vs := range q {
		if len(vs) > 0 {
			out[k] = vs[0]
		}
	}
	return out
}
