package appcheck

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/space-code/linkctl/internal/models"
	"github.com/space-code/linkctl/internal/pbxproj"
)

// LinkDomain is a host whose AASA file a target uses for a service, such as universal links.
type LinkDomain struct {
	Host string
	// Entries are the domains that use the file, "example.com" or "*.example.com".
	Entries []string
	// UsesCDN is false when all entries have an alternate mode, see UsesCDN.
	UsesCDN bool
}

// Covers reports whether a wildcard entry of the domain covers host.
func (d *LinkDomain) Covers(host string) bool {
	return slices.Contains(d.Entries, "*."+d.Host) && strings.HasSuffix(host, "."+d.Host)
}

// ProjectTargets returns the path of the project file and its targets to check, chosen
// as in CheckApp.
func ProjectTargets(projectPath, targetFilter, configuration string) (string, []models.XcodeTarget, error) {
	platform, err := detectPlatform(projectPath)
	if err != nil {
		return "", nil, err
	}
	if platform == "android" {
		return "", nil, ErrAndroidNotSupported
	}
	proj, err := pbxproj.ParseXcodeProject(projectPath, configuration)
	if err != nil {
		return "", nil, err
	}
	if len(proj.Targets) == 0 {
		return "", nil, errors.New("no targets found in the Xcode project")
	}
	targets, notFound := selectTargets(proj.Targets, targetFilter)
	if notFound != nil {
		return "", nil, fmt.Errorf("%s. %s", notFound.Message, notFound.Detail)
	}
	return proj.Path, targets, nil
}

// services are the prefixes of associated domains, see Apple's description of the
// com.apple.developer.associated-domains entitlement. "authsrv" is for single sign-on
// extensions and is not described there.
var services = []string{"applinks", "webcredentials", "activitycontinuation", "appclips", "authsrv"}

// Domains returns the domains that target registers for universal links ("applinks") and
// for shared passwords and passkeys ("webcredentials"), and the problems of entries that
// iOS cannot use. Entries of other services are left out.
func Domains(target models.XcodeTarget) (links, credentials []LinkDomain, problems []models.ValidationResult) {
	problem := func(status models.Status, message, detail string) {
		problems = append(problems, models.ValidationResult{
			Check: "Associated Domains", Status: status, Message: message, Detail: detail,
		})
	}

	if target.EntitlementsError != "" {
		problem(models.StatusFail, "Cannot read "+target.EntitlementsPath,
			target.EntitlementsError+unresolvedNote([]string{target.EntitlementsPath}))
	}

	for _, entry := range target.AssociatedDomains {
		service, value, _ := strings.Cut(entry, ":")
		domains := &links
		if service == "webcredentials" {
			domains = &credentials
		} else if service != "applinks" {
			if !slices.Contains(services, service) {
				problem(models.StatusFail, fmt.Sprintf("'%s' does not start with a known service", entry),
					"For universal links use 'applinks:<domain>'")
			}
			continue
		}

		pattern, query, _ := strings.Cut(value, "?")
		host := strings.TrimPrefix(pattern, "*.")
		if withoutPort, ok := applinksWithPort("applinks:" + value); ok {
			problem(models.StatusFail, fmt.Sprintf("'%s' has no effect, iOS does not allow ports in associated domains", entry),
				fmt.Sprintf("Change to '%s:%s'", service, strings.TrimPrefix(withoutPort, "applinks:")))
			continue
		}
		if note := unresolvedNote([]string{value}); note != "" {
			problem(models.StatusWarning, fmt.Sprintf("'%s' was not checked", entry), "Its value is unknown"+note)
			continue
		}
		if host == "" || strings.ContainsAny(host, "/*:@# ") {
			problem(models.StatusFail, fmt.Sprintf("'%s' is not a valid domain", entry),
				fmt.Sprintf("Use '%[1]s:example.com' or '%[1]s:*.example.com', without a scheme, a path or a trailing slash", service))
			continue
		}

		i := slices.IndexFunc(*domains, func(d LinkDomain) bool { return d.Host == host })
		if i < 0 {
			i = len(*domains)
			*domains = append(*domains, LinkDomain{Host: host})
		}
		d := &(*domains)[i]
		if !slices.Contains(d.Entries, pattern) {
			d.Entries = append(d.Entries, pattern)
		}
		d.UsesCDN = d.UsesCDN || !strings.HasPrefix(query, "mode=")
	}
	return links, credentials, problems
}

// Schemes returns the custom schemes that target registers, and the problems found.
func Schemes(target models.XcodeTarget) ([]string, []models.ValidationResult) {
	if target.InfoPlistError != "" {
		return nil, []models.ValidationResult{{
			Check:   "Info.plist",
			Status:  models.StatusFail,
			Message: "Cannot read " + target.InfoPlistPath,
			Detail:  target.InfoPlistError + unresolvedNote([]string{target.InfoPlistPath}),
		}}
	}
	schemes := collectAllSchemes(target.URLSchemes)
	var problems []models.ValidationResult
	for _, s := range schemes {
		if note := unresolvedNote([]string{s}); note != "" {
			problems = append(problems, models.ValidationResult{
				Check:   "URL Schemes",
				Status:  models.StatusWarning,
				Message: fmt.Sprintf("The scheme '%s' is unknown", s),
				Detail:  "Check the build settings of the target" + note,
			})
		}
	}
	return schemes, problems
}
