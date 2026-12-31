package pbxproj

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bitrise-io/go-xcode/xcodeproject/serialized"
	"github.com/bitrise-io/go-xcode/xcodeproject/xcodeproj"
)

const settingsProject = "testdata/settings/App.xcodeproj"

// missing marks settings without a value.
const missing = "<missing>"

var wantSettings = map[string]string{
	"LAYER":              "project settings",
	"CHAIN":              "project.xcconfig project target.xcconfig target",
	"SELF":               "project.xcconfig target",
	"LIST":               "base a b c",
	"SETTINGS_CONDITION": "device",
	"LOWER_CONDITION":    "plain",
	"LATE":               "high",
	"INCLUDED":           "yes",
	"SIBLING":            "yes",
	"FROM_ROOT":          "yes",
	"AFTER_INCLUDE":      "after",
	"TWICE":              "one two",
	"PLAIN_LAST":         "plain",
	"CONDITION_LAST":     "device",
	"TWO_CONDITIONS":     "second",
	"CONDITION_INHERITS": "plain device",
	"SIMULATOR":          missing,
	"NO_WILDCARD":        missing,
	"ONE_ARCH":           missing,
	"ANY_ARCH":           "any",
	"IN_RELEASE":         "yes",
	"IN_REL":             "yes",
	"IN_DEBUG":           missing,
	"BOTH":               "yes",
	"COMMA":              missing,
	"COMMA_AND_SPACE":    missing,
	"URL":                "https:",
	"SEMICOLON":          "value",
	"SEMICOLONS":         "a; b",
	"QUOTES":             `"a b"`,
	"SPACES":             "a   b",
	"CONTINUED":          "one two",
	"EMPTY":              "",
	"BARE":               "a/b",
	"UPPER":              "A/B",
	"NESTED_NAME":        "a/b",
	"NAMES":              "My App|App|Release|iphoneos",
	"CRLF_FIRST":         "a",
	"CRLF_SECOND":        "b",
	"UNDEFINED":          "App/App.entitlements",
	"UNDEFINED_BRACES":   "ab",
	"UNDEFINED_BARE":     "a$NOT_DEFINED/b",
	"UNDEFINED_MODIFIER": "ab",
	"UNDEFINED_NESTED":   "ab",
	"ENVIRONMENT":        "from the environment",
	"HOST":               "prod.example.com",
	"MIXED_CASE":         "PROD prod",
	"NO_INHERITED":       "fallback",
	"CYCLE_A":            "ab",
	"CYCLE_B":            "ba",
	"FELL_BACK":          "[project] target",
	"SPACE_BEFORE":       "yes",
	"SPACE_BETWEEN":      "yes",
	"SPACE_INSIDE":       missing,
	"SETTINGS_SPACE":     "yes",
	"SETTINGS_SPACES":    missing,
	"IDENTIFIER":         "_My_App___x",
	"C99":                "_My_App_é_x",
	"RFC1034":            "-My-App---x",
	"FILE_PARTS":         "Dir/Sub.d/|File.tar.gz|File.tar|.gz",
	"NAME_PARTS":         "./|File|File|",
	"HIDDEN_PARTS":       "Dir/|.hidden||.hidden",
	"NO_PARTS":           "|||",
	"MODIFIERS":          "FILE.TAR",
	"BUILT_IN":           "App|-iphoneos",
	"NO_EXTENSION":       "yes",
	"DOT_IN_NAME":        missing,
	"HASH_SPACE":         "yes",
	"NO_SPACE":           missing,
	"LAST_LINE":          "one two",
}

func openProject(t *testing.T, path string) (xcodeproj.XcodeProj, xcodeproj.Target) {
	t.Helper()
	proj, err := xcodeproj.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	return proj, proj.Proj.Targets[0]
}

func valueOf(settings serialized.Object, key string) string {
	if _, ok := settings[key]; !ok {
		return missing
	}
	return setting(settings, key)
}

func TestTargetSettings(t *testing.T) {
	t.Setenv("LINKCTL_TEST_VARIABLE", wantSettings["ENVIRONMENT"])
	proj, target := openProject(t, settingsProject)

	settings, problems := targetSettings(proj, target, "Release")
	if len(problems) > 0 {
		t.Errorf("unexpected problems: %q", problems)
	}
	for key, want := range wantSettings {
		if got := valueOf(settings, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}

	settings, problems = targetSettings(proj, target, "Debug")
	if got := valueOf(settings, "SYNCED"); got != "yes" || len(problems) > 0 {
		t.Errorf("a file in a synced folder was not read: SYNCED = %q, problems: %q", got, problems)
	}
}

// The expected values above must be those of Xcode.
func TestSettings_MatchXcodebuild(t *testing.T) {
	if testing.Short() {
		t.Skip("runs xcodebuild")
	}
	if err := exec.Command("xcodebuild", "-version").Run(); err != nil {
		t.Skip("requires Xcode")
	}
	t.Setenv("LINKCTL_TEST_VARIABLE", wantSettings["ENVIRONMENT"])
	proj, target := openProject(t, settingsProject)
	actual, err := proj.TargetBuildSettings(target.Name, "Release")
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range wantSettings {
		got := valueOf(actual, key)
		want = strings.Trim(want, `"`)                     // go-xcode removes the quotes that xcodebuild prints
		if got != want && (want != "" || got != missing) { // xcodebuild leaves out empty values
			t.Errorf("%s = %q in Xcode, but %q is expected", key, got, want)
		}
	}
}

func TestTargetSettings_Problems(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("testdata/settings")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "Conf", "Target.xcconfig")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "Conf", "Shared", "Sibling.xcconfig")); err != nil {
		t.Fatal(err)
	}

	proj, target := openProject(t, filepath.Join(dir, "App.xcodeproj"))
	settings, problems := targetSettings(proj, target, "Release")
	if len(problems) != 2 || !strings.Contains(problems[0], `includes "Sibling.xcconfig", which does not exist`) ||
		!strings.HasPrefix(problems[1], "Cannot read "+filepath.Join("Conf", "Target.xcconfig")+": ") {
		t.Errorf("unexpected problems: %q", problems)
	}
	if got := valueOf(settings, "INCLUDED"); got != "yes" {
		t.Errorf("the other files were not read: INCLUDED = %q", got)
	}
}

// The value of a missing variable is unknown when a file that may define it was not read.
func TestSettingsTable_MissingVariables(t *testing.T) {
	tests := map[string]struct{ complete, incomplete string }{
		"a$(NOT_DEFINED)":               {"a", "a$(NOT_DEFINED)"},
		"$(NOT_DEFINED:lower)":          {"", "$(NOT_DEFINED:lower)"},
		"$(NOT_DEFINED:default=b)":      {"b", "$(NOT_DEFINED:default=b)"},
		"$(SDK_VERSION)":                {"$(SDK_VERSION)", "$(SDK_VERSION)"},
		"$SDK_VERSION":                  {"$(SDK_VERSION)", "$(SDK_VERSION)"},
		"$(SDK_VERSION:default=1)":      {"$(SDK_VERSION:default=1)", "$(SDK_VERSION:default=1)"},
		"$(BUILT_PRODUCTS_DIR)/a.plist": {"$(BUILT_PRODUCTS_DIR)/a.plist", "$(BUILT_PRODUCTS_DIR)/a.plist"},
	}
	for value, want := range tests {
		table := &settingsTable{assignments: map[string][]assignment{}}
		table.addBuildSettings(serialized.Object{"KEY": value})
		if got := setting(table.values("Release", "iphoneos"), "KEY"); got != want.complete {
			t.Errorf("%s = %q, want %q", value, got, want.complete)
		}
		table.problems = []string{"Cannot read Pods.xcconfig"}
		if got := setting(table.values("Release", "iphoneos"), "KEY"); got != want.incomplete {
			t.Errorf("%s = %q after a problem, want %q", value, got, want.incomplete)
		}
	}
}

func TestTargetSettings_DanglingReference(t *testing.T) {
	tests := map[string]struct{ configuration, old, replacement, want string }{
		"file": {
			"Release", "baseConfigurationReference = F2;", "baseConfigurationReference = GONE;",
			"Cannot find the .xcconfig file of Release: the project has no file with ID GONE",
		},
		"folder": {
			"Debug", "baseConfigurationReferenceAnchor = SG;", "baseConfigurationReferenceAnchor = GONE;",
			"Cannot find the .xcconfig file of Debug: the project has no file with ID GONE",
		},
		"path in folder": {
			"Debug", `baseConfigurationReferenceRelativePath = "Nested/Debug.xcconfig";`, "",
			"Cannot find the .xcconfig file of Debug: the project has no path for it",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.CopyFS(dir, os.DirFS("testdata/settings")); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "App.xcodeproj", "project.pbxproj")
			pbx, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(pbx), test.old) {
				t.Fatalf("the project does not contain %q", test.old)
			}
			if err := os.WriteFile(path, []byte(strings.Replace(string(pbx), test.old, test.replacement, 1)), 0o644); err != nil {
				t.Fatal(err)
			}

			proj, target := openProject(t, filepath.Join(dir, "App.xcodeproj"))
			_, problems := targetSettings(proj, target, test.configuration)
			if len(problems) != 1 || problems[0] != test.want {
				t.Errorf("problems = %.300q, want %q", problems, test.want)
			}
		})
	}
}

func TestTargetSettings_EffectivePlatformOfMac(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("testdata/settings")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "App.xcodeproj", "project.pbxproj")
	pbx, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(pbx), "SDKROOT = iphoneos", "SDKROOT = macosx")), 0o644); err != nil {
		t.Fatal(err)
	}
	proj, target := openProject(t, filepath.Join(dir, "App.xcodeproj"))
	settings, _ := targetSettings(proj, target, "Release")
	if got := valueOf(settings, "BUILT_IN"); got != "App|" {
		t.Errorf("BUILT_IN = %q", got)
	}
}

func TestTargetSettings_ProjectDirPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "Root"), os.DirFS("testdata/settings")); err != nil {
		t.Fatal(err)
	}
	pbx, err := os.ReadFile("testdata/settings/App.xcodeproj/project.pbxproj")
	if err != nil {
		t.Fatal(err)
	}
	moved := strings.Replace(string(pbx), `projectDirPath = ""`, "projectDirPath = Root", 1)
	if err := os.Mkdir(filepath.Join(dir, "Moved.xcodeproj"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Moved.xcodeproj", "project.pbxproj"), []byte(moved), 0o644); err != nil {
		t.Fatal(err)
	}

	proj, target := openProject(t, filepath.Join(dir, "Moved.xcodeproj"))
	settings, problems := targetSettings(proj, target, "Release")
	if got := valueOf(settings, "FROM_ROOT"); got != "yes" || len(problems) > 0 || filepath.Base(setting(settings, "SRCROOT")) != "Root" {
		t.Errorf("FROM_ROOT = %q, SRCROOT = %q, problems: %q", got, setting(settings, "SRCROOT"), problems)
	}
}

func TestTargetPlatform(t *testing.T) {
	tests := map[string]serialized.Object{
		"iphoneos": {"SDKROOT": "auto", "SUPPORTED_PLATFORMS": "macosx iphonesimulator iphoneos"},
		"watchos":  {"SDKROOT": "watchos11.0"},
		"macosx":   {"SDKROOT": "auto", "SUPPORTED_PLATFORMS": "macosx"},
	}
	for want, settings := range tests {
		if got := targetPlatform(settings); got != want {
			t.Errorf("targetPlatform(%v) = %q, want %q", settings, got, want)
		}
	}
	if got := targetPlatform(serialized.Object{}); got != "iphoneos" {
		t.Errorf("default platform = %q", got)
	}
}
