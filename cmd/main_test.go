package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var binary string

// The tests run the real binary: dependencies may write to the process stdout
// directly, which tests using in-memory IOStreams cannot notice.
func TestMain(m *testing.M) {
	os.Exit(buildAndRun(m))
}

func buildAndRun(m *testing.M) int {
	dir, err := os.MkdirTemp("", "linkctl-bin-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(dir)

	binary = filepath.Join(dir, "linkctl")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building linkctl: %v\n%s", err, out)
		return 1
	}
	return m.Run()
}

// linkctl runs the binary and returns stdout, stderr and the exit code.
func linkctl(t *testing.T, args ...string) (string, string, int) {
	t.Helper()

	out, err := exec.Command(binary, args...).Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return string(out), string(exitErr.Stderr), exitErr.ExitCode()
	}
	if err != nil {
		t.Fatalf("running linkctl: %v", err)
	}
	return string(out), "", 0
}

func TestJSONOutput_IsPureJSON(t *testing.T) {
	project := filepath.Join("testdata", "ios")

	tests := map[string][]string{
		"scan":      {"scan", project, "--json"},
		"check-app": {"check-app", "https://example.com/a", "-p", project, "--json"},
		"debug":     {"debug", "myapp://profile", "-p", project, "--json"},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			stdout, stderr, code := linkctl(t, args...)
			if code != 0 {
				t.Fatalf("exit code %d, stderr: %s", code, stderr)
			}
			if !json.Valid([]byte(stdout)) {
				t.Errorf("stdout is not valid JSON:\n%s", stdout)
			}
		})
	}
}

// xcodebuild would download the Swift packages of the project.
func TestProjectCommands_DoNotRunXcodebuild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake xcodebuild is a shell script")
	}
	dir := t.TempDir()
	called := filepath.Join(dir, "called")
	script := "#!/bin/sh\necho \"$@\" >> '" + called + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "xcodebuild"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	project := filepath.Join("testdata", "ios")
	for _, args := range [][]string{
		{"scan", project},
		{"check-app", "myapp://profile", "-p", project},
		{"debug", "myapp://profile", "-p", project},
	} {
		if stdout, stderr, code := linkctl(t, args...); code != 0 {
			t.Errorf("%v: exit code %d, stdout: %s, stderr: %s", args, code, stdout, stderr)
		}
	}
	if calls, err := os.ReadFile(called); err == nil {
		t.Errorf("xcodebuild was called with: %s", calls)
	}
}

func TestDebug_FailedCheckExitCode(t *testing.T) {
	stdout, stderr, code := linkctl(t, "debug", "other://profile", "-p", filepath.Join("testdata", "ios"))
	if code != 1 || !strings.Contains(stdout, "'other://' is NOT registered") {
		t.Errorf("exit code %d, stdout: %s, stderr: %s", code, stdout, stderr)
	}
}

func TestVersionFlag(t *testing.T) {
	stdout, stderr, code := linkctl(t, "--version")
	if code != 0 || !strings.HasPrefix(stdout, "linkctl version ") {
		t.Errorf("exit code %d, stdout: %q, stderr: %q", code, stdout, stderr)
	}
}

func TestError_PrintedOnce(t *testing.T) {
	stdout, stderr, code := linkctl(t, "scan", filepath.Join("testdata", "missing"))
	if code != 1 {
		t.Errorf("expected exit code 1, got %d", code)
	}
	if stdout != "" {
		t.Errorf("expected empty stdout, got: %q", stdout)
	}
	if got := strings.Count(stderr, "error: "); got != 1 || strings.Contains(stderr, "Usage:") {
		t.Errorf("expected a single error without usage, got: %q", stderr)
	}
}
