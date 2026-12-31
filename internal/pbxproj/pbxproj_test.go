package pbxproj_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/space-code/linkctl/internal/models"
	"github.com/space-code/linkctl/internal/pbxproj"
)

const mockPbxproj = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>archiveVersion</key>
	<string>1</string>
	<key>classes</key>
	<dict/>
	<key>objectVersion</key>
	<string>46</string>
	<key>objects</key>
	<dict>
		<key>PROJECT_ID</key>
		<dict>
			<key>isa</key>
			<string>PBXProject</string>
			<key>buildConfigurationList</key>
			<string>PROJECT_CONFIG_LIST</string>
			<key>mainGroup</key>
			<string>MAIN_GROUP</string>
			<key>targets</key>
			<array>
				<string>TARGET_ID</string>
			</array>
			<key>attributes</key>
			<dict/>
		</dict>
		<key>MAIN_GROUP</key>
		<dict>
			<key>isa</key>
			<string>PBXGroup</string>
			<key>children</key>
			<array/>
			<key>sourceTree</key>
			<string>&lt;group&gt;</string>
		</dict>
		<key>PROJECT_CONFIG_LIST</key>
		<dict>
			<key>isa</key>
			<string>XCConfigurationList</string>
			<key>buildConfigurations</key>
			<array>
				<string>PROJECT_CONFIG_ID_RELEASE</string>
				<string>PROJECT_CONFIG_ID_DEBUG</string>
			</array>
			<key>defaultConfigurationName</key>
			<string>Release</string>
		</dict>
		<key>PROJECT_CONFIG_ID_RELEASE</key>
		<dict>
			<key>isa</key>
			<string>XCBuildConfiguration</string>
			<key>name</key>
			<string>Release</string>
			<key>buildSettings</key>
			<dict/>
		</dict>
		<key>PROJECT_CONFIG_ID_DEBUG</key>
		<dict>
			<key>isa</key>
			<string>XCBuildConfiguration</string>
			<key>name</key>
			<string>Debug</string>
			<key>buildSettings</key>
			<dict/>
		</dict>
		<key>TARGET_ID</key>
		<dict>
			<key>isa</key>
			<string>PBXNativeTarget</string>
			<key>name</key>
			<string>MyApp</string>
			<key>productType</key>
			<string>com.apple.product-type.application</string>
			<key>buildConfigurationList</key>
			<string>TARGET_CONFIG_LIST</string>
			<key>dependencies</key>
			<array/>
			<key>buildPhases</key>
			<array/>
		</dict>
		<key>TARGET_CONFIG_LIST</key>
		<dict>
			<key>isa</key>
			<string>XCConfigurationList</string>
			<key>buildConfigurations</key>
			<array>
				<string>TARGET_CONFIG_ID_RELEASE</string>
				<string>TARGET_CONFIG_ID_DEBUG</string>
			</array>
			<key>defaultConfigurationName</key>
			<string>Release</string>
		</dict>
		<key>TARGET_CONFIG_ID_RELEASE</key>
		<dict>
			<key>isa</key>
			<string>XCBuildConfiguration</string>
			<key>name</key>
			<string>Release</string>
			<key>buildSettings</key>
			<dict>
				<key>PRODUCT_BUNDLE_IDENTIFIER</key>
				<string>com.example.myapp</string>
				<key>CODE_SIGN_ENTITLEMENTS</key>
				<string>MyApp.entitlements</string>
				<key>INFOPLIST_FILE</key>
				<string>Info.plist</string>
			</dict>
		</dict>
		<key>TARGET_CONFIG_ID_DEBUG</key>
		<dict>
			<key>isa</key>
			<string>XCBuildConfiguration</string>
			<key>name</key>
			<string>Debug</string>
			<key>buildSettings</key>
			<dict>
				<key>PRODUCT_BUNDLE_IDENTIFIER</key>
				<string>com.example.myapp.debug</string>
				<key>CODE_SIGN_ENTITLEMENTS</key>
				<string>MyApp.debug.entitlements</string>
				<key>INFOPLIST_FILE</key>
				<string>Info.debug.plist</string>
			</dict>
		</dict>
	</dict>
	<key>rootObject</key>
	<string>PROJECT_ID</string>
</dict>
</plist>`

const mockEntitlements = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>com.apple.developer.associated-domains</key>
	<array>
		<string>applinks:example.com</string>
	</array>
</dict>
</plist>`

const mockDebugEntitlements = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>com.apple.developer.associated-domains</key>
	<array>
		<string>applinks:debug.example.com</string>
	</array>
</dict>
</plist>`

const mockInfoPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key>
	<string>com.example.myapp</string>
	<key>CFBundleURLTypes</key>
	<array>
		<dict>
			<key>CFBundleURLName</key>
			<string>myapp-scheme</string>
			<key>CFBundleURLSchemes</key>
			<array>
				<string>myapp</string>
			</array>
		</dict>
	</array>
</dict>
</plist>`

const mockDebugInfoPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key>
	<string>com.example.myapp.debug</string>
	<key>CFBundleURLTypes</key>
	<array>
		<dict>
			<key>CFBundleURLName</key>
			<string>myapp-debug-scheme</string>
			<key>CFBundleURLSchemes</key>
			<array>
				<string>myappdebug</string>
			</array>
		</dict>
	</array>
</dict>
</plist>`

func createMockProject(t *testing.T) (string, func()) {
	tmpDir, err := os.MkdirTemp("", "linkctl-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}

	xcodeprojPath := filepath.Join(tmpDir, "Mock.xcodeproj")
	if err := os.MkdirAll(xcodeprojPath, 0o755); err != nil {
		t.Fatalf("failed to create xcodeproj dir: %v", err)
	}

	err = os.WriteFile(filepath.Join(xcodeprojPath, "project.pbxproj"), []byte(mockPbxproj), 0o644)
	if err != nil {
		t.Fatalf("failed to write project.pbxproj: %v", err)
	}

	err = os.WriteFile(filepath.Join(tmpDir, "MyApp.entitlements"), []byte(mockEntitlements), 0o644)
	if err != nil {
		t.Fatalf("failed to write MyApp.entitlements: %v", err)
	}

	err = os.WriteFile(filepath.Join(tmpDir, "MyApp.debug.entitlements"), []byte(mockDebugEntitlements), 0o644)
	if err != nil {
		t.Fatalf("failed to write MyApp.debug.entitlements: %v", err)
	}

	err = os.WriteFile(filepath.Join(tmpDir, "Info.plist"), []byte(mockInfoPlist), 0o644)
	if err != nil {
		t.Fatalf("failed to write Info.plist: %v", err)
	}

	err = os.WriteFile(filepath.Join(tmpDir, "Info.debug.plist"), []byte(mockDebugInfoPlist), 0o644)
	if err != nil {
		t.Fatalf("failed to write Info.debug.plist: %v", err)
	}

	cleanup := func() {
		os.RemoveAll(tmpDir)
	}

	return tmpDir, cleanup
}

func TestParseXcodeProject_ReleaseConfiguration(t *testing.T) {
	projDir, cleanup := createMockProject(t)
	defer cleanup()

	// Parse project with default/Release configuration
	result, err := pbxproj.ParseXcodeProject(projDir, pbxproj.Options{Configuration: "Release"})
	if err != nil {
		t.Fatalf("ParseXcodeProject failed: %v", err)
	}

	if len(result.Targets) != 1 {
		t.Fatalf("expected 1 target, got %d", len(result.Targets))
	}

	target := result.Targets[0]
	if target.Name != "MyApp" {
		t.Errorf("expected target name 'MyApp', got '%s'", target.Name)
	}

	if target.BundleID != "com.example.myapp" {
		t.Errorf("expected bundle ID 'com.example.myapp', got '%s'", target.BundleID)
	}

	if target.EntitlementsPath != "MyApp.entitlements" {
		t.Errorf("expected entitlements path 'MyApp.entitlements', got '%s'", target.EntitlementsPath)
	}

	if target.InfoPlistPath != "Info.plist" {
		t.Errorf("expected info plist path 'Info.plist', got '%s'", target.InfoPlistPath)
	}

	if len(target.AssociatedDomains) != 1 || target.AssociatedDomains[0] != "applinks:example.com" {
		t.Errorf("unexpected associated domains: %v", target.AssociatedDomains)
	}

	if len(target.URLSchemes) != 1 || target.URLSchemes[0].Schemes[0] != "myapp" {
		t.Errorf("unexpected URL schemes: %v", target.URLSchemes)
	}
}

func TestParseXcodeProject_DebugConfiguration(t *testing.T) {
	projDir, cleanup := createMockProject(t)
	defer cleanup()

	// Parse project with Debug configuration explicitly
	result, err := pbxproj.ParseXcodeProject(projDir, pbxproj.Options{Configuration: "Debug"})
	if err != nil {
		t.Fatalf("ParseXcodeProject failed: %v", err)
	}

	if len(result.Targets) != 1 {
		t.Fatalf("expected 1 target, got %d", len(result.Targets))
	}

	target := result.Targets[0]
	if target.BundleID != "com.example.myapp.debug" {
		t.Errorf("expected bundle ID 'com.example.myapp.debug', got '%s'", target.BundleID)
	}

	if target.EntitlementsPath != "MyApp.debug.entitlements" {
		t.Errorf("expected entitlements path 'MyApp.debug.entitlements', got '%s'", target.EntitlementsPath)
	}

	if target.InfoPlistPath != "Info.debug.plist" {
		t.Errorf("expected info plist path 'Info.debug.plist', got '%s'", target.InfoPlistPath)
	}

	if len(target.AssociatedDomains) != 1 || target.AssociatedDomains[0] != "applinks:debug.example.com" {
		t.Errorf("unexpected associated domains: %v", target.AssociatedDomains)
	}

	if len(target.URLSchemes) != 1 || target.URLSchemes[0].Schemes[0] != "myappdebug" {
		t.Errorf("unexpected URL schemes: %v", target.URLSchemes)
	}
}

func TestParseXcodeProject_DefaultFallback(t *testing.T) {
	projDir, cleanup := createMockProject(t)
	defer cleanup()

	// Parse project with empty configuration should default to Release
	result, err := pbxproj.ParseXcodeProject(projDir, pbxproj.Options{})
	if err != nil {
		t.Fatalf("ParseXcodeProject failed: %v", err)
	}

	target := result.Targets[0]
	if target.BundleID != "com.example.myapp" {
		t.Errorf("expected default config to parse Release (com.example.myapp), got bundle ID '%s'", target.BundleID)
	}
}

func TestParseXcodeProject_UnknownConfiguration(t *testing.T) {
	projDir, cleanup := createMockProject(t)
	defer cleanup()

	_, err := pbxproj.ParseXcodeProject(projDir, pbxproj.Options{Configuration: "Staging"})
	if err == nil {
		t.Fatal("expected an error for an unknown configuration")
	}
	if !strings.Contains(err.Error(), "available: Release, Debug") {
		t.Errorf("expected the error to list available configurations, got: %v", err)
	}
}

// rewrite replaces text in a file of the mock project.
func rewrite(t *testing.T, path, old, replacement string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s does not contain %q", path, old)
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(data), old, replacement)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func parseRelease(t *testing.T, path string) models.XcodeTarget {
	t.Helper()
	result, err := pbxproj.ParseXcodeProject(path, pbxproj.Options{Configuration: "Release"})
	if err != nil {
		t.Fatalf("ParseXcodeProject failed: %v", err)
	}
	return result.Targets[0]
}

func TestParseXcodeProject_ExpandsBuildVariables(t *testing.T) {
	projDir, cleanup := createMockProject(t)
	defer cleanup()
	pbx := filepath.Join(projDir, "Mock.xcodeproj", "project.pbxproj")
	rewrite(t, pbx, "<string>MyApp.entitlements</string>", "<string>$(SRCROOT)/$(TARGET_NAME).entitlements</string><key>APP_DOMAIN</key><string>${SUBDOMAIN}.example.com</string><key>SUBDOMAIN</key><string>app</string>")
	rewrite(t, filepath.Join(projDir, "MyApp.entitlements"), "applinks:example.com", "applinks:$(APP_DOMAIN)")
	rewrite(t, filepath.Join(projDir, "Info.plist"), "<string>myapp</string>", "<string>$(PRODUCT_BUNDLE_IDENTIFIER)</string><string>$(UNKNOWN)</string>")

	target := parseRelease(t, projDir)
	if target.EntitlementsPath != "MyApp.entitlements" {
		t.Errorf("unexpected entitlements path: %s", target.EntitlementsPath)
	}
	if want := []string{"applinks:app.example.com"}; !slices.Equal(target.AssociatedDomains, want) {
		t.Errorf("associated domains = %v, want %v", target.AssociatedDomains, want)
	}
	if want := []string{"com.example.myapp", "$(UNKNOWN)"}; !slices.Equal(target.URLSchemes[0].Schemes, want) {
		t.Errorf("schemes = %v, want %v", target.URLSchemes[0].Schemes, want)
	}
}

// Xcode replaces undefined variables in build settings with an empty string.
func TestParseXcodeProject_UndefinedVariableInSettings(t *testing.T) {
	projDir, cleanup := createMockProject(t)
	defer cleanup()
	pbx := filepath.Join(projDir, "Mock.xcodeproj", "project.pbxproj")
	rewrite(t, pbx, "<string>MyApp.entitlements</string>", "<string>MyApp$(SUFFIX).entitlements</string>")
	rewrite(t, pbx, "<string>com.example.myapp</string>", "<string>com.example.myapp$(SUFFIX)</string>")

	target := parseRelease(t, projDir)
	if target.EntitlementsPath != "MyApp.entitlements" || target.EntitlementsError != "" || target.BundleID != "com.example.myapp" {
		t.Errorf("unexpected target: %+v", target)
	}
}

func TestParseXcodeProject_ReportsMissingFiles(t *testing.T) {
	projDir, cleanup := createMockProject(t)
	defer cleanup()
	for _, name := range []string{"MyApp.entitlements", "Info.plist"} {
		if err := os.Remove(filepath.Join(projDir, name)); err != nil {
			t.Fatal(err)
		}
	}

	target := parseRelease(t, projDir)
	if target.EntitlementsError == "" || target.InfoPlistError == "" {
		t.Errorf("expected errors for missing files, got: %+v", target)
	}
}

func TestParseXcodeProject_TrailingSlash(t *testing.T) {
	projDir, cleanup := createMockProject(t)
	defer cleanup()

	if target := parseRelease(t, filepath.Join(projDir, "Mock.xcodeproj")+"/"); target.Name != "MyApp" {
		t.Errorf("unexpected target: %+v", target)
	}
}

func TestParseXcodeProject_ConfigurationVariable(t *testing.T) {
	projDir, cleanup := createMockProject(t)
	defer cleanup()
	rewrite(t, filepath.Join(projDir, "Mock.xcodeproj", "project.pbxproj"), "<string>MyApp.entitlements</string>", "<string>MyApp-$(CONFIGURATION).entitlements</string>")
	if err := os.Rename(filepath.Join(projDir, "MyApp.entitlements"), filepath.Join(projDir, "MyApp-Release.entitlements")); err != nil {
		t.Fatal(err)
	}

	target := parseRelease(t, projDir)
	if target.EntitlementsPath != "MyApp-Release.entitlements" || target.EntitlementsError != "" {
		t.Errorf("unexpected target: %+v", target)
	}
}

func TestParseXcodeProject_BundleIDFromInfoPlist(t *testing.T) {
	tests := map[string]string{
		"com.example.$(PRODUCT_NAME:rfc1034identifier)": "com.example.MyApp",
		"$(PRODUCT_NAME).app":                           "MyApp.app",
		"$(PRODUCT_BUNDLE_IDENTIFIER)":                  "",
	}
	for raw, want := range tests {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			projDir, cleanup := createMockProject(t)
			defer cleanup()
			// PRODUCT_NAME has no value unless the target sets it, as Xcode's templates do.
			rewrite(t, filepath.Join(projDir, "Mock.xcodeproj", "project.pbxproj"), "<key>PRODUCT_BUNDLE_IDENTIFIER</key>", "<key>PRODUCT_NAME</key><string>$(TARGET_NAME)</string><key>UNUSED</key>")
			rewrite(t, filepath.Join(projDir, "Info.plist"), "<string>com.example.myapp</string>", "<string>"+raw+"</string>")

			if got := parseRelease(t, projDir).BundleID; got != want {
				t.Errorf("bundle ID = %q, want %q", got, want)
			}
		})
	}
}

func TestParseXcodeProject_TeamID(t *testing.T) {
	projDir, cleanup := createMockProject(t)
	defer cleanup()
	rewrite(t, filepath.Join(projDir, "Mock.xcodeproj", "project.pbxproj"), "<key>INFOPLIST_FILE</key>", "<key>DEVELOPMENT_TEAM</key><string>ABCDE12345</string><key>INFOPLIST_FILE</key>")

	if got := parseRelease(t, projDir).TeamID; got != "ABCDE12345" {
		t.Errorf("team ID = %q", got)
	}
}
