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

// maxListedApps limits the number of app IDs in a message, some AASA files have dozens.
const maxListedApps = 5

// Report is the output of `linkctl debug`.
type Report struct {
	App *models.AppCheckReport `json:"app"`
	// Server is nil for custom schemes, which have no server side.
	Server *validator.Result `json:"server,omitempty"`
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

	serverURL := link.Raw
	if host := appcheck.AASAHost(app.CheckedTargets, link.Host); host != link.Host {
		serverURL = (&url.URL{Scheme: "https", Host: host, Path: link.Path}).String()
		report.Match = append(report.Match, models.ValidationResult{
			Check:   "AASA Host",
			Status:  models.StatusInfo,
			Message: fmt.Sprintf("'%s' is covered by '*.%s', iOS loads AASA from %s", link.Host, host, host),
		})
	}

	report.Server, err = validator.ValidateDeepLink(serverURL, transport)
	if err != nil {
		return nil, err
	}

	report.Match = append(report.Match, matchApps(app.CheckedTargets, report.Server.AppIDs)...)
	failed := slices.ContainsFunc(report.Match, func(r models.ValidationResult) bool {
		return r.Status == models.StatusFail
	})
	report.OK = report.OK && report.Server.Valid && !failed

	return report, nil
}

// matchApps checks that every target is listed in the AASA file.
func matchApps(targets []models.XcodeTarget, appIDs []string) []models.ValidationResult {
	if len(targets) == 0 {
		return nil // reported by the app checks
	}
	if len(appIDs) == 0 {
		return []models.ValidationResult{{
			Check:   "App ID",
			Status:  models.StatusSkip,
			Message: "Not compared, no app IDs were read from AASA",
		}}
	}

	results := make([]models.ValidationResult, 0, len(targets))
	for _, t := range targets {
		r := matchApp(t, appIDs)
		r.Check = fmt.Sprintf("[%s] App ID", t.Name)
		results = append(results, r)
	}
	return results
}

func matchApp(target models.XcodeTarget, appIDs []string) models.ValidationResult {
	if !resolved(target.BundleID) {
		return models.ValidationResult{
			Status:  models.StatusWarning,
			Message: "Cannot compare with AASA, the bundle ID of the target is unknown",
			Detail:  "Check PRODUCT_BUNDLE_IDENTIFIER in build settings",
		}
	}

	var listed []string // app IDs with the bundle ID of the target
	for _, id := range appIDs {
		if _, bundleID, ok := strings.Cut(id, "."); ok && bundleID == target.BundleID {
			listed = append(listed, id)
		}
	}

	team := target.TeamID
	if !resolved(team) {
		team = "<TeamID>"
	}
	want := team + "." + target.BundleID

	switch {
	case len(listed) == 0:
		return models.ValidationResult{
			Status:  models.StatusFail,
			Message: fmt.Sprintf("'%s' is not listed in AASA", target.BundleID),
			Detail:  fmt.Sprintf("Add '%s' to 'applinks.details', it lists only: %s", want, summarize(appIDs)),
		}
	case slices.Contains(listed, want):
		return models.ValidationResult{
			Status:  models.StatusPass,
			Message: fmt.Sprintf("'%s' is listed in AASA", want),
		}
	case !resolved(target.TeamID):
		return models.ValidationResult{
			Status:  models.StatusPass,
			Message: fmt.Sprintf("'%s' is listed in AASA", listed[0]),
			Detail:  "The team was not compared, DEVELOPMENT_TEAM is not set in build settings",
		}
	default:
		// Not a failure: the prefix of older apps differs from the team ID.
		return models.ValidationResult{
			Status:  models.StatusWarning,
			Message: fmt.Sprintf("AASA lists '%s', but the team of the target is '%s'", listed[0], target.TeamID),
			Detail:  "This works only if the app has an older App ID prefix, see 'application-identifier' in its signed entitlements",
		}
	}
}

// resolved reports whether a build setting is set and has no unknown variables.
func resolved(value string) bool {
	return value != "" && !strings.Contains(value, "$")
}

func summarize(appIDs []string) string {
	if len(appIDs) <= maxListedApps {
		return strings.Join(appIDs, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(appIDs[:maxListedApps], ", "), len(appIDs)-maxListedApps)
}
