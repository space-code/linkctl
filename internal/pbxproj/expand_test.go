package pbxproj

import (
	"testing"

	"github.com/bitrise-io/go-xcode/xcodeproject/serialized"
)

func TestExpandVars(t *testing.T) {
	table := &settingsTable{assignments: map[string][]assignment{}}
	table.addBuildSettings(serialized.Object{
		"APP_NAME": "My App",
		"DOMAIN":   "example.com",
		"EMPTY":    "",
		"NESTED":   "$(DOMAIN)",
		"LOOP":     "$(LOOP)",
		"PRODUCT":  "$(APP_NAME)",
		"BROKEN":   "$(MISSING)",
		"MOD_LOOP": "$(MOD_LOOP:lower)",
	})
	settings := table.values("Release", "iphoneos")
	tests := map[string]string{
		"plain":                               "plain",
		"$(DOMAIN)":                           "example.com",
		"a.${NESTED}":                         "a.example.com",
		"x$(EMPTY)":                           "x",
		"$(LOOP)":                             "",
		"$(BROKEN)":                           "",
		"$(SDK_VERSION:default=1)":            "$(SDK_VERSION:default=1)",
		"$(MISSING)":                          "$(MISSING)",
		"$(APP_NAME:rfc1034identifier)":       "My-App",
		"$(APP_NAME:rfc1034identifier:lower)": "my-app",
		"$(APP_NAME:c99extidentifier:upper)":  "MY_APP",
		"$(MISSING:default=example.com)":      "example.com",
		"$(EMPTY:default=$(DOMAIN))":          "example.com",
		"$(DOMAIN:default=other.com)":         "example.com",
		"$(MISSING:lower)":                    "$(MISSING:lower)",
		"$(PRODUCT:rfc1034identifier)":        "My-App",
		"$(BROKEN:lower)":                     "",
		"$(MOD_LOOP:lower)":                   "",
		"$(APP_NAME:somethingnew)":            "$(APP_NAME:somethingnew)",
		"$(APP_NAME:lower:somethingnew)":      "$(APP_NAME:lower:somethingnew)",
	}
	for in, want := range tests {
		if got := expandVars(in, settings); got != want {
			t.Errorf("expandVars(%q) = %q, want %q", in, got, want)
		}
	}
}
