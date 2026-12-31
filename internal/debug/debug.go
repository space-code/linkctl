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
	"github.com/space-code/linkctl/internal/pbxproj"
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
	// CDN has the copies of these files on Apple's CDN, which devices use.
	CDN []*validator.Result `json:"cdn,omitempty"`
	// Match compares the app with the server.
	Match []models.ValidationResult `json:"match,omitempty"`
	OK    bool                      `json:"ok"`
}

// Options select what to check in the project.
type Options struct {
	Project       string
	Target        string
	Configuration string
	UseXcodebuild bool // see pbxproj.Options
}

// Run checks link. A nil transport means http.DefaultTransport.
func Run(link *models.DeepLink, opts Options, transport http.RoundTripper) (*Report, error) {
	app, err := appcheck.CheckApp(opts.Project, link, opts.Target, pbxproj.Options{Configuration: opts.Configuration, UseXcodebuild: opts.UseXcodebuild})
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

	server := cached(&r.Servers, func(host string) (*validator.Result, error) {
		u := *linkURL
		u.Scheme, u.Host = "https", host
		return validator.ValidateDeepLink(u.String(), transport)
	})
	cdn := cached(&r.CDN, func(host string) (*validator.Result, error) {
		return validator.CheckCDN(host, transport), nil
	})

	if len(r.App.CheckedTargets) == 0 { // reported by the app checks
		_, err := server(appcheck.AASAHosts(models.XcodeTarget{}, link.Host)[0])
		return err
	}

	for _, target := range r.App.CheckedTargets {
		origin, err := evaluate(target, link, linkURL, "", server)
		if err != nil {
			return err
		}
		results := origin.results
		if appcheck.UsesCDN(target, link.Host) {
			devices, err := evaluate(target, link, linkURL, "Apple CDN", cdn)
			if err != nil {
				return err
			}
			if result := compareWithCDN(origin, devices); result != nil {
				results = append(results, *result)
			}
		} else if file := origin.files[len(origin.files)-1]; origin.opens && file.RedirectedTo != "" {
			results = append(results, redirectFailure(file))
			origin.ok = false
		}

		for _, result := range results {
			result.Check = fmt.Sprintf("[%s] %s", target.Name, result.Check)
			r.Match = append(r.Match, result)
		}
		r.OK = r.OK && origin.ok
	}
	return nil
}

// redirectFailure reports a redirect of a file that iOS loads without Apple's CDN.
func redirectFailure(file *validator.Result) models.ValidationResult {
	return models.ValidationResult{
		Check:   "AASA Redirect",
		Status:  models.StatusFail,
		Message: fmt.Sprintf("AASA on %s is redirected to %s", file.Domain, file.RedirectedTo),
		Detail:  "With '?mode=' in the associated domain iOS loads the file directly, and Apple requires it to have no redirects",
	}
}

// source returns the result of checking the AASA file of a host.
type source func(host string) (*validator.Result, error)

// cached makes check run once per host and collects its results in all.
func cached(all *[]*validator.Result, check source) source {
	seen := map[string]*validator.Result{}
	return func(host string) (*validator.Result, error) {
		if result, ok := seen[host]; ok {
			return result, nil
		}
		result, err := check(host)
		if err != nil {
			return nil, err
		}
		seen[host] = result
		*all = append(*all, result)
		return result, nil
	}
}

// verdict tells what AASA files from one source mean for a target and a link.
type verdict struct {
	results []models.ValidationResult
	files   []*validator.Result // in the order iOS tries them
	ok      bool                // nothing failed, including the checks of the files
	opens   bool                // the rules let the link open the app
	appIDs  []string            // stand for the target in the file that decided
}

// evaluate compares target and link with the AASA files from source. The files are
// called by their hosts in messages, unless name is set.
func evaluate(target models.XcodeTarget, link *models.DeepLink, linkURL *url.URL, name string, load source) (verdict, error) {
	linkHost := appcheck.AASAHosts(models.XcodeTarget{}, link.Host)[0]
	v := verdict{ok: true}
	for _, host := range appcheck.AASAHosts(target, link.Host) {
		file, err := load(host)
		if err != nil {
			return verdict{}, err
		}
		v.files = append(v.files, file)
		if host != linkHost {
			v.results = append(v.results, models.ValidationResult{
				Check:   "AASA Host",
				Status:  models.StatusInfo,
				Message: fmt.Sprintf("'%s' is covered by '*.%s', iOS loads AASA from %s", linkHost, host, host),
			})
		}

		shown := name
		if shown == "" {
			shown = host
		}
		compared, decided := matchServer(target, file, shown, linkURL)
		if decided {
			// The files before this one do not affect the link, whatever is wrong with them.
			supersede(v.results, host)
			v.ok = true
		}
		v.results = append(v.results, compared...)
		failed := hasFailures(compared)
		v.ok = v.ok && file.Valid && !failed
		if decided {
			v.opens = !failed
			_, v.appIDs = matchApp(target, shown, "applinks.details", file.AppIDs)
			break
		}
	}
	return v, nil
}

// compareWithCDN reports whether the copies of the AASA files on Apple's CDN give the
// same result as the files on the server. It returns nil when there is nothing to add.
func compareWithCDN(origin, cdn verdict) *models.ValidationResult {
	result := &models.ValidationResult{Check: "Apple CDN"}
	for _, file := range cdn.files {
		if !cdnAnswered(file) {
			return cdnSkipped(file)
		}
	}

	switch {
	case origin.opens && cdn.opens && !shareAppID(origin.appIDs, cdn.appIDs):
		return otherAppID(origin.appIDs, cdn.appIDs)
	case origin.opens && cdn.opens:
		result.Status = models.StatusPass
		result.Message = "Devices load AASA from Apple CDN, it gives the same result"
	case origin.opens:
		result.Status = models.StatusWarning
		result.Message = "Devices load AASA from Apple CDN, where the link does not open the app yet"
		result.Detail = cdnProblem(cdn) + ". Apple updates its copy within 24 hours"
	case cdn.opens:
		result.Status = models.StatusWarning
		result.Message = "Devices load AASA from Apple CDN, where the link still opens the app"
		result.Detail = "This stops when Apple updates its copy, within 24 hours"
	default:
		return nil // the problem is already reported for the server
	}
	return result
}

// shareAppID reports whether the server and the copy on Apple's CDN list the target under
// the same app ID. An ID with another prefix belongs to another app.
func shareAppID(server, cdn []string) bool {
	return slices.ContainsFunc(server, func(id string) bool { return slices.Contains(cdn, id) })
}

func otherAppID(server, cdn []string) *models.ValidationResult {
	return &models.ValidationResult{
		Check:   "Apple CDN",
		Status:  models.StatusWarning,
		Message: fmt.Sprintf("Devices load AASA from Apple CDN, which still lists '%s'", cdn[0]),
		Detail:  fmt.Sprintf("The server lists '%s'. Apple updates its copy within 24 hours", server[0]),
	}
}

// cdnAnswered reports whether Apple's CDN returned a file or the answer that it has none.
func cdnAnswered(file *validator.Result) bool {
	return file.StatusCode == http.StatusOK || file.StatusCode == http.StatusNotFound
}

func cdnSkipped(file *validator.Result) *models.ValidationResult {
	return &models.ValidationResult{
		Check:   "Apple CDN",
		Status:  models.StatusSkip,
		Message: "Not compared, Apple CDN did not return a file or an answer that there is none",
		Detail:  firstError(file),
	}
}

func firstError(file *validator.Result) string {
	for _, issue := range file.Issues {
		if issue.Level == "error" {
			return issue.Message
		}
	}
	return ""
}

// cdnProblem explains why the link does not open the app with the files on the CDN.
func cdnProblem(cdn verdict) string {
	for _, r := range slices.Backward(cdn.results) {
		if r.Status == models.StatusFail {
			return r.Message
		}
	}
	for _, file := range cdn.files {
		if message := firstError(file); message != "" {
			return fmt.Sprintf("There is no usable copy for %s: %s", file.Domain, message)
		}
	}
	return "The app is not listed there"
}

// matchServer compares target and link with the AASA file on host. It also reports
// whether the file decides about the link, otherwise iOS tries the file of a less
// specific domain.
func matchServer(target models.XcodeTarget, server *validator.Result, host string, link *url.URL) ([]models.ValidationResult, bool) {
	result, appIDs := matchApp(target, host, "applinks.details", server.AppIDs)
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
func matchApp(target models.XcodeTarget, host, section string, appIDs []string) (models.ValidationResult, []string) {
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

	want, teamKnown := expectedAppID(target)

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
			Detail:  fmt.Sprintf("Add '%s' to '%s', it lists only: %s", want, section, summarize(appIDs)),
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

// expectedAppID returns the app ID of target, with a placeholder and false when its team
// is unknown.
func expectedAppID(target models.XcodeTarget) (string, bool) {
	if id := target.TeamID + "." + target.BundleID; validator.IsAppID(id) {
		return id, true
	}
	return "<TeamID>." + target.BundleID, false
}
