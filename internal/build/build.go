package build

import "runtime/debug"

// Version is set at link time (-X .../internal/build.Version=v1.2.3). Builds
// without it, such as a plain `go build`, take the version from the module info.
var Version = ""

func init() {
	if Version != "" {
		return
	}
	Version = "dev"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		Version = info.Main.Version
	}
}
