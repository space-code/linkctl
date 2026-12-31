package debug

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/space-code/linkctl/internal/appcheck"
	"github.com/space-code/linkctl/internal/models"
	"github.com/space-code/linkctl/internal/pbxproj"
	"github.com/space-code/linkctl/internal/validator"
)

// maxRequests limits the number of domains checked at the same time.
const maxRequests = 8

// ProjectReport is the output of `linkctl debug` without a link.
type ProjectReport struct {
	Project string         `json:"project"`
	Targets []TargetReport `json:"targets"`
	OK      bool           `json:"ok"`
}

// TargetReport has the domains and custom schemes that a target registers.
type TargetReport struct {
	Name     string                    `json:"name"`
	BundleID string                    `json:"bundle_id,omitempty"`
	Schemes  []string                  `json:"url_schemes,omitempty"`
	Checks   []models.ValidationResult `json:"checks,omitempty"`
	Domains  []DomainReport            `json:"domains,omitempty"`
	// WebCredentials are the domains that share passwords and passkeys with the target.
	WebCredentials []DomainReport `json:"webcredentials,omitempty"`
}

// DomainReport tells whether a domain works for a target: whether its links can open the
// target, or whether it shares credentials with it.
type DomainReport struct {
	Domain   string                    `json:"domain"` // as registered, "*.example.com" for a wildcard
	Host     string                    `json:"host"`   // serves the AASA file
	Opens    []string                  `json:"opens,omitempty"`
	Excluded []string                  `json:"excluded,omitempty"`
	Checks   []models.ValidationResult `json:"checks"`
	OK       bool                      `json:"ok"`

	excludesRest bool // see validator.AppRuleSet
}

// RunProject checks all domains and schemes that the project registers. A nil transport
// means http.DefaultTransport.
func RunProject(opts Options, transport http.RoundTripper) (*ProjectReport, error) {
	path, targets, err := appcheck.ProjectTargets(opts.Project, opts.Target, pbxproj.Options{Configuration: opts.Configuration, UseXcodebuild: opts.UseXcodebuild})
	if err != nil {
		return nil, err
	}
	report := checkProject(targets, transport)
	report.Project = path
	return report, nil
}

func checkProject(targets []models.XcodeTarget, transport http.RoundTripper) *ProjectReport {
	domains := make([][]appcheck.LinkDomain, len(targets))
	credentials := make([][]appcheck.LinkDomain, len(targets))
	report := &ProjectReport{Targets: make([]TargetReport, len(targets)), OK: true}
	var hosts, cdnHosts []string
	schemeOwners := map[string][]string{}
	registered, broken := false, false

	for i, target := range targets {
		links, shared, problems := appcheck.Domains(target)
		domains[i], credentials[i] = links, shared
		schemes, schemeProblems := appcheck.Schemes(target)
		report.Targets[i] = TargetReport{
			Name: target.Name, BundleID: target.BundleID, Schemes: schemes,
			Checks: slices.Concat(appcheck.SettingsProblems(target), problems, schemeProblems),
		}
		for _, d := range slices.Concat(links, shared) {
			hosts = append(hosts, d.Host)
			if d.UsesCDN {
				cdnHosts = append(cdnHosts, d.Host)
			}
		}
		for _, s := range schemes {
			if key := strings.ToLower(s); !slices.Contains(schemeOwners[key], target.Name) {
				schemeOwners[key] = append(schemeOwners[key], target.Name)
			}
		}
		broken = broken || hasFailures(report.Targets[i].Checks)
		registered = registered || len(links) > 0 || len(shared) > 0 || len(schemes) > 0
	}

	var servers, copies map[string]*validator.Result
	var wg sync.WaitGroup
	wg.Go(func() {
		servers = checkHosts(hosts, func(host string) *validator.Result { return checkServer(host, transport) })
	})
	wg.Go(func() {
		copies = checkHosts(cdnHosts, func(host string) *validator.Result { return validator.CheckCDN(host, transport) })
	})
	wg.Wait()

	for i, target := range targets {
		t := &report.Targets[i]
		if len(t.Schemes) > 0 {
			t.Checks = append(t.Checks, models.ValidationResult{
				Check: "URL Schemes", Status: models.StatusPass, Message: strings.Join(t.Schemes, ", "),
			})
		}
		for _, s := range t.Schemes {
			if owners := schemeOwners[strings.ToLower(s)]; len(owners) > 1 {
				t.Checks = append(t.Checks, models.ValidationResult{
					Check:   "Scheme Conflict",
					Status:  models.StatusWarning,
					Message: fmt.Sprintf("Scheme '%s' is registered in multiple targets: %s", s, strings.Join(owners, ", ")),
					Detail:  "If these apps are installed together, any of them may open the link",
				})
			}
		}
		if len(t.Schemes) == 0 && len(domains[i]) == 0 && len(credentials[i]) == 0 && !hasFailures(t.Checks) {
			result := nothingToCheck(target)
			if !registered && !broken {
				result.Status = models.StatusFail // otherwise CI would pass without checking anything
			}
			t.Checks = append(t.Checks, result)
		}

		cdnCopy := func(d appcheck.LinkDomain) *validator.Result {
			if !d.UsesCDN {
				return nil
			}
			return copies[d.Host]
		}
		for _, d := range domains[i] {
			t.Domains = append(t.Domains, checkDomain(target, d, servers[d.Host], cdnCopy(d)))
		}
		excuseCovered(t.Domains, domains[i])
		for _, d := range credentials[i] {
			// A failure stays one when a wildcard covers the domain: unlike for links, it is
			// not known whether iOS uses the file of the wildcard then.
			t.WebCredentials = append(t.WebCredentials, checkCredentials(target, d, servers[d.Host], cdnCopy(d)))
		}

		report.OK = report.OK && !hasFailures(t.Checks) &&
			!slices.ContainsFunc(slices.Concat(t.Domains, t.WebCredentials), func(d DomainReport) bool { return !d.OK })
	}
	report.OK = report.OK && registered
	return report
}

// nothingToCheck explains why target has neither domains nor schemes to check.
func nothingToCheck(target models.XcodeTarget) models.ValidationResult {
	result := models.ValidationResult{
		Check: "Deep Links", Status: models.StatusInfo, Message: "The target registers no domains or custom schemes",
	}
	if len(target.AssociatedDomains) > 0 {
		result.Message = "No associated domain of the target was checked: " + summarize(target.AssociatedDomains)
		result.Detail = "Only 'applinks' and 'webcredentials' domains with a known value are checked"
	}
	return result
}

// checkServer checks the AASA file on host. A host that is not valid in a URL is
// reported like a file that cannot be loaded.
func checkServer(host string, transport http.RoundTripper) *validator.Result {
	result, err := validator.ValidateDeepLink("https://"+host+"/", transport)
	if err != nil {
		return &validator.Result{Domain: host, Issues: []validator.Issue{{Level: "error", Message: err.Error()}}}
	}
	return result
}

// checkHosts runs check once for every host, several at a time.
func checkHosts(hosts []string, check func(host string) *validator.Result) map[string]*validator.Result {
	hosts = slices.Compact(slices.Sorted(slices.Values(hosts)))
	results := make([]*validator.Result, len(hosts))
	slots := make(chan struct{}, maxRequests)
	var wg sync.WaitGroup
	for i, host := range hosts {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i] = check(host)
		})
	}
	wg.Wait()

	byHost := make(map[string]*validator.Result, len(hosts))
	for i, host := range hosts {
		byHost[host] = results[i]
	}
	return byHost
}

// checkDomain checks that links to domain can open target. cdn is nil when iOS does not
// use Apple's CDN for the domain.
func checkDomain(target models.XcodeTarget, domain appcheck.LinkDomain, server, cdn *validator.Result) DomainReport {
	report := DomainReport{Domain: strings.Join(domain.Entries, ", "), Host: domain.Host}
	add := func(check string, status models.Status, message, detail string) {
		report.Checks = append(report.Checks, models.ValidationResult{Check: check, Status: status, Message: message, Detail: detail})
	}
	report.Checks = fileChecks(server.Issues)

	var rules validator.AppRuleSet
	var appIDs []string
	if len(server.AppIDs) > 0 {
		var result models.ValidationResult
		result, appIDs = matchApp(target, domain.Host, "applinks.details", server.AppIDs)
		result.Check = "App ID"
		report.Checks = append(report.Checks, result)

		if len(appIDs) > 0 {
			rules = rulesFor(server, appIDs)
			report.Opens, report.Excluded, report.excludesRest = rules.Opens, rules.Excluded, rules.ExcludesRest
			switch {
			case len(rules.Opens) > 0:
				detail := ""
				if len(rules.Excluded) > 0 {
					detail = "Excluded: " + summarize(rules.Excluded)
				}
				add("Rules", models.StatusPass, "These links open the app: "+summarize(rules.Opens), detail)
			case rules.Defined:
				add("Rules", models.StatusFail, "No rule lets a link open the app", "Add a rule to 'components' of the app")
			default:
				add("Rules", models.StatusWarning, "The app has no 'components' or 'paths'", "Add the rules to say which links open the app")
			}
		}
	}

	report.OK = !hasFailures(report.Checks)
	switch {
	case cdn != nil && !resolved(target.BundleID): // reported above, the copy cannot be compared either
	case cdn != nil:
		if result := compareDomainWithCDN(target, report.OK, appIDs, &rules, cdn); result != nil {
			report.Checks = append(report.Checks, *result)
		}
	case !domain.UsesCDN && server.RedirectedTo != "":
		result := redirectFailure(server)
		report.Checks = append(report.Checks, result)
		report.OK = false
	}
	return report
}

// fileChecks turns the problems of an AASA file into checks.
func fileChecks(issues []validator.Issue) []models.ValidationResult {
	var checks []models.ValidationResult
	for _, issue := range issues {
		switch issue.Level {
		case "error":
			checks = append(checks, models.ValidationResult{Check: "AASA", Status: models.StatusFail, Message: issue.Message})
		case "warning":
			checks = append(checks, models.ValidationResult{Check: "AASA", Status: models.StatusWarning, Message: issue.Message})
		}
	}
	return checks
}

// checkCredentials checks that domain shares passwords and passkeys with target. The
// "applinks" section of the file does not matter for that. cdn is as in checkDomain.
func checkCredentials(target models.XcodeTarget, domain appcheck.LinkDomain, server, cdn *validator.Result) DomainReport {
	report := DomainReport{Domain: strings.Join(domain.Entries, ", "), Host: domain.Host}
	report.Checks = fileChecks(server.FileIssues())
	var appIDs []string
	if !hasFailures(report.Checks) {
		var result models.ValidationResult
		result, appIDs = matchCredentials(target, "AASA on "+domain.Host, domain.Host, server)
		report.Checks = append(report.Checks, result)
	}
	report.OK = !hasFailures(report.Checks)

	switch {
	case cdn != nil && !resolved(target.BundleID): // as in checkDomain
	case cdn != nil && !cdnAnswered(cdn):
		report.Checks = append(report.Checks, *cdnSkipped(cdn))
	case cdn != nil:
		if result := compareCredentialsWithCDN(target, report.OK, appIDs, cdn); result != nil {
			report.Checks = append(report.Checks, *result)
		}
	case !domain.UsesCDN && server.RedirectedTo != "":
		report.Checks = append(report.Checks, redirectFailure(server))
		report.OK = false
	}
	return report
}

// matchCredentials checks that file, which was loaded, lists target in "webcredentials".
// It also returns the IDs that stand for the target.
func matchCredentials(target models.XcodeTarget, name, host string, file *validator.Result) (models.ValidationResult, []string) {
	const section = "webcredentials.apps"
	if len(file.WebCredentials) == 0 {
		want, _ := expectedAppID(target)
		return models.ValidationResult{
			Check:   "App ID",
			Status:  models.StatusFail,
			Message: fmt.Sprintf("%s lists no apps in '%s'", name, section),
			Detail:  fmt.Sprintf("Add '%s' to it", want),
		}, nil
	}
	result, appIDs := matchApp(target, host, section, file.WebCredentials)
	result.Check = "App ID"
	return result, appIDs
}

// compareCredentialsWithCDN compares the result for the server with the copy on Apple's
// CDN. It returns nil when there is nothing to add.
func compareCredentialsWithCDN(target models.XcodeTarget, works bool, appIDs []string, cdn *validator.Result) *models.ValidationResult {
	problem := ""
	var copied []string
	if checks := fileChecks(cdn.FileIssues()); hasFailures(checks) {
		problem = "There is no usable copy: " + firstError(cdn)
	} else {
		var match models.ValidationResult
		if match, copied = matchCredentials(target, "The copy", "Apple CDN", cdn); len(copied) == 0 {
			problem = match.Message
		}
	}

	result := &models.ValidationResult{Check: "Apple CDN", Status: models.StatusWarning}
	switch {
	case !works && problem != "":
		return nil // the problem is already reported for the server
	case !works:
		result.Message = "Devices load AASA from Apple CDN, which still lists the app"
		result.Detail = "This stops when Apple updates its copy, within 24 hours"
	case problem != "":
		result.Message = "Devices load AASA from Apple CDN, which does not list the app yet"
		result.Detail = problem + ". Apple updates its copy within 24 hours"
	case !shareAppID(appIDs, copied):
		return otherAppID(appIDs, copied)
	default:
		result.Status = models.StatusPass
		result.Message = "Devices load AASA from Apple CDN, it lists the app too"
	}
	return result
}

// rulesFor returns the rules of the first of appIDs that has an opening one. The app may
// be listed under several IDs when its team is unknown.
func rulesFor(file *validator.Result, appIDs []string) validator.AppRuleSet {
	for _, id := range appIDs {
		if rules := file.RulesFor(id); len(rules.Opens) > 0 {
			return rules
		}
	}
	return file.RulesFor(appIDs[0])
}

// compareDomainWithCDN compares the rules for target on the server with those in the copy
// on Apple's CDN. It returns nil when there is nothing to add.
func compareDomainWithCDN(target models.XcodeTarget, works bool, serverIDs []string, rules *validator.AppRuleSet, cdn *validator.Result) *models.ValidationResult {
	result := &models.ValidationResult{Check: "Apple CDN", Status: models.StatusWarning}
	if !cdnAnswered(cdn) {
		return cdnSkipped(cdn)
	}

	match, appIDs := matchApp(target, "Apple CDN", "applinks.details", cdn.AppIDs)
	var copied validator.AppRuleSet
	if len(appIDs) > 0 {
		copied = rulesFor(cdn, appIDs)
	}
	copyWorks := cdn.Valid && len(appIDs) > 0 && (len(copied.Opens) > 0 || !copied.Defined)

	switch {
	case !works && !copyWorks:
		return nil // the problem is already reported for the server
	case !works:
		result.Message = "Devices load AASA from Apple CDN, where links still open the app"
		result.Detail = "This stops when Apple updates its copy, within 24 hours"
	case !copyWorks:
		reason := match.Message
		if !cdn.Valid {
			reason = "There is no usable copy: " + firstError(cdn)
		} else if len(appIDs) > 0 {
			reason = "No rule there lets a link open the app"
		}
		result.Message = "Devices load AASA from Apple CDN, where links do not open the app yet"
		result.Detail = reason + ". Apple updates its copy within 24 hours"
	case !shareAppID(serverIDs, appIDs):
		return otherAppID(serverIDs, appIDs)
	case !rules.Equal(&copied):
		result.Message = "Devices load AASA from Apple CDN, which still has other rules for the app"
		difference := "These links open the app there: " + summarize(copied.Opens)
		if slices.Equal(rules.Opens, copied.Opens) && slices.Equal(rules.Excluded, copied.Excluded) {
			difference = "The order or the options of the rules differ"
		} else if len(copied.Opens) == 0 {
			difference = "The app has no 'components' or 'paths' there"
		}
		result.Detail = difference + ". Apple updates its copy within 24 hours"
	default:
		result.Status = models.StatusPass
		result.Message = "Devices load AASA from Apple CDN, it has the same rules for the app"
	}
	return result
}

// excuseCovered turns the failures of an exact domain into warnings when a working
// wildcard covers it, because iOS uses the rules of the wildcard then. It does not when
// the file of the exact domain excludes all links.
func excuseCovered(reports []DomainReport, domains []appcheck.LinkDomain) {
	for i := range reports {
		if reports[i].OK || reports[i].excludesRest {
			continue
		}
		for j := range domains {
			if j == i || !reports[j].OK || !domains[j].Covers(domains[i].Host) {
				continue
			}
			for k := range reports[i].Checks {
				if c := &reports[i].Checks[k]; c.Status == models.StatusFail {
					c.Status = models.StatusWarning
					c.Detail = fmt.Sprintf("iOS uses the rules from %s for this domain", domains[j].Host)
				}
			}
			reports[i].OK = true
			break
		}
	}
}

func hasFailures(checks []models.ValidationResult) bool {
	return slices.ContainsFunc(checks, func(c models.ValidationResult) bool { return c.Status == models.StatusFail })
}
