package pbxproj

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bitrise-io/go-xcode/xcodeproject/serialized"
	"github.com/bitrise-io/go-xcode/xcodeproject/xcodeproj"
)

// Build settings are read from the project and its .xcconfig files, without xcodebuild. It
// would resolve the Swift packages of the project first, which downloads all of them on a
// CI machine, and it exists on macOS only. The rules below follow its actual behavior, see
// TestSettings_MatchXcodebuild.

var (
	assignmentKey  = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)((?:\[[^\]]*\])*)$`)
	assignmentLine = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*(?:\[[^\]]*\])*)\s*=(.*)$`)
	includeLine    = regexp.MustCompile(`^#include(\??)\s*"([^"]*)"`)
	bareVar        = regexp.MustCompile(`\$([A-Za-z_][A-Za-z0-9_]*)`)
)

// assignment is a value of a build setting that applies when all its conditions match.
type assignment struct {
	value      string
	conditions []string // "sdk=iphoneos*"
}

// settingsTable has the assignments of every setting, those with a higher priority last.
type settingsTable struct {
	assignments map[string][]assignment
	problems    []string
}

// add appends an assignment. The key may have conditions: "KEY[sdk=iphoneos*][arch=*]".
func (t *settingsTable) add(key, value string) {
	m := assignmentKey.FindStringSubmatch(key)
	if m == nil {
		return
	}
	a := assignment{value: bareVar.ReplaceAllString(value, "$${$1}")}
	if m[2] != "" {
		a.conditions = strings.FieldsFunc(m[2], func(r rune) bool { return r == '[' || r == ']' })
	}
	t.assignments[m[1]] = append(t.assignments[m[1]], a)
}

func (t *settingsTable) addBuildSettings(settings serialized.Object) {
	// Sorted, because a conditional value has priority over the plain one here.
	for _, key := range slices.Sorted(maps.Keys(settings)) {
		switch value := settings[key].(type) {
		case string:
			t.add(key, value)
		case []any:
			items := make([]string, len(value))
			for i, item := range value {
				items[i] = fmt.Sprint(item)
			}
			t.add(key, strings.Join(items, " "))
		}
	}
}

// addXCConfig reads an .xcconfig file and the files it includes. including has the files
// that lead to this one.
func (t *settingsTable) addXCConfig(file, sourceRoot string, including []string) error {
	data, err := os.ReadFile(file) //nolint:gosec // the project refers to the file
	if err != nil {
		return err
	}
	if slices.Contains(including, file) {
		return nil
	}
	including = append(slices.Clone(including), file)

	continued := ""
	for line := range strings.Lines(string(data)) {
		line, _, _ = strings.Cut(line, "//") // also inside of a value, as in "https://"
		line = strings.TrimSpace(line)
		if start, ok := strings.CutSuffix(line, `\`); ok {
			continued += strings.TrimSpace(start) + " "
			continue
		}
		line, continued = continued+line, ""

		if m := includeLine.FindStringSubmatch(line); m != nil {
			t.include(m[2], m[1] == "?", file, sourceRoot, including)
		} else if m := assignmentLine.FindStringSubmatch(line); m != nil {
			t.add(m[1], strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(m[2]), ";")))
		}
	}
	return nil
}

// include reads a file named in an #include, relative to the including file or to the project.
func (t *settingsTable) include(name string, optional bool, from, sourceRoot string, including []string) {
	candidates := []string{filepath.Join(filepath.Dir(from), name), filepath.Join(sourceRoot, name)}
	if filepath.IsAbs(name) {
		candidates = []string{filepath.Clean(name)}
	}
	for _, candidate := range candidates {
		err := t.addXCConfig(candidate, sourceRoot, including)
		if err == nil {
			return
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.problem(candidate, sourceRoot, err)
			return
		}
	}
	if !optional {
		t.problems = append(t.problems, fmt.Sprintf("%s includes %q, which does not exist", displayPath(from, sourceRoot), name))
	}
}

func (t *settingsTable) problem(file, sourceRoot string, err error) {
	reason := err.Error()
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		reason = pathErr.Err.Error() // the path is in the message already
	}
	t.problems = append(t.problems, fmt.Sprintf("Cannot read %s: %s", displayPath(file, sourceRoot), reason))
}

// values returns the settings for a configuration and a platform, such as "iphoneos".
// Variables in them are not expanded, except for references to inherited values.
func (t *settingsTable) values(configuration, platform string) serialized.Object {
	conditions := map[string]string{
		"config":  configuration,
		"sdk":     platform + "99.0", // the version depends on Xcode, only patterns for all versions match
		"arch":    "undefined_arch",
		"variant": "normal",
	}
	result := serialized.Object{}
	for key, assignments := range t.assignments {
		if value, ok := effectiveValue(key, assignments, conditions); ok {
			result[key] = value
		}
	}
	return result
}

// effectiveValue returns the value of the last assignment that applies.
func effectiveValue(key string, assignments []assignment, conditions map[string]string) (string, bool) {
	for i, a := range slices.Backward(assignments) {
		if !a.applies(conditions) {
			continue
		}
		value := a.value
		for _, name := range []string{"inherited", key} {
			for _, reference := range []string{"$(" + name + ")", "${" + name + "}"} {
				if strings.Contains(value, reference) {
					inherited, _ := effectiveValue(key, assignments[:i], conditions)
					value = strings.ReplaceAll(value, reference, inherited)
				}
			}
		}
		return strings.TrimSpace(value), true
	}
	return "", false
}

func (a assignment) applies(conditions map[string]string) bool {
	for _, condition := range a.conditions {
		name, pattern, _ := strings.Cut(condition, "=")
		value, known := conditions[name]
		if !known {
			return false
		}
		if ok, err := path.Match(pattern, value); err != nil || !ok {
			return false
		}
	}
	return true
}

// targetSettings returns the build settings of a target, and the problems that make some
// of them unknown.
func targetSettings(proj xcodeproj.XcodeProj, target xcodeproj.Target, configuration string) (serialized.Object, []string) {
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

	root := sourceRoot(proj)
	table := &settingsTable{assignments: map[string][]assignment{}}
	table.addBuildSettings(serialized.Object{
		"TARGET_NAME":         target.Name,
		"TARGETNAME":          target.Name,
		"PROJECT_NAME":        proj.Name,
		"PROJECT_FILE_PATH":   proj.Path,
		"SRCROOT":             root,
		"SOURCE_ROOT":         root,
		"PROJECT_DIR":         root,
		"CONFIGURATION":       config,
		"PRODUCT_MODULE_NAME": "$(PRODUCT_NAME:c99extidentifier)",
	})
	for _, list := range []xcodeproj.ConfigurationList{proj.Proj.BuildConfigurationList, target.BuildConfigurationList} {
		cfg := findConfiguration(list, config)
		if cfg == nil {
			continue
		}
		if file, ok, err := xcconfigPath(proj, cfg.ID); err != nil {
			table.problems = append(table.problems, fmt.Sprintf("Cannot find the .xcconfig file of %s: %v", cfg.Name, err))
		} else if ok {
			if err := table.addXCConfig(file, root, nil); err != nil {
				table.problem(file, root, err)
			}
		}
		table.addBuildSettings(cfg.BuildSettings)
	}

	platform := targetPlatform(table.values(config, ""))
	settings := table.values(config, platform)
	settings["PLATFORM_NAME"] = platform
	return settings, slices.Compact(table.problems)
}

// targetPlatform returns the device platform that a target is built for. A target for
// several platforms counts as an iOS one.
func targetPlatform(settings serialized.Object) string {
	platforms := []string{"iphoneos", "watchos", "appletvos", "xros", "macosx"}

	sdk := setting(settings, "SDKROOT")
	for _, platform := range platforms {
		if strings.HasPrefix(sdk, platform) { // may have a version
			return platform
		}
	}
	supported := strings.Fields(setting(settings, "SUPPORTED_PLATFORMS"))
	for _, platform := range platforms {
		if slices.Contains(supported, platform) {
			return platform
		}
	}
	return platforms[0]
}

// sourceRoot returns the directory that paths in the project are relative to.
func sourceRoot(proj xcodeproj.XcodeProj) string {
	root := filepath.Dir(proj.Path)
	objects, err := proj.RawProj.Object("objects")
	if err != nil {
		return root
	}
	project, err := objects.Object(proj.Proj.ID)
	if err != nil {
		return root
	}
	dir, _ := project.String("projectDirPath")
	return absolutePath(dir, root)
}

// xcconfigPath returns the file that a build configuration is based on, if there is one.
func xcconfigPath(proj xcodeproj.XcodeProj, configurationID string) (string, bool, error) {
	objects, err := proj.RawProj.Object("objects")
	if err != nil {
		return "", false, err
	}
	configuration, err := objects.Object(configurationID)
	if err != nil {
		return "", false, err
	}
	if id, err := configuration.String("baseConfigurationReference"); err == nil {
		file, err := itemPath(objects, id, sourceRoot(proj), nil)
		return file, true, err
	}
	// The file is in a folder that Xcode 16 and later keep in sync with the disk.
	if id, err := configuration.String("baseConfigurationReferenceAnchor"); err == nil {
		folder, err := itemPath(objects, id, sourceRoot(proj), nil)
		if err != nil {
			return "", true, err
		}
		relative, err := configuration.String("baseConfigurationReferenceRelativePath")
		return filepath.Join(folder, relative), true, err
	}
	return "", false, nil
}

// itemPath returns the path of a file or a group. visited has the items inside of it.
func itemPath(objects serialized.Object, id, root string, visited []string) (string, error) {
	item, err := objects.Object(id)
	if err != nil {
		return "", err
	}
	if slices.Contains(visited, id) {
		return "", errors.New("a group contains itself")
	}
	name, _ := item.String("path") // a group may have none
	tree, _ := item.String("sourceTree")
	switch tree {
	case "<absolute>":
		return name, nil
	case "SOURCE_ROOT":
		return filepath.Join(root, name), nil
	case "<group>", "":
	default:
		return "", fmt.Errorf("its location is relative to %s", tree)
	}

	for parentID := range objects {
		parent, err := objects.Object(parentID)
		if err != nil {
			continue
		}
		if children, err := parent.StringSlice("children"); err == nil && slices.Contains(children, id) {
			folder, err := itemPath(objects, parentID, root, append(visited, id))
			return filepath.Join(folder, name), err
		}
	}
	return filepath.Join(root, name), nil // the main group
}
