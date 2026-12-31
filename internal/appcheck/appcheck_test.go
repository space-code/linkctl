package appcheck

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/space-code/linkctl/internal/models"
	"github.com/space-code/linkctl/internal/parser"
	"github.com/space-code/linkctl/internal/pbxproj"
)

func TestDetectPlatform(t *testing.T) {
	tests := []struct {
		name string
		dirs []string
		file string
		want string
	}{
		{name: "ios", dirs: []string{"App.xcodeproj"}, want: "ios"},
		{name: "ios one level deeper", dirs: []string{"ios/App.xcodeproj"}, want: "ios"},
		{name: "android", dirs: []string{"app"}, file: "app/build.gradle", want: "android"},
		{name: "cross-platform repo prefers ios", dirs: []string{"android", "ios/App.xcodeproj"}, file: "android/build.gradle", want: "ios"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			for _, d := range tt.dirs {
				if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tt.file != "" {
				if err := os.WriteFile(filepath.Join(root, tt.file), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			got, err := detectPlatform(root)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("detectPlatform() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestScanProject_AndroidNotSupported(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "build.gradle"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ScanProject(root, pbxproj.Options{}); !errors.Is(err, ErrAndroidNotSupported) {
		t.Fatalf("expected ErrAndroidNotSupported, got: %v", err)
	}
}

const appType = "com.apple.product-type.application"

func app(name string, domains, schemes []string) models.XcodeTarget {
	t := models.XcodeTarget{
		Name: name, ProductType: appType,
		EntitlementsPath: name + ".entitlements", InfoPlistPath: "Info.plist",
		AssociatedDomains: domains,
	}
	for _, s := range schemes {
		t.URLSchemes = append(t.URLSchemes, models.URLScheme{Schemes: []string{s}})
	}
	return t
}

// resultsWith runs the iOS checks and returns those with the given status.
func resultsWith(t *testing.T, status models.Status, rawLink, filter string, targets ...models.XcodeTarget) []string {
	t.Helper()
	link, err := parser.Parse(rawLink)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range checkIOS(&models.XcodeProject{Targets: targets}, link, filter) {
		if r.Status == status {
			out = append(out, r.Check+": "+r.Message+" "+r.Detail)
		}
	}
	return out
}

func TestCheckIOS_ChecksOnlyAppsByDefault(t *testing.T) {
	main := app("MyApp", []string{"applinks:example.com"}, nil)
	others := []models.XcodeTarget{
		{Name: "MyWidget", ProductType: "com.apple.product-type.app-extension"},
		{Name: "MyKit", ProductType: "com.apple.product-type.framework"},
		{Name: "MyClip", ProductType: appType + ".on-demand-install-capable"},
		{Name: "MyWatch", ProductType: appType, WatchOS: true},
	}

	if got := resultsWith(t, models.StatusFail, "https://example.com/a", "", append(others, main)...); len(got) != 0 {
		t.Errorf("unexpected failures: %v", got)
	}
	if got := resultsWith(t, models.StatusFail, "https://example.com/a", "MyWidget", append(others, main)...); len(got) == 0 {
		t.Error("expected an explicitly selected target to be checked")
	}
	if got := resultsWith(t, models.StatusFail, "https://example.com/a", "", others...); len(got) != 1 || !strings.Contains(got[0], "No iOS app target") {
		t.Errorf("expected a failure without app targets, got: %v", got)
	}
}

func TestCheckIOS_Ports(t *testing.T) {
	tests := []struct {
		name, link  string
		domains     []string
		fails, warn int
	}{
		{"default port", "https://example.com:443/x", []string{"applinks:example.com"}, 0, 0},
		{"default http port", "http://example.com:80/x", []string{"applinks:example.com"}, 0, 0},
		{"wildcard with mode", "https://a.example.com:443/x", []string{"applinks:*.example.com?mode=developer"}, 0, 0},
		{"other port in the link", "https://example.com:8443/x", []string{"applinks:example.com"}, 0, 1},
		// "Host Registered" and "Domain Format".
		{"port in the entry", "https://example.com/x", []string{"applinks:example.com:443"}, 2, 0},
		{"port in both", "https://example.com:8443/x", []string{"applinks:example.com:8443"}, 2, 1},
		{"another entry covers the link", "https://example.com/x", []string{"applinks:example.com:8443", "applinks:example.com"}, 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := app("MyApp", tt.domains, nil)
			if got := resultsWith(t, models.StatusFail, tt.link, "", target); len(got) != tt.fails {
				t.Errorf("failures = %v, want %d", got, tt.fails)
			}
			if got := resultsWith(t, models.StatusWarning, tt.link, "", target); len(got) != tt.warn {
				t.Errorf("warnings = %v, want %d", got, tt.warn)
			}
		})
	}
}

func TestApplinksWithPort(t *testing.T) {
	if got, ok := applinksWithPort("applinks:example.com:8080?mode=developer"); !ok || got != "applinks:example.com?mode=developer" {
		t.Errorf("got %q, %v", got, ok)
	}
	for _, d := range []string{"applinks:example.com", "applinks:$(DOMAIN)", "webcredentials:example.com"} {
		if got, ok := applinksWithPort(d); ok {
			t.Errorf("applinksWithPort(%q) = %q, want no port", d, got)
		}
	}
}

func TestCheckIOS_MissingFiles(t *testing.T) {
	target := app("MyApp", nil, nil)
	target.EntitlementsError = "no such file"
	target.InfoPlistError = "no such file"

	if got, want := resultsWith(t, models.StatusFail, "https://example.com/x", "", target), []string{"[MyApp] Entitlements: Cannot read MyApp.entitlements no such file"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := resultsWith(t, models.StatusFail, "myapp://x", "", target); len(got) != 1 || !strings.Contains(got[0], "Cannot read Info.plist") {
		t.Errorf("unexpected failures: %v", got)
	}

	// Custom schemes do not need entitlements.
	target = app("MyApp", nil, []string{"myapp"})
	target.EntitlementsPath, target.EntitlementsError = "$(APP_ENTITLEMENTS)", "no such file"
	if got := resultsWith(t, models.StatusFail, "myapp://x", "", target); len(got) != 0 {
		t.Errorf("unexpected failures: %v", got)
	}
	if got := resultsWith(t, models.StatusWarning, "myapp://x", "", target); len(got) != 1 || !strings.Contains(got[0], "could not resolve") {
		t.Errorf("unexpected warnings: %v", got)
	}
}

func TestCheckIOS_UnresolvedVariableIsExplained(t *testing.T) {
	got := resultsWith(t, models.StatusFail, "myapp://x", "", app("MyApp", nil, []string{"$(APP_SCHEME)"}))
	if len(got) != 1 || !strings.Contains(got[0], `could not resolve "$(APP_SCHEME)"`) {
		t.Errorf("unexpected failures: %v", got)
	}
}

func TestCheckIOS_SchemeConflict(t *testing.T) {
	twice := app("MyApp", nil, []string{"myapp", "myapp"})
	if got := resultsWith(t, models.StatusWarning, "myapp://x", "", twice); len(got) != 0 {
		t.Errorf("a single target cannot conflict with itself: %v", got)
	}
	if got := resultsWith(t, models.StatusWarning, "myapp://x", "", twice, app("Other", nil, []string{"myapp"})); len(got) != 1 {
		t.Errorf("expected one conflict warning, got: %v", got)
	}
}

func TestDetectPlatform_TrailingSlash(t *testing.T) {
	if got, err := detectPlatform("MyApp.xcodeproj/"); err != nil || got != "ios" {
		t.Errorf("detectPlatform() = %q, %v", got, err)
	}
}

func TestAASAHosts(t *testing.T) {
	tests := []struct {
		host    string
		domains []string
		want    []string
	}{
		{"example.com", []string{"applinks:example.com"}, []string{"example.com"}},
		{"shop.example.com", []string{"applinks:*.example.com?mode=developer", "applinks:*.example.com"}, []string{"example.com"}},
		{"shop.example.com:8443", []string{"applinks:*.example.com"}, []string{"example.com"}},
		{"shop.example.com", []string{"applinks:*.example.com", "applinks:shop.example.com"}, []string{"shop.example.com", "example.com"}},
		{"a.b.example.com", []string{"applinks:*.example.com", "applinks:*.b.example.com"}, []string{"b.example.com", "example.com"}},
		{"shop.example.com", []string{"webcredentials:*.example.com"}, []string{"shop.example.com"}},
		{"example.com:8443", []string{"applinks:example.com"}, []string{"example.com"}},
		{"other.com:8443", []string{"applinks:*.example.com"}, []string{"other.com"}},
		{"[::1]:8443", nil, []string{"[::1]"}},
	}
	for _, tt := range tests {
		if got := AASAHosts(app("MyApp", tt.domains, nil), tt.host); !slices.Equal(got, tt.want) {
			t.Errorf("AASAHosts(%v, %q) = %q, want %q", tt.domains, tt.host, got, tt.want)
		}
	}
}

func TestUsesCDN(t *testing.T) {
	tests := []struct {
		domains []string
		want    bool
	}{
		{[]string{"applinks:example.com"}, true},
		{[]string{"applinks:example.com?mode=developer"}, false},
		{[]string{"applinks:example.com?mode=developer", "applinks:example.com"}, true},
		{[]string{"applinks:example.com?mode=managed", "applinks:other.com"}, false},
		{[]string{"applinks:other.com?mode=developer"}, true},
	}
	for _, tt := range tests {
		if got := UsesCDN(app("MyApp", tt.domains, nil), "example.com:443"); got != tt.want {
			t.Errorf("UsesCDN(%v) = %v, want %v", tt.domains, got, tt.want)
		}
	}
}

func TestSettingsProblems_AreWarnings(t *testing.T) {
	target := models.XcodeTarget{
		Name: "MyApp", InfoPlistPath: "Info.plist",
		URLSchemes:       []models.URLScheme{{Schemes: []string{"myapp"}}},
		SettingsProblems: []string{"Cannot read Pods.xcconfig: no such file or directory"},
	}
	results := checkIOSTarget(target, &models.DeepLink{Scheme: "myapp"}, "[MyApp]", false)
	if r := results[0]; r.Check != "[MyApp] Build Settings" || r.Status != models.StatusWarning || r.Message != target.SettingsProblems[0] {
		t.Errorf("unexpected result: %+v", r)
	}
	for _, r := range results {
		if r.Status == models.StatusFail {
			t.Errorf("unexpected failure: %+v", r)
		}
	}
}
