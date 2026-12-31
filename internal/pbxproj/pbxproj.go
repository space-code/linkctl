package pbxproj

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bitrise-io/go-xcode/plistutil"
	"github.com/bitrise-io/go-xcode/xcodeproject/serialized"
	"github.com/bitrise-io/go-xcode/xcodeproject/xcodeproj"
	"github.com/space-code/linkctl/internal/models"
)

// Options tell how to read the build settings of a project.
type Options struct {
	Configuration string // the default one of every target if empty
	// UseXcodebuild reads the settings with xcodebuild, which requires Xcode and may
	// download the Swift packages of the project.
	UseXcodebuild bool
}

func ParseXcodeProject(projectPath string, opts Options) (*models.XcodeProject, error) {
	xcprojPath, err := resolveXcodeprojDir(projectPath)
	if err != nil {
		return nil, err
	}
	proj, err := xcodeproj.Open(xcprojPath)
	if err != nil {
		return nil, fmt.Errorf("cannot open %q: %w", xcprojPath, err)
	}

	if err := checkConfigurationExists(proj, opts.Configuration); err != nil {
		return nil, err
	}

	result := &models.XcodeProject{
		Path: filepath.Join(xcprojPath, "project.pbxproj"),
	}

	xcodebuild := xcodebuildSettings{project: proj.Path}
	for _, target := range proj.Proj.Targets {
		if target.Type != xcodeproj.NativeTargetType {
			continue
		}

		if isTestTarget(target.ProductType) {
			continue
		}

		var settings serialized.Object
		var problems []string
		if configuration := configurationName(proj, target, opts.Configuration); opts.UseXcodebuild {
			if settings, err = xcodebuild.of(target, configuration); err != nil {
				return nil, err
			}
		} else {
			settings, problems = targetSettings(proj, target, configuration)
		}
		result.Targets = append(result.Targets, parseTarget(proj, target, settings, problems))
	}

	return result, nil
}

// checkConfigurationExists rejects unknown configuration names. xcodebuild
// silently uses the default configuration for them, which would produce a report
// about settings the user did not ask for.
func checkConfigurationExists(proj xcodeproj.XcodeProj, name string) error {
	if name == "" {
		return nil
	}

	configs := proj.Proj.BuildConfigurationList.BuildConfigurations
	for _, target := range proj.Proj.Targets {
		configs = append(configs, target.BuildConfigurationList.BuildConfigurations...)
	}

	var available []string
	for _, cfg := range configs {
		if cfg.Name == name {
			return nil
		}
		if !slices.Contains(available, cfg.Name) {
			available = append(available, cfg.Name)
		}
	}
	return fmt.Errorf("configuration %q not found in project, available: %s", name, strings.Join(available, ", "))
}

// findConfiguration returns the configuration with the given name, falling back
// to the list's default one and then to the first one, or nil for an empty list.
func findConfiguration(list xcodeproj.ConfigurationList, name string) *xcodeproj.BuildConfiguration {
	for _, candidate := range []string{name, list.DefaultConfigurationName} {
		for i := range list.BuildConfigurations {
			if list.BuildConfigurations[i].Name == candidate {
				return &list.BuildConfigurations[i]
			}
		}
	}
	if len(list.BuildConfigurations) > 0 {
		return &list.BuildConfigurations[0]
	}
	return nil
}

func isTestTarget(productType string) bool {
	switch productType {
	case "com.apple.product-type.bundle.unit-test",
		"com.apple.product-type.bundle.ui-testing":
		return true
	}
	return false
}

func parseTarget(proj xcodeproj.XcodeProj, target xcodeproj.Target, settings serialized.Object, problems []string) models.XcodeTarget {
	projectRoot := sourceRoot(proj)

	t := models.XcodeTarget{
		Name:               target.Name,
		ProductType:        target.ProductType,
		BundleID:           setting(settings, "PRODUCT_BUNDLE_IDENTIFIER"),
		TeamID:             setting(settings, "DEVELOPMENT_TEAM"),
		GeneratesInfoPlist: strings.EqualFold(setting(settings, "GENERATE_INFOPLIST_FILE"), "yes"),
		WatchOS:            setting(settings, "PLATFORM_NAME") == "watchos",
		SettingsProblems:   problems,
	}

	if path := setting(settings, "CODE_SIGN_ENTITLEMENTS"); path != "" {
		abs := absolutePath(path, projectRoot)
		t.EntitlementsPath = displayPath(abs, projectRoot)

		domains, err := parseEntitlements(abs)
		if err != nil {
			t.EntitlementsError = err.Error()
		}
		for _, d := range domains {
			t.AssociatedDomains = append(t.AssociatedDomains, expandVars(d, settings))
		}
	}

	if path := setting(settings, "INFOPLIST_FILE"); path != "" {
		abs := absolutePath(path, projectRoot)
		t.InfoPlistPath = displayPath(abs, projectRoot)

		schemes, bundleID, err := parseInfoPlist(abs)
		if err != nil {
			t.InfoPlistError = err.Error()
		}
		for _, us := range schemes {
			for i := range us.Schemes {
				us.Schemes[i] = expandVars(us.Schemes[i], settings)
			}
			t.URLSchemes = append(t.URLSchemes, us)
		}
		if t.BundleID == "" {
			t.BundleID = expandVars(bundleID, settings)
			if strings.HasPrefix(t.BundleID, "$") { // e.g. $(PRODUCT_BUNDLE_IDENTIFIER), which is not set
				t.BundleID = ""
			}
		}
	}

	return t
}

// setting returns the value of a build setting, or "".
func setting(settings serialized.Object, key string) string {
	value, _ := settings[key].(string)
	return value
}

var (
	buildVar        = regexp.MustCompile(`\$[({]([^$(){}:]+)(?::([^$(){}]*))?[)}]`)
	notRFC1034Chars = regexp.MustCompile(`^[0-9]|[^a-zA-Z0-9-]`)
	notC99Chars     = regexp.MustCompile(`^[0-9]|[^\pL\pN_]`)
	notASCIIChars   = regexp.MustCompile(`^[0-9]|[^a-zA-Z0-9_]`)
)

// expandVars replaces $(VAR) and ${VAR} in the text of a file with build settings. Variables
// without a value are left as is, so that callers can show them to the user.
func expandVars(s string, settings serialized.Object) string {
	return expand(s, func(name string) (string, bool) {
		if _, ok := settings[name]; !ok && xcodeSettings[name] {
			return "$(" + name + ")", true
		}
		value, ok := settings[name].(string)
		return value, ok
	})
}

// expand replaces $(VAR) and ${VAR} with the values that lookup returns. A variable is left
// as is when lookup returns false, or when a modifier cannot be applied to its value.
func expand(s string, lookup func(name string) (string, bool)) string {
	// Variables may be nested, as in $(A_$(B)). The inner ones are replaced first.
	for range 10 {
		next := buildVar.ReplaceAllStringFunc(s, func(match string) string {
			m := buildVar.FindStringSubmatch(match)
			value, known := lookup(m[1])
			if m[2] != "" {
				if buildVar.MatchString(value) {
					return match // modifiers apply to the final value, which is unknown
				}
				for modifier := range strings.SplitSeq(m[2], ":") {
					if fallback, ok := strings.CutPrefix(modifier, "default="); ok {
						if value == "" {
							value, known = fallback, true
						}
						continue
					}
					var ok bool
					if value, ok = applyModifier(value, modifier); !ok {
						return match // a wrong guess is worse than an unresolved variable
					}
				}
			}
			if !known {
				return match
			}
			return value
		})
		if next == s {
			break
		}
		s = next
	}
	return s
}

// applyModifier returns false for an unknown modifier.
func applyModifier(value, modifier string) (string, bool) {
	dir, file := path.Split(value) // dir ends with a slash, as in Xcode
	switch modifier {
	case "rfc1034identifier":
		return notRFC1034Chars.ReplaceAllString(value, "-"), true
	case "c99extidentifier":
		return notC99Chars.ReplaceAllString(value, "_"), true
	case "identifier":
		return notASCIIChars.ReplaceAllString(value, "_"), true
	case "lower":
		return strings.ToLower(value), true
	case "upper":
		return strings.ToUpper(value), true
	case "dir":
		if dir == "" && file != "" {
			dir = "./"
		}
		return dir, true
	case "file":
		return file, true
	case "base":
		return strings.TrimSuffix(file, path.Ext(file)), true
	case "suffix":
		return path.Ext(file), true
	}
	return "", false
}

func absolutePath(path, projectRoot string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(projectRoot, path)
}

// displayPath shortens abs to a project-relative path when possible.
func displayPath(abs, projectRoot string) string {
	if rel, err := filepath.Rel(projectRoot, abs); err == nil {
		return rel
	}
	return abs
}

func resolveXcodeprojDir(startPath string) (string, error) {
	startPath = filepath.Clean(startPath) // "App.xcodeproj/" from shell completion
	if strings.HasSuffix(startPath, ".xcodeproj") {
		if _, err := os.Stat(filepath.Join(startPath, "project.pbxproj")); err == nil {
			return startPath, nil
		}
	}

	entries, err := os.ReadDir(startPath)
	if err != nil {
		return "", fmt.Errorf("cannot read %q: %w", startPath, err)
	}

	// Direct child .xcodeproj.
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".xcodeproj") {
			c := filepath.Join(startPath, e.Name())
			if _, err := os.Stat(filepath.Join(c, "project.pbxproj")); err == nil {
				return c, nil
			}
		}
	}

	// One level deeper (monorepo layout: repo/ios/MyApp.xcodeproj).
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sub, _ := os.ReadDir(filepath.Join(startPath, e.Name()))
		for _, se := range sub {
			if strings.HasSuffix(se.Name(), ".xcodeproj") {
				c := filepath.Join(startPath, e.Name(), se.Name())
				if _, err := os.Stat(filepath.Join(c, "project.pbxproj")); err == nil {
					return c, nil
				}
			}
		}
	}

	return "", fmt.Errorf("no .xcodeproj found in %q", startPath)
}

// parseEntitlements reads a .entitlements plist and returns the values of
// com.apple.developer.associated-domains.
//
// Returns (nil, nil) when the key is absent — not every target uses Universal
// Links, and absence is normal for custom-scheme-only apps.
func parseEntitlements(path string) ([]string, error) {
	data, err := plistutil.NewPlistDataFromFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read entitlements %q: %w", path, err)
	}

	domains, ok := data.GetStringArray("com.apple.developer.associated-domains")
	if !ok {
		return nil, nil // key absent — not an error
	}
	return domains, nil
}

// parseInfoPlist reads an Info.plist and returns URL schemes + bundle ID.
// Build variables in them are not expanded.
func parseInfoPlist(path string) ([]models.URLScheme, string, error) {
	data, err := plistutil.NewPlistDataFromFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("cannot read Info.plist %q: %w", path, err)
	}

	bundleID, _ := data.GetString("CFBundleIdentifier")
	schemes := parseURLTypes(data)
	return schemes, bundleID, nil
}

// parseURLTypes extracts CFBundleURLTypes entries from parsed plist data.
func parseURLTypes(data plistutil.PlistData) []models.URLScheme {
	entries, ok := data.GetMapStringInterfaceArray("CFBundleURLTypes")
	if !ok {
		return nil
	}

	var schemes []models.URLScheme
	for _, entry := range entries {
		name, _ := entry.GetString("CFBundleURLName")
		rawSchemes, ok := entry.GetStringArray("CFBundleURLSchemes")
		if !ok || len(rawSchemes) == 0 {
			continue
		}
		schemes = append(schemes, models.URLScheme{Name: name, Schemes: rawSchemes})
	}
	return schemes
}
