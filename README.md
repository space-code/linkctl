# linkctl

A command-line debugger for iOS deep links: universal links and custom URL schemes.

- **`scan`** lists every deep link pattern an Xcode project registers.
- **`check-app`** checks that a project is configured to handle a given link.
- **`validate`** checks the `apple-app-site-association` (AASA) file on the server.
- **`open`** opens a link in a booted iOS simulator.
- **`devices`** lists booted iOS simulators.
- **`cache-reset`** clears the universal links cache of a booted iOS simulator.

Android App Links are not supported yet.

## Installation

Download a binary for your platform from [Releases](https://github.com/space-code/linkctl/releases),
then make it executable and put it on your `PATH`:

```sh
chmod +x linkctl-darwin-arm64
mv linkctl-darwin-arm64 /usr/local/bin/linkctl
```

The macOS binaries are not notarized. If macOS blocks a binary downloaded with a browser, run
`xattr -d com.apple.quarantine /usr/local/bin/linkctl`.

Or build from source (requires Go 1.26 or later):

```sh
git clone https://github.com/space-code/linkctl.git
cd linkctl
make install   # installs to /usr/local/bin, override with INSTALL_PREFIX
```

### Requirements

| Command | Requirements |
| --- | --- |
| `scan`, `check-app` | Any platform. With Xcode installed, build settings are resolved by `xcodebuild`; otherwise they are read directly from the project file, without `.xcconfig` files. |
| `validate` | Network access |
| `open`, `devices`, `cache-reset` | macOS with Xcode |

## Usage

```sh
# What links does the app register?
linkctl scan ./MyApp.xcodeproj

# Is the app configured for this link?
linkctl check-app "myapp://profile" --project ./MyApp.xcodeproj
linkctl check-app https://example.com/profile -p . --target MyApp --configuration Debug

# Is the server configured for universal links?
linkctl validate https://example.com/profile

# Open the link in a simulator
linkctl open "myapp://profile"
linkctl open https://example.com/profile --device "iPhone 17"

# Make a simulator forget the cached AASA files
linkctl cache-reset --platform ios
linkctl cache-reset --platform ios --device "iPhone 17"
```

All of these commands, and `devices`, accept `--json`. Run `linkctl <command> --help` for all options.

### Exit codes

| Code | Meaning |
| --- | --- |
| `0` | The check passed (warnings are allowed), the link was opened, or the cache was reset |
| `1` | A check failed, `scan` found no links, or the command could not run |

### Limitations

- Without `--target`, `check-app` checks the iOS app targets only. Extensions, frameworks, watch
  apps and App Clips are checked when you name them.
- `validate` checks the AASA file itself. It does not check whether the link's path matches the
  rules in it.
- `validate` requests the file directly from your server, while iOS loads it through Apple's CDN,
  which may still serve an older version.
- `open` reports that the simulator accepted the link, not which app opened it.
- `cache-reset` clears the simulator's cache only. Apple's CDN may still serve an older AASA file
  afterwards.

## Development

```sh
make tools   # install the pinned dev tools with mise
make dev     # format, vet, lint, test, build
```

Pushing a `v*` tag builds the binaries and publishes a GitHub release.

## License

linkctl is available under the MIT license. See [LICENSE](LICENSE).
