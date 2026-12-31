package appcheck

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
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
	if _, err := ScanProject(root); !errors.Is(err, ErrAndroidNotSupported) {
		t.Fatalf("expected ErrAndroidNotSupported, got: %v", err)
	}
}
