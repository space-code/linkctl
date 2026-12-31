// Package debug checks a deep link end to end: the app, the server, and whether the
// two agree with each other.
package debug

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/space-code/linkctl/internal/appcheck"
	"github.com/space-code/linkctl/internal/models"
	"github.com/space-code/linkctl/internal/validator"
)

// maxListed limits the number of app IDs or rules in a message, some AASA files have dozens.
const maxListed = 5

// Report is the output of `linkctl debug`.
type Report struct {
	App *models.AppCheckReport `json:"app"`
	// Servers has a result for every host the targets load AASA from, usually one. It is
	// empty for custom schemes, which have no server side.
	Servers []*validator.Result `json:"servers,omitempty"`
	// Match compares the app with the server.
	Match []models.ValidationResult `json:"match,omitempty"`
	OK    bool                      `json:"ok"`
}

// Options select what to check in the project.
type Options struct {
	Project       string
	Target        string
	Configuration string
}

// Run checks link. A nil transport means http.DefaultTransport.
func Run(link *models.DeepLink, opts Options, transport http.RoundTripper) (*Report, error) {
	app, err := appcheck.CheckApp(opts.Project, link, opts.Target, opts.Configuration)
	if err != nil {
		return nil, err
	}

	report := &Report{App: app, OK: app.Summary.OK}
	if link.Type == models.LinkTypeCustomScheme {
		return report, nil
	}

	if err := report.checkServers(transport); err != nil {
		return nil, err
	}
	return report, nil
}

// checkServers validates the AASA file of every target and compares the target with it.
// Targets may use different files, see appcheck.AASAHosts.
func (r *Report) checkServers(transport http.RoundTripper) error {
	link := r.App.Link
	linkURL, err := url.Parse(link.Raw)
	if err != nil {
		return fmt.Errorf("invalid link: %w", err)
	}

	servers := map[string]*validator.Result{}
	validate := func(host string) (*validator.Result, error) {
		if server, ok := servers[host]; ok {
			return server, nil
		}
		u := *linkURL
		u.Scheme, u.Host = "https", host
		server, err := validator.ValidateDeepLink(u.String(), transport)
		if err != nil {
			return nil, err
		}
		servers[host] = server
		r.Servers = append(r.Servers, server)
		return server, nil
	}

	linkHost := appcheck.AASAHosts(models.XcodeTarget{}, link.Host)[0]
	if len(r.App.CheckedTargets) == 0 { // reported by the app checks
		_, err := validate(linkHost)
		return err
	}

	for _, target := range r.App.CheckedTargets {
		var results []models.ValidationResult
		ok := true
		for _, host := range appcheck.AASAHosts(target, link.Host) {
			server, err := validate(host)
			if err != nil {
				return err
			}
			if host != linkHost {
				results = append(results, models.ValidationResult{
					Check:   "AASA Host",
					Status:  models.StatusInfo,
					Message: fmt.Sprintf("'%s' is covered by '*.%s', iOS loads AASA from %s", linkHost, host, host),
				})
			}
			compared, decided := matchServer(target, server, host, linkURL)
			if decided {
				// The files before this one do not affect the link, whatever is wrong with them.
				supersede(results, host)
				ok = true
			}
			results = append(results, compared...)
			ok = ok && server.Valid && !slices.ContainsFunc(compared, func(c models.ValidationResult) bool {
				return c.Status == models.StatusFail
			})
			if decided {
				break
			}
		}
		for _, result := range results {
			result.Check = fmt.Sprintf("[%s] %s", target.Name, result.Check)
			r.Match = append(r.Match, result)
		}
		r.OK = r.OK && ok
	}
	return nil
}

// matchServer compares target and link with the AASA file on host. It also reports
// whether the file decides about the link, otherwise iOS tries the file of a less
// specific domain.
func matchServer(target models.XcodeTarget, server *validator.Result, host string, link *url.URL) ([]models.ValidationResult, bool) {
	result, appIDs := matchApp(target, host, server.AppIDs)
	result.Check = "App ID"
	results := []models.ValidationResult{result}
	if len(appIDs) == 0 { // no rules apply to the app
		return results, false
	}

	result, decided := matchPath(server, host, appIDs, link)
	result.Check = "Link Path"
	return append(results, result), decided
}

// supersede turns the problems in results into warnings, because iOS uses the AASA file
// on host for the link.
func supersede(results []models.ValidationResult, host string) {
	for i := range results {
		if s := results[i].Status; s == models.StatusFail || s == models.StatusSkip {
			results[i].Status = models.StatusWarning
			results[i].Detail = fmt.Sprintf("This does not affect the link, iOS uses the rules from %s", host)
		}
	}
}

// matchPath checks that the rules in the AASA file on host let link open the app. The
// app may be listed under several IDs when its team is unknown, one of them is enough.
// The second result tells whether the rules decide about the link.
func matchPath(server *validator.Result, host string, appIDs []string, link *url.URL) (models.ValidationResult, bool) {
	appID := appIDs[0]
	match := server.MatchLink(appID, link)
	for _, id := range appIDs[1:] {
		if m := server.MatchLink(id, link); match.Outcome != validator.Allowed && m.Outcome == validator.Allowed {
			appID, match = id, m
		}
	}

	shown := (&url.URL{Path: link.Path, RawPath: link.RawPath, RawQuery: link.RawQuery, Fragment: link.Fragment, RawFragment: link.RawFragment}).String()
	if link.Path == "" {
		shown = "/" + shown
	}

	switch match.Outcome {
	case validator.Allowed:
		return models.ValidationResult{
			Status:  models.StatusPass,
			Message: fmt.Sprintf("'%s' is allowed by the rule %s", shown, match.Rule),
		}, true
	case validator.Excluded:
		return models.ValidationResult{
			Status:  models.StatusFail,
			Message: fmt.Sprintf("'%s' is excluded by the rule %s", shown, match.Rule),
			Detail:  "The link opens in the browser. The first matching rule wins, put a rule that allows the link before this one",
		}, true
	case validator.NoRules:
		return models.ValidationResult{
			Status:  models.StatusWarning,
			Message: fmt.Sprintf("AASA on %s has no 'components' or 'paths' for '%s'", host, appID),
			Detail:  "Add the rules to say which links open the app",
		}, true
	default:
		detail := "The link opens in the browser. There are no valid rules for the app"
		if len(match.Rules) > 0 {
			detail = "The link opens in the browser. The rules for the app: " + summarize(match.Rules)
		}
		return models.ValidationResult{
			Status:  models.StatusFail,
			Message: fmt.Sprintf("No rule in AASA on %s allows '%s'", host, shown),
			Detail:  detail,
		}, false
	}
}

// matchApp checks that the AASA file on host, which lists appIDs, lists the target.
// It also returns the IDs that stand for the target.
func matchApp(target models.XcodeTarget, host string, appIDs []string) (models.ValidationResult, []string) {
	aasa := "AASA on " + host
	if len(appIDs) == 0 {
		return models.ValidationResult{
			Status:  models.StatusSkip,
			Message: "Not compared, no app IDs were read from " + aasa,
		}, nil
	}
	if !resolved(target.BundleID) {
		return models.ValidationResult{
			Status:  models.StatusWarning,
			Message: fmt.Sprintf("Cannot compare with %s, the bundle ID of the target is unknown", aasa),
			Detail:  "Check PRODUCT_BUNDLE_IDENTIFIER in build settings",
		}, nil
	}

	// App IDs with the bundle ID of the target. No signed app has a malformed one, such
	// as "TEAMID.com.example.app" from a template.
	var listed, malformed []string
	for _, id := range appIDs {
		if _, bundleID, ok := strings.Cut(id, "."); !ok || bundleID != target.BundleID {
			continue
		}
		if validator.IsAppID(id) {
			listed = append(listed, id)
		} else {
			malformed = append(malformed, id)
		}
	}

	want := target.TeamID + "." + target.BundleID
	teamKnown := validator.IsAppID(want)
	if !teamKnown {
		want = "<TeamID>." + target.BundleID
	}

	switch {
	case len(listed) == 0 && len(malformed) > 0:
		return models.ValidationResult{
			Status:  models.StatusFail,
			Message: fmt.Sprintf("%s lists '%s', which is not a valid app ID", aasa, malformed[0]),
			Detail:  fmt.Sprintf("Change it to '%s', a team ID has 10 uppercase letters and digits", want),
		}, nil
	case len(listed) == 0:
		return models.ValidationResult{
			Status:  models.StatusFail,
			Message: fmt.Sprintf("'%s' is not listed in %s", target.BundleID, aasa),
			Detail:  fmt.Sprintf("Add '%s' to 'applinks.details', it lists only: %s", want, summarize(appIDs)),
		}, nil
	case slices.Contains(listed, want):
		return models.ValidationResult{
			Status:  models.StatusPass,
			Message: fmt.Sprintf("'%s' is listed in %s", want, aasa),
		}, []string{want}
	case !teamKnown:
		return models.ValidationResult{
			Status:  models.StatusPass,
			Message: fmt.Sprintf("'%s' is listed in %s", listed[0], aasa),
			Detail:  "The team was not compared, DEVELOPMENT_TEAM is not set to a team ID in build settings",
		}, listed
	default:
		// Not a failure: the prefix of older apps differs from the team ID.
		return models.ValidationResult{
			Status:  models.StatusWarning,
			Message: fmt.Sprintf("%s lists '%s', but the team of the target is '%s'", aasa, listed[0], target.TeamID),
			Detail:  "This works only if the app has an older App ID prefix, see 'application-identifier' in its signed entitlements",
		}, listed
	}
}

// resolved reports whether a build setting is set and has no unknown variables.
func resolved(value string) bool {
	return value != "" && !strings.Contains(value, "$")
}

func summarize(items []string) string {
	if len(items) <= maxListed {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(items[:maxListed], ", "), len(items)-maxListed)
}
