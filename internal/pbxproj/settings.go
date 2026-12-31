package pbxproj

import (
	_ "embed"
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

// By default, build settings are read from the project and its .xcconfig files, without xcodebuild. It
// would resolve the Swift packages of the project first, which downloads all of them on a
// CI machine, and it exists on macOS only. The rules below follow its actual behavior, see
// TestSettings_MatchXcodebuild.

var (
	// Unlike an .xcconfig file, a project may not have spaces between conditions.
	assignmentKey  = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*((?:\[[^\]]*\])*)$`)
	assignmentLine = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)((?:\s*\[[^\]]*\])*)\s*=(.*)$`)
	conditionGroup = regexp.MustCompile(`\[([^\]]*)\]`)
	includeLine    = regexp.MustCompile(`^#\s*include(\??)\s+"([^"]*)"`)
	bareVar        = regexp.MustCompile(`\$([A-Za-z_][A-Za-z0-9_]*)`)
)

//go:embed xcode_settings.txt
var xcodeSettingsFile string

// xcodeSettings has the names of build settings whose values only Xcode knows.
var xcodeSettings = func() map[string]bool {
	names := map[string]bool{}
	for line := range strings.Lines(xcodeSettingsFile) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			names[line] = true
		}
	}
	return names
}()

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

// add appends an assignment. conditions is empty or has a form like "[sdk=iphoneos*][arch=*]".
func (t *settingsTable) add(name, conditions, value string) {
	a := assignment{value: value}
	for _, m := range conditionGroup.FindAllStringSubmatch(conditions, -1) {
		a.conditions = append(a.conditions, m[1])
	}
	t.assignments[name] = append(t.assignments[name], a)
}

func (t *settingsTable) addBuildSettings(settings serialized.Object) {
	// Sorted, because a conditional value has priority over the plain one here.
	for _, key := range slices.Sorted(maps.Keys(settings)) {
		m := assignmentKey.FindStringSubmatch(key)
		if m == nil {
			continue
		}
		switch value := settings[key].(type) {
		case string:
			t.add(m[1], m[2], value)
		case []any:
			items := make([]string, len(value))
			for i, item := range value {
				items[i] = fmt.Sprint(item)
			}
			t.add(m[1], m[2], strings.Join(items, " "))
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

	parse := func(line string) {
		if m := includeLine.FindStringSubmatch(line); m != nil {
			t.include(m[2], m[1] == "?", file, sourceRoot, including)
		} else if m := assignmentLine.FindStringSubmatch(line); m != nil {
			t.add(m[1], m[2], strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(m[3]), ";")))
		}
	}
	continued := ""
	for line := range strings.Lines(string(data)) {
		line, _, _ = strings.Cut(line, "//") // also inside of a value, as in "https://"
		line = strings.TrimSpace(line)
		if start, ok := strings.CutSuffix(line, `\`); ok {
			continued += strings.TrimSpace(start) + " "
			continue
		}
		parse(continued + line)
		continued = ""
	}
	parse(continued) // the last line may end with a backslash too
	return nil
}

// include reads a file named in an #include, relative to the including file or to the project.
func (t *settingsTable) include(name string, optional bool, from, sourceRoot string, including []string) {
	files := []string{filepath.Join(filepath.Dir(from), name), filepath.Join(sourceRoot, name)}
	if filepath.IsAbs(name) {
		files = []string{filepath.Clean(name)}
	}
	var candidates []string
	for _, file := range files {
		candidates = append(candidates, file)
		if filepath.Ext(file) == "" { // Xcode does not do this for a name like "App.debug"
			candidates = append(candidates, file+".xcconfig")
		}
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

// values returns the settings for a configuration and a platform, such as "iphoneos", with
// variables expanded. Those with a value that linkctl cannot know are left in them.
func (t *settingsTable) values(configuration, platform string) serialized.Object {
	r := resolver{
		assignments: map[string][]assignment{},
		below:       map[string]int{},
		incomplete:  len(t.problems) > 0,
	}
	conditions := map[string]string{
		"config":  configuration,
		"sdk":     platform + "99.0", // the version depends on Xcode, only patterns for all versions match
		"arch":    "undefined_arch",
		"variant": "normal",
	}
	for name, assignments := range t.assignments {
		for _, a := range assignments {
			if a.applies(conditions) {
				r.assignments[name] = append(r.assignments[name], a)
			}
		}
	}

	result := serialized.Object{}
	for name := range r.assignments {
		result[name], _ = r.value(name)
	}
	return result
}

// resolver expands the variables in build settings like Xcode does.
type resolver struct {
	assignments map[string][]assignment // those that apply
	// below has the settings that are being expanded, with the index of the assignment in
	// use. A reference to such a setting means the value that this assignment overrides.
	below map[string]int
	// incomplete is true if a file was not read, which may define the missing settings.
	incomplete bool
}

// value returns the value of a setting, or false if nothing defines it.
func (r *resolver) value(name string) (string, bool) {
	index, expanding := r.below[name]
	if !expanding {
		index = len(r.assignments[name])
	}
	if index == 0 {
		value, ok := os.LookupEnv(name) // xcodebuild uses the environment as well
		if xcodeSettings[name] || (!ok && r.incomplete) {
			return "$(" + name + ")", true
		}
		return value, ok
	}

	r.below[name] = index - 1
	defer func() {
		if expanding {
			r.below[name] = index
		} else {
			delete(r.below, name)
		}
	}()

	lookup := func(reference string) (string, bool) {
		if reference == "inherited" {
			reference = name
		}
		return r.value(reference)
	}
	value := bareVar.ReplaceAllStringFunc(r.assignments[name][index-1].value, func(match string) string {
		if value, ok := lookup(match[1:]); ok || match == "$inherited" {
			return value
		}
		return match // Xcode keeps an undefined $VAR, but not $(VAR)
	})
	value = expand(value, func(reference string) (string, bool) {
		value, _ := lookup(reference)
		return value, true
	})
	return strings.TrimSpace(value), true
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

// configurationName returns name, or the default configuration of a target if it is empty.
func configurationName(proj xcodeproj.XcodeProj, target xcodeproj.Target, name string) string {
	if name == "" {
		name = target.BuildConfigurationList.DefaultConfigurationName
	}
	if name == "" {
		name = proj.Proj.BuildConfigurationList.DefaultConfigurationName
	}
	if name == "" {
		name = "Release"
		if cfgs := target.BuildConfigurationList.BuildConfigurations; len(cfgs) > 0 {
			name = cfgs[0].Name
		}
	}
	return name
}

// targetSettings returns the build settings of a target, and the problems that make some
// of them unknown.
func targetSettings(proj xcodeproj.XcodeProj, target xcodeproj.Target, config string) (serialized.Object, []string) {
	root := sourceRoot(proj)
	table := &settingsTable{assignments: map[string][]assignment{}}
	table.addBuildSettings(serialized.Object{
		"TARGET_NAME":         target.Name,
		"TARGETNAME":          target.Name,
		"PROJECT":             proj.Name,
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
	effectivePlatform := "-" + platform
	if platform == "macosx" {
		effectivePlatform = ""
	}
	for name, value := range map[string]string{"PLATFORM_NAME": platform, "EFFECTIVE_PLATFORM_NAME": effectivePlatform} {
		table.assignments[name] = slices.Insert(table.assignments[name], 0, assignment{value: value}) // the project may override it
	}
	return table.values(config, platform), slices.Compact(table.problems)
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
		if err != nil {
			return "", true, errors.New("the project has no path for it")
		}
		return filepath.Join(folder, relative), true, nil
	}
	return "", false, nil
}

// itemPath returns the path of a file or a group. visited has the items inside of it.
func itemPath(objects serialized.Object, id, root string, visited []string) (string, error) {
	item, err := objects.Object(id)
	if err != nil {
		// The original error has the text of all objects in the project.
		return "", fmt.Errorf("the project has no file with ID %s", id)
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
