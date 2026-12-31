package appcheck

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/space-code/linkctl/internal/models"
	"github.com/space-code/linkctl/internal/pbxproj"
)

// ErrAndroidNotSupported is returned for Android projects. Reporting an error is
// deliberate: an empty report would look like a passing one.
var ErrAndroidNotSupported = errors.New("only iOS projects (.xcodeproj) are supported, Android is not supported yet")

func CheckApp(projectPath string, link *models.DeepLink, targetFilter string, opts pbxproj.Options) (*models.AppCheckReport, error) {
	report := &models.AppCheckReport{
		ProjectPath: projectPath,
		Link:        link,
	}

	platform, err := detectPlatform(projectPath)
	if err != nil {
		return nil, err
	}
	if platform == "android" {
		return nil, ErrAndroidNotSupported
	}
	report.Platform = platform

	proj, err := pbxproj.ParseXcodeProject(projectPath, opts)
	if err != nil {
		return nil, err
	}
	report.XcodeProject = proj
	report.Checks = checkIOS(proj, link, targetFilter)
	report.CheckedTargets, _ = selectTargets(proj.Targets, targetFilter)

	for _, c := range report.Checks {
		report.Summary.Total++
		switch c.Status {
		case models.StatusPass:
			report.Summary.Passed++
		case models.StatusFail:
			report.Summary.Failed++
		case models.StatusWarning:
			report.Summary.Warnings++
		}
	}
	report.Summary.OK = report.Summary.Failed == 0

	return report, nil
}

// ScanProject returns all deep link patterns registered in the project,
// without validating a specific link.
func ScanProject(projectPath string, opts pbxproj.Options) (*models.ProjectScan, error) {
	platform, err := detectPlatform(projectPath)
	if err != nil {
		return nil, err
	}

	if platform == "android" {
		return nil, ErrAndroidNotSupported
	}

	scan := &models.ProjectScan{
		ProjectPath: projectPath,
		Platform:    platform,
	}

	proj, err := pbxproj.ParseXcodeProject(projectPath, opts)
	if err != nil {
		return nil, err
	}
	for _, t := range proj.Targets {
		ts := models.TargetSummary{
			Name:              t.Name,
			AssociatedDomains: t.AssociatedDomains,
			EntitlementsPath:  t.EntitlementsPath,
			InfoPlistPath:     t.InfoPlistPath,
			SettingsProblems:  t.SettingsProblems,
		}
		for _, us := range t.URLSchemes {
			ts.URLSchemes = append(ts.URLSchemes, us.Schemes...)
		}
		scan.Targets = append(scan.Targets, ts)

		for _, domain := range t.AssociatedDomains {
			if strings.HasPrefix(domain, "applinks:") {
				host := strings.TrimPrefix(domain, "applinks:")
				host = strings.SplitN(host, "?", 2)[0]
				linkType := "Universal Link"
				if _, ok := applinksWithPort(domain); ok {
					linkType = "⚠ Bad Format (ports are not allowed)"
				}
				scan.RegisteredLinks = append(scan.RegisteredLinks, models.RegisteredLink{
					Pattern:  fmt.Sprintf("https://%s/**", host),
					Target:   t.Name,
					LinkType: linkType,
				})
			} else if strings.HasPrefix(domain, "https://") || strings.HasPrefix(domain, "http://") {
				// Malformed entry — full URL instead of "applinks:host".
				// Include it so the user sees it, marked as misconfigured.
				scan.RegisteredLinks = append(scan.RegisteredLinks, models.RegisteredLink{
					Pattern:  domain,
					Target:   t.Name,
					LinkType: "⚠ Bad Format (missing applinks: prefix)",
				})
			}
		}
		for _, us := range t.URLSchemes {
			for _, s := range us.Schemes {
				scan.RegisteredLinks = append(scan.RegisteredLinks, models.RegisteredLink{
					Pattern:  fmt.Sprintf("%s://**", s),
					Target:   t.Name,
					LinkType: "Custom Scheme",
				})
			}
		}
	}

	return scan, nil
}

// checkIOS is the top-level iOS validator.
//
// When targetFilter is non-empty only the matching target is validated; otherwise
// every app target is validated (see receivesLinks) and a cross-target
// scheme-conflict warning is emitted when applicable.
func checkIOS(proj *models.XcodeProject, link *models.DeepLink, targetFilter string) []models.ValidationResult {
	var results []models.ValidationResult

	if len(proj.Targets) == 0 {
		return append(results, models.ValidationResult{
			Check:   "Targets Found",
			Status:  models.StatusFail,
			Message: "No targets found in Xcode project",
			Detail:  "Make sure you pointed to a valid .xcodeproj directory",
		})
	}

	targets, notFoundErr := selectTargets(proj.Targets, targetFilter)
	if notFoundErr != nil {
		return append(results, *notFoundErr)
	}

	noun := "target"
	if len(proj.Targets) != 1 {
		noun = "targets"
	}
	summary := fmt.Sprintf("%d %s found", len(proj.Targets), noun)
	if len(targets) != len(proj.Targets) {
		names := make([]string, len(targets))
		for i, t := range targets {
			names[i] = t.Name
		}
		summary += " — checking " + strings.Join(names, ", ")
	}
	results = append(results, models.ValidationResult{
		Check:   "Targets Found",
		Status:  models.StatusPass,
		Message: summary,
	})

	isUniversalLink := link.Scheme == "https" || link.Scheme == "http"

	for _, target := range targets {
		prefix := fmt.Sprintf("[%s]", target.Name)
		results = append(results, checkIOSTarget(target, link, prefix, isUniversalLink)...)
	}

	// Cross-target scheme conflict — only meaningful when all targets are checked.
	if !isUniversalLink && targetFilter == "" {
		if conflicting := targetsWithScheme(proj.Targets, link.Scheme); len(conflicting) > 1 {
			results = append(results, models.ValidationResult{
				Check:   "Scheme Conflict",
				Status:  models.StatusWarning,
				Message: fmt.Sprintf("Scheme '%s' is registered in multiple targets: %s", link.Scheme, strings.Join(conflicting, ", ")),
				Detail:  "Multiple targets with the same scheme may cause unexpected routing",
			})
		}
	}

	return results
}

// selectTargets returns the targets to validate.
// filter="" → all targets that can receive links, or a FAIL result if there are none.
// filter set → the single matching target, or a FAIL result listing what's available.
func selectTargets(targets []models.XcodeTarget, filter string) ([]models.XcodeTarget, *models.ValidationResult) {
	names := make([]string, len(targets))
	var apps []models.XcodeTarget
	for i, t := range targets {
		if filter != "" && strings.EqualFold(t.Name, filter) {
			return []models.XcodeTarget{t}, nil
		}
		names[i] = t.Name
		if receivesLinks(t) {
			apps = append(apps, t)
		}
	}
	if filter == "" {
		if len(apps) > 0 {
			return apps, nil
		}
		return nil, &models.ValidationResult{
			Check:   "Target Found",
			Status:  models.StatusFail,
			Message: "No iOS app target found in project",
			Detail:  "Choose a target with --target. Available targets: " + strings.Join(names, ", "),
		}
	}
	return nil, &models.ValidationResult{
		Check:   "Target Found",
		Status:  models.StatusFail,
		Message: fmt.Sprintf("Target %q not found in project", filter),
		Detail:  "Available targets: " + strings.Join(names, ", "),
	}
}

// receivesLinks reports whether the target is a regular iOS app. Extensions,
// frameworks and watch apps do not handle the links under test, and App Clips use
// "appclips:" domains and cannot register URL schemes, so checking them by default
// would fail correctly configured projects.
func receivesLinks(t models.XcodeTarget) bool {
	return t.ProductType == "com.apple.product-type.application" && !t.WatchOS
}

// checkIOSTarget validates a single Xcode target against the link.
func checkIOSTarget(target models.XcodeTarget, link *models.DeepLink, prefix string, isUniversalLink bool) []models.ValidationResult {
	results := SettingsProblems(target)
	for i := range results {
		results[i].Check = prefix + " " + results[i].Check
	}

	if target.EntitlementsPath == "" {
		status := models.StatusInfo
		msg := "No entitlements file (not required for custom schemes)"
		detail := ""
		if isUniversalLink {
			status = models.StatusFail
			msg = "No entitlements file found"
			detail = "Universal Links require an entitlements file with associated-domains"
		}
		results = append(results, models.ValidationResult{
			Check:   prefix + " Entitlements",
			Status:  status,
			Message: msg,
			Detail:  detail,
		})
	} else if target.EntitlementsError != "" {
		status := models.StatusWarning // custom schemes work without entitlements
		if isUniversalLink {
			status = models.StatusFail
		}
		results = append(results, models.ValidationResult{
			Check:   prefix + " Entitlements",
			Status:  status,
			Message: fmt.Sprintf("Cannot read %s", target.EntitlementsPath),
			Detail:  target.EntitlementsError + unresolvedNote([]string{target.EntitlementsPath}),
		})
		if isUniversalLink {
			return results // nothing is known about the domains
		}
	} else {
		results = append(results, models.ValidationResult{
			Check:   prefix + " Entitlements",
			Status:  models.StatusPass,
			Message: fmt.Sprintf("Found: %s", target.EntitlementsPath),
		})
	}

	if isUniversalLink {
		results = append(results, checkAssociatedDomains(target, link, prefix)...)
	} else {
		results = append(results, checkURLSchemes(target, link, prefix)...)
	}

	// Bundle ID — informational only.
	if target.BundleID != "" {
		results = append(results, models.ValidationResult{
			Check:   prefix + " Bundle ID",
			Status:  models.StatusInfo,
			Message: target.BundleID,
		})
	}

	return results
}

// SettingsProblems returns a warning for every problem that makes build settings of target
// unknown. They are not failures, the settings that matter may be set elsewhere.
func SettingsProblems(target models.XcodeTarget) []models.ValidationResult {
	var results []models.ValidationResult
	for _, p := range target.SettingsProblems {
		results = append(results, models.ValidationResult{
			Check:   "Build Settings",
			Status:  models.StatusWarning,
			Message: p,
			Detail:  "The settings from this file are unknown. If a tool such as CocoaPods creates it, run the tool first",
		})
	}
	return results
}

// checkAssociatedDomains validates Universal Link domain registration.
func checkAssociatedDomains(target models.XcodeTarget, link *models.DeepLink, prefix string) []models.ValidationResult {
	var results []models.ValidationResult
	host, port := splitHostPort(link.Host)

	if len(target.AssociatedDomains) == 0 {
		return append(results, models.ValidationResult{
			Check:   prefix + " Associated Domains",
			Status:  models.StatusFail,
			Message: "No associated domains configured",
			Detail:  fmt.Sprintf("Add 'applinks:%s' to your entitlements file", host),
		})
	}

	results = append(results, models.ValidationResult{
		Check:   prefix + " Associated Domains",
		Status:  models.StatusPass,
		Message: fmt.Sprintf("%d domain(s): %s", len(target.AssociatedDomains), strings.Join(target.AssociatedDomains, ", ")),
	})

	// Does an applinks: entry cover this host?
	matched, matchedDomain := domainMatchesHost(target.AssociatedDomains, host, "applinks")
	if matched {
		results = append(results, models.ValidationResult{
			Check:   prefix + " Host Registered",
			Status:  models.StatusPass,
			Message: fmt.Sprintf("'%s' covered by '%s'", host, matchedDomain),
		})
	} else {
		results = append(results, models.ValidationResult{
			Check:   prefix + " Host Registered",
			Status:  models.StatusFail,
			Message: fmt.Sprintf("Host '%s' not found in associated domains", host),
			Detail:  fmt.Sprintf("Add 'applinks:%s' to %s", host, target.EntitlementsPath) + unresolvedNote(target.AssociatedDomains),
		})
	}

	// Common mistake: a port, see Apple's TN3155 "Debugging universal links".
	for _, d := range target.AssociatedDomains {
		withoutPort, ok := applinksWithPort(d)
		if !ok {
			continue
		}
		status := models.StatusFail
		if matched {
			status = models.StatusWarning // another entry covers the link
		}
		results = append(results, models.ValidationResult{
			Check:   prefix + " Domain Format",
			Status:  status,
			Message: fmt.Sprintf("'%s' has no effect, iOS does not allow ports in associated domains", d),
			Detail:  fmt.Sprintf("Change to '%s'", withoutPort),
		})
	}
	if port != "" && port != "443" && (link.Scheme != "http" || port != "80") {
		results = append(results, models.ValidationResult{
			Check:   prefix + " Link Port",
			Status:  models.StatusWarning,
			Message: fmt.Sprintf("Links to port %s may not open the app", port),
			Detail:  "Associated domains cannot declare a port, test this link on a device",
		})
	}

	// Common mistake: bare domain without applinks: prefix.
	for _, d := range target.AssociatedDomains {
		if d == host || d == "https://"+host {
			results = append(results, models.ValidationResult{
				Check:   prefix + " Domain Format",
				Status:  models.StatusFail,
				Message: fmt.Sprintf("'%s' is missing the 'applinks:' prefix", d),
				Detail:  fmt.Sprintf("Change to 'applinks:%s'", host),
			})
		}
	}

	// Informational: webcredentials also present for this host.
	if _, wc := domainMatchesHost(target.AssociatedDomains, host, "webcredentials"); wc != "" {
		results = append(results, models.ValidationResult{
			Check:   prefix + " Web Credentials",
			Status:  models.StatusInfo,
			Message: "webcredentials also configured (Shared Web Credentials / Passkeys)",
		})
	}

	return results
}

// checkURLSchemes validates custom scheme registration via Info.plist.
func checkURLSchemes(target models.XcodeTarget, link *models.DeepLink, prefix string) []models.ValidationResult {
	var results []models.ValidationResult

	if target.InfoPlistPath == "" && !target.GeneratesInfoPlist {
		return append(results, models.ValidationResult{
			Check:   prefix + " Info.plist",
			Status:  models.StatusFail,
			Message: "Info.plist not found — cannot verify URL scheme registration",
			Detail:  "Set INFOPLIST_FILE or GENERATE_INFOPLIST_FILE in build settings",
		})
	}

	if target.InfoPlistError != "" {
		return append(results, models.ValidationResult{
			Check:   prefix + " Info.plist",
			Status:  models.StatusFail,
			Message: fmt.Sprintf("Cannot read %s", target.InfoPlistPath),
			Detail:  target.InfoPlistError + unresolvedNote([]string{target.InfoPlistPath}),
		})
	}

	if target.InfoPlistPath != "" {
		results = append(results, models.ValidationResult{
			Check:   prefix + " Info.plist",
			Status:  models.StatusPass,
			Message: fmt.Sprintf("Found: %s", target.InfoPlistPath),
		})
	} else {
		results = append(results, models.ValidationResult{
			Check:   prefix + " Info.plist",
			Status:  models.StatusInfo,
			Message: "Info.plist generated at build time (GENERATE_INFOPLIST_FILE = YES)",
			Detail:  "URL schemes must be set via INFOPLIST_KEY_CFBundleURLTypes or a separate Info.plist",
		})
	}

	if len(target.URLSchemes) == 0 {
		return append(results, models.ValidationResult{
			Check:   prefix + " URL Types",
			Status:  models.StatusFail,
			Message: "No CFBundleURLTypes found in Info.plist",
			Detail:  fmt.Sprintf("Add '%s' to URL Types in the target's Info settings", link.Scheme),
		})
	}

	allSchemes := collectAllSchemes(target.URLSchemes)
	results = append(results, models.ValidationResult{
		Check:   prefix + " URL Types",
		Status:  models.StatusPass,
		Message: fmt.Sprintf("%d scheme(s): %s", len(allSchemes), strings.Join(allSchemes, ", ")),
	})

	found := false
	for _, s := range allSchemes {
		if strings.EqualFold(s, link.Scheme) {
			found = true
			break
		}
	}
	if found {
		results = append(results, models.ValidationResult{
			Check:   prefix + " Scheme Registered",
			Status:  models.StatusPass,
			Message: fmt.Sprintf("Scheme '%s://' is registered", link.Scheme),
		})
	} else {
		results = append(results, models.ValidationResult{
			Check:   prefix + " Scheme Registered",
			Status:  models.StatusFail,
			Message: fmt.Sprintf("Scheme '%s://' is NOT registered", link.Scheme),
			Detail:  fmt.Sprintf("Add '%s' to CFBundleURLSchemes in Info.plist", link.Scheme) + unresolvedNote(allSchemes),
		})
	}

	return results
}

func detectPlatform(path string) (string, error) {
	path = filepath.Clean(path) // "App.xcodeproj/" from shell completion
	if strings.HasSuffix(path, ".xcodeproj") {
		return "ios", nil
	}

	entries, err := readDirNames(path)
	if err != nil {
		return "", fmt.Errorf("cannot read %q: %w", path, err)
	}

	androidFiles := map[string]bool{
		"AndroidManifest.xml": true,
		"build.gradle":        true,
		"build.gradle.kts":    true,
		"settings.gradle":     true,
		"settings.gradle.kts": true,
	}

	// The directory itself plus one level deeper.
	names := entries
	for _, e := range entries {
		sub, err := readDirNames(filepath.Join(path, e))
		if err != nil {
			continue
		}
		names = append(names, sub...)
	}

	// iOS wins in cross-platform repos (React Native, Flutter) that hold both
	// ios/ and android/, because it is the only supported platform.
	android := false
	for _, n := range names {
		if strings.HasSuffix(n, ".xcodeproj") {
			return "ios", nil
		}
		android = android || androidFiles[n]
	}
	if android {
		return "android", nil
	}

	return "", fmt.Errorf(
		"could not detect platform in %q\n"+
			"Point to an .xcodeproj or a directory containing one",
		path,
	)
}

func readDirNames(path string) ([]string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, nil
}

// domainMatchesHost reports whether host is covered by any entry in domains
// with the given service prefix ("applinks" or "webcredentials").
// Handles exact match and wildcard (*.) entries. iOS ignores entries with a port,
// so they never match.
// Strips ?mode=developer suffixes added by Xcode Managed Capabilities.
func domainMatchesHost(domains []string, host, prefix string) (bool, string) {
	for _, d := range domains {
		pfx := prefix + ":"
		if !strings.HasPrefix(d, pfx) {
			continue
		}
		pattern := strings.TrimPrefix(d, pfx)
		pattern = strings.SplitN(pattern, "?", 2)[0] // strip ?mode=developer

		if pattern == host {
			return true, d
		}
		if strings.HasPrefix(pattern, "*.") {
			base := strings.TrimPrefix(pattern, "*.")
			if strings.HasSuffix(host, "."+base) {
				return true, d
			}
		}
	}
	return false, ""
}

// AASAHosts returns the hosts whose AASA files iOS uses for target and a link to host.
// The file of an exact domain comes first, a file of a wildcard one is used when the
// previous files have no matching rule. The file for "applinks:*.example.com" is served
// by example.com. The order of the entitlements does not matter.
//
// The port is dropped: associated domains have none, iOS always uses 443. A host that
// the target does not cover is returned as is.
func AASAHosts(target models.XcodeTarget, host string) []string {
	hostname, port := splitHostPort(host)
	host = strings.TrimSuffix(host, ":"+port)

	var hosts []string
	for _, d := range target.AssociatedDomains {
		if matched, _ := domainMatchesHost([]string{d}, hostname, "applinks"); !matched {
			continue
		}
		pattern, _, _ := strings.Cut(strings.TrimPrefix(d, "applinks:"), "?")
		if h := strings.TrimPrefix(pattern, "*."); !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		return []string{host}
	}
	// All of them are suffixes of host, so a longer one is more specific.
	slices.SortFunc(hosts, func(a, b string) int { return len(b) - len(a) })
	return hosts
}

// UsesCDN reports whether iOS loads the AASA files for target and a link to host from
// Apple's CDN. Entries with "?mode=developer" or "?mode=managed" load them directly.
func UsesCDN(target models.XcodeTarget, host string) bool {
	hostname, _ := splitHostPort(host)
	covered := false
	for _, d := range target.AssociatedDomains {
		if matched, _ := domainMatchesHost([]string{d}, hostname, "applinks"); !matched {
			continue
		}
		if !strings.Contains(d, "?mode=") {
			return true
		}
		covered = true
	}
	return !covered
}

// applinksWithPort returns an "applinks:host:port" entry without its port, or false
// for any other entry.
func applinksWithPort(domain string) (string, bool) {
	entry, ok := strings.CutPrefix(domain, "applinks:")
	if !ok {
		return "", false
	}
	host, query, hasQuery := strings.Cut(entry, "?")
	host, port := splitHostPort(host)
	if port == "" {
		return "", false
	}
	if hasQuery {
		host += "?" + query
	}
	return "applinks:" + host, true
}

// splitHostPort splits "host[:port]", defaulting to an empty port.
func splitHostPort(hostport string) (host, port string) {
	u := url.URL{Host: hostport}
	return u.Hostname(), u.Port()
}

// unresolvedNote explains a mismatch that may come from unknown build variables.
func unresolvedNote(values []string) string {
	for _, v := range values {
		if strings.Contains(v, "$(") || strings.Contains(v, "${") {
			return fmt.Sprintf(" (could not resolve %q, its real value may differ)", v)
		}
	}
	return ""
}

func collectAllSchemes(urlSchemes []models.URLScheme) []string {
	var all []string
	for _, us := range urlSchemes {
		all = append(all, us.Schemes...)
	}
	return all
}

func targetsWithScheme(targets []models.XcodeTarget, scheme string) []string {
	var names []string
	for _, t := range targets {
		if slices.ContainsFunc(collectAllSchemes(t.URLSchemes), func(s string) bool {
			return strings.EqualFold(s, scheme)
		}) {
			names = append(names, t.Name)
		}
	}
	return names
}
