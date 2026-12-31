package pbxproj

import (
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bitrise-io/go-utils/log"
	"github.com/bitrise-io/go-xcode/plistutil"
	"github.com/bitrise-io/go-xcode/xcodeproject/serialized"
	"github.com/bitrise-io/go-xcode/xcodeproject/xcodeproj"
	"github.com/space-code/linkctl/internal/models"
)

// go-xcode logs every xcodebuild call to stdout, which would corrupt --json output.
func init() {
	log.SetOutWriter(io.Discard)
}

func ParseXcodeProject(projectPath string, configuration string) (*models.XcodeProject, error) {
	xcprojPath, err := resolveXcodeprojDir(projectPath)
	if err != nil {
		return nil, err
	}
	proj, err := xcodeproj.Open(xcprojPath)
	if err != nil {
		return nil, fmt.Errorf("cannot open %q: %w", xcprojPath, err)
	}

	if err := checkConfigurationExists(proj, configuration); err != nil {
		return nil, err
	}

	result := &models.XcodeProject{
		Path: filepath.Join(xcprojPath, "project.pbxproj"),
	}

	for _, target := range proj.Proj.Targets {
		if target.Type != xcodeproj.NativeTargetType {
			continue
		}

		if isTestTarget(target.ProductType) {
			continue
		}

		result.Targets = append(result.Targets, parseTarget(proj, target, configuration))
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

func parseTarget(proj xcodeproj.XcodeProj, target xcodeproj.Target, configuration string) models.XcodeTarget {
	settings := targetSettings(proj, target, configuration)
	projectRoot := filepath.Dir(proj.Path)

	t := models.XcodeTarget{
		Name:               target.Name,
		ProductType:        target.ProductType,
		BundleID:           setting(settings, "PRODUCT_BUNDLE_IDENTIFIER"),
		TeamID:             setting(settings, "DEVELOPMENT_TEAM"),
		GeneratesInfoPlist: strings.EqualFold(setting(settings, "GENERATE_INFOPLIST_FILE"), "yes"),
		WatchOS:            isWatchOS(settings),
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

// targetSettings returns the build settings of a target. xcodebuild is the
// authority, because it evaluates .xcconfig files and inherited values. It may be
// unavailable (Linux, Windows) or fail to open the project, so its result is laid
// over what the pbxproj itself says about the same configuration.
func targetSettings(proj xcodeproj.XcodeProj, target xcodeproj.Target, configuration string) serialized.Object {
	config := configuration
	if config == "" {
		config = target.BuildConfigurationList.DefaultConfigurationName
	}
	if config == "" {
		config = proj.Proj.BuildConfigurationList.DefaultConfigurationName
	}
	if config == "" {
		config = "Release"
		if cfgs := target.BuildConfigurationList.BuildConfigurations; len(cfgs) > 0 {
			config = cfgs[0].Name
		}
	}

	projectRoot := filepath.Dir(proj.Path)
	settings := serialized.Object{
		"TARGET_NAME":   target.Name,
		"TARGETNAME":    target.Name,
		"PRODUCT_NAME":  target.Name,
		"PROJECT_NAME":  proj.Name,
		"SRCROOT":       projectRoot,
		"PROJECT_DIR":   projectRoot,
		"CONFIGURATION": config,
	}
	for _, list := range []xcodeproj.ConfigurationList{proj.Proj.BuildConfigurationList, target.BuildConfigurationList} {
		if cfg := findConfiguration(list, config); cfg != nil {
			maps.Copy(settings, cfg.BuildSettings)
		}
	}
	if resolved, err := proj.TargetBuildSettings(target.Name, config); err == nil {
		maps.Copy(settings, resolved)
	}
	return settings
}

// setting returns the value of a build setting with variables expanded, or "".
func setting(settings serialized.Object, key string) string {
	raw, err := settings.String(key)
	if err != nil {
		return ""
	}
	return expandVars(raw, settings)
}

func isWatchOS(settings serialized.Object) bool {
	return setting(settings, "PLATFORM_NAME") == "watchos" || setting(settings, "SDKROOT") == "watchos"
}

var (
	buildVar        = regexp.MustCompile(`\$[({]([^$(){}:]+)(?::([^$(){}]*))?[)}]`)
	notRFC1034Chars = regexp.MustCompile(`[^a-zA-Z0-9.-]`)
	notC99Chars     = regexp.MustCompile(`^[0-9]|[^\pL\pN_]`)
)

// expandVars replaces $(VAR) and ${VAR} with build settings. Variables without a
// value are left as is, so that callers can show them to the user.
func expandVars(s string, settings serialized.Object) string {
	// Values may refer to other variables; the limit stops circular references.
	for range 10 {
		next := buildVar.ReplaceAllStringFunc(s, func(match string) string {
			m := buildVar.FindStringSubmatch(match)
			value, _ := settings.String(m[1])
			_, known := settings[m[1]]
			if m[2] != "" {
				// Modifiers apply to the final value, not to the text of a nested variable.
				if buildVar.MatchString(value) {
					rest := maps.Clone(settings)
					delete(rest, m[1]) // stops circular references
					if value = expandVars(value, rest); buildVar.MatchString(value) {
						return match
					}
				}
				for modifier := range strings.SplitSeq(m[2], ":") {
					fallback, isDefault := strings.CutPrefix(modifier, "default=")
					switch {
					case isDefault && value == "":
						value, known = fallback, true
					case isDefault:
					case modifier == "rfc1034identifier":
						value = notRFC1034Chars.ReplaceAllString(value, "-")
					case modifier == "c99extidentifier":
						value = notC99Chars.ReplaceAllString(value, "_")
					case modifier == "lower":
						value = strings.ToLower(value)
					case modifier == "upper":
						value = strings.ToUpper(value)
					default:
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
