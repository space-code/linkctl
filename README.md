<h1 align="center" style="margin-top: 0px;">linkctl</h1>

<p align="center">
<a href="https://github.com/space-code/linkctl/blob/main/LICENSE"><img alt="License" src="https://img.shields.io/github/license/space-code/linkctl?style=flat"></a>
<a href="https://github.com/space-code/linkctl/blob/main/go.mod"><img alt="Go Version" src="https://img.shields.io/github/go-mod/go-version/space-code/linkctl?style=flat"></a>
<a href="https://github.com/space-code/linkctl/actions/workflows/main.yml"><img alt="CI" src="https://github.com/space-code/linkctl/actions/workflows/main.yml/badge.svg?branch=main"></a>
</p>

## Description

linkctl is a command-line debugger for iOS deep links: universal links and custom URL schemes. It checks the Xcode project, the server and the simulator, so you can find out which of them keeps a link from opening your app.

Android App Links are not supported yet.

## Features

- **Project Scan** - Lists every deep link pattern an Xcode project registers
- **App Configuration Check** - Checks that a project is configured to handle a given link
- **Server Validation** - Checks the `apple-app-site-association` (AASA) file on the server
- **End-to-End Debugging** - Checks the app, the server and whether they agree on a link, in one command
- **Simulator Control** - Opens links in a booted iOS simulator and clears its universal links cache
- **Scriptable** - JSON output and exit codes for scripts and CI
- **Cross-Platform** - Project and server checks also run on Linux and Windows

## Table of Contents

- [Requirements](#requirements)
- [Installation](#installation)
  - [Homebrew](#homebrew)
  - [Prebuilt Binaries](#prebuilt-binaries)
  - [Build from Source](#build-from-source)
- [Quick Start](#quick-start)
- [Usage](#usage)
  - [Check the Whole Project](#check-the-whole-project)
  - [Debug a Link](#debug-a-link)
  - [Scan a Project](#scan-a-project)
  - [Check the App Configuration](#check-the-app-configuration)
  - [Validate the Server](#validate-the-server)
  - [Work with Simulators](#work-with-simulators)
  - [Read Build Settings with Xcode](#read-build-settings-with-xcode)
- [Commands](#commands)
- [Scripting and CI](#scripting-and-ci)
  - [GitHub Actions](#github-actions)
- [Limitations](#limitations)
- [Communication](#communication)
- [Contributing](#contributing)
  - [Development Setup](#development-setup)
- [Author](#author)
- [License](#license)

## Requirements

| Command | Requirements |
|---------|--------------|
| `scan`, `check-app` | Any platform, Xcode is not needed. Build settings are read from the project and its `.xcconfig` files, so nothing is built and no Swift packages are downloaded. With [`--xcodebuild`](#read-build-settings-with-xcode), macOS with Xcode. |
| `validate` | Any platform with network access |
| `debug` | Same as `check-app`, and network access for universal links |
| `open`, `devices`, `cache-reset` | macOS with Xcode |

Building from source requires Go 1.26 or later.

## Installation

### Homebrew

On macOS and Linux:

```sh
brew install space-code/tap/linkctl
```

To update, run `brew upgrade linkctl`. The formula is in [space-code/homebrew-tap](https://github.com/space-code/homebrew-tap).

### Prebuilt Binaries

Download a binary for your platform from [Releases](https://github.com/space-code/linkctl/releases), then make it executable and put it on your `PATH`:

```sh
chmod +x linkctl-darwin-arm64
mv linkctl-darwin-arm64 /usr/local/bin/linkctl
```

The macOS binaries are not notarized. If macOS blocks a binary downloaded with a browser, run:

```sh
xattr -d com.apple.quarantine /usr/local/bin/linkctl
```

### Build from Source

```sh
git clone https://github.com/space-code/linkctl.git
cd linkctl
make install   # installs to /usr/local/bin, override with INSTALL_PREFIX
```

## Quick Start

```sh
# Do all domains of the project open the app?
linkctl debug --project ./MyApp.xcodeproj

# Are the app and the server configured for this link?
linkctl debug https://example.com/profile --project ./MyApp.xcodeproj

# Open the link in a booted simulator
linkctl open https://example.com/profile
```

## Usage

### Check the Whole Project

Without a link, `debug` checks every domain and custom scheme that the project registers, and lists the links that open the app:

```sh
linkctl debug --project ./MyApp.xcodeproj
```

```
 🎯 MyApp

  ✓  URL Schemes  myapp

  ✗  example.com
     ✗  AASA  AASA HTTP status 404 (expected 200) at https://www.example.com/.well-known/apple-app-site-association, redirected from example.com

  ✓  link.example.com
     ✓  App ID     'ABCDE12345.com.example.myapp' is listed in AASA on link.example.com
     ✓  Rules      These links open the app: /invite/*
     ✓  Apple CDN  Devices load AASA from Apple CDN, it has the same rules for the app
```

It cannot know which links you use, so check the important ones as described below.

Domains with the `webcredentials:` prefix, which share passwords and passkeys with the app, are checked too: their AASA file must list the app in `webcredentials.apps`.

### Debug a Link

Run the checks of `check-app` and `validate` together, then check that the AASA file lists your app and that its rules (`components` or `paths`) let the link open it:

```sh
linkctl debug https://example.com/profile --project ./MyApp.xcodeproj
linkctl debug https://example.com/profile -p . --target MyApp --configuration Release
```

This finds problems that neither side shows on its own:

```
  ✓  [MyApp] App ID     'ABCDE12345.com.example.myapp' is listed in AASA on example.com
  ✗  [MyApp] Link Path  '/profile' is excluded by the rule {"/":"/profile","exclude":true}
        ↳ The link opens in the browser. The first matching rule wins, put a rule that allows the link before this one
```

Devices load the AASA file from Apple's CDN, not from your server. `debug` also checks the copy there and warns when an older version changes the result.

Custom schemes have no server side, so only the app is checked for them.

### Scan a Project

List the links an app registers. The path can be an `.xcodeproj` or a directory containing one, and defaults to the current directory:

```sh
linkctl scan ./MyApp.xcodeproj
```

```
  MyApp
  ├── Associated Domains:  applinks:example.com
  ├── URL Schemes:         myapp
  ├── Entitlements:        MyApp.entitlements
  └── Info.plist:          Info.plist

  Universal Link    https://example.com/**                     → MyApp
  Custom Scheme     myapp://**                                 → MyApp
```

### Check the App Configuration

Check entitlements and associated domains for universal links, or `Info.plist` and URL types for custom schemes. No simulator is needed:

```sh
linkctl check-app "myapp://profile" --project ./MyApp.xcodeproj
linkctl check-app https://example.com/profile -p . --target MyApp --configuration Debug
```

When a check fails, linkctl suggests a fix:

```
  ✗  [MyApp] Scheme Registered  Scheme 'other://' is NOT registered
        ↳ Add 'other' to CFBundleURLSchemes in Info.plist
```

### Validate the Server

Fetch the AASA file and check the SSL certificate, redirects, HTTP status, content type, file size and JSON structure:

```sh
linkctl validate https://example.com/profile
```

### Work with Simulators

```sh
# List booted simulators
linkctl devices

# Open a link
linkctl open "myapp://profile"
linkctl open https://example.com/profile --device "iPhone 17"

# Make a simulator forget the cached AASA files
linkctl cache-reset --platform ios
linkctl cache-reset --platform ios --device "iPhone 17"
```

`--device` accepts a name or a UDID and is required when several simulators are booted.

### Read Build Settings with Xcode

By default, `scan`, `check-app` and `debug` read the project and its `.xcconfig` files themselves. This is fast, works without Xcode and does not download Swift packages.

Some values are known only to Xcode, such as `$(SDK_VERSION)`. If a check reports a variable like this as unresolved, add `--xcodebuild` to take all build settings from Xcode:

```sh
linkctl debug --project ./MyApp.xcodeproj --xcodebuild
```

linkctl then runs `xcodebuild -showBuildSettings`:

- It requires macOS with Xcode.
- It does not build the app, but Xcode resolves the Swift packages of the project first and downloads those that are not cached. This can take a while on a CI machine.
- If `xcodebuild` fails, the command prints its error and exits with code `1`.

## Commands

| Command | Description | Example |
|---------|-------------|---------|
| `debug` | Checks a link in the project, on the server, and between the two. Without a link, checks all domains of the project | `linkctl debug https://example.com/profile -p .` |
| `scan` | Lists every deep link pattern an Xcode project registers | `linkctl scan ./MyApp.xcodeproj` |
| `check-app` | Checks that a project is configured to handle a given link | `linkctl check-app "myapp://profile" -p .` |
| `validate` | Checks the AASA file on the server | `linkctl validate https://example.com/profile` |
| `open` | Opens a link in a booted iOS simulator | `linkctl open "myapp://profile"` |
| `devices` | Lists booted iOS simulators | `linkctl devices` |
| `cache-reset` | Clears the universal links cache of a booted iOS simulator | `linkctl cache-reset --platform ios` |
| `version` | Shows the linkctl version | `linkctl version` |

Run `linkctl <command> --help` for all options.

## Scripting and CI

Every command except `version` accepts `--json`:

```sh
linkctl scan ./MyApp.xcodeproj --json | jq -r '.registered_links[].pattern'
```

Exit codes let a script or a CI job stop on a broken configuration:

| Code | Meaning |
|------|---------|
| `0` | The check passed (warnings are allowed), the link was opened, or the cache was reset |
| `1` | A check failed, `scan` found no links, or the command could not run |

### GitHub Actions

This workflow fails when the project or the server stops supporting a link. The scheduled run catches server changes that happen without a commit:

```yaml
name: deep-links

on:
  pull_request:
  schedule:
    - cron: '0 6 * * *'

permissions:
  contents: read

env:
  LINKCTL_VERSION: v0.1.0

jobs:
  deep-links:
    runs-on: macos-latest
    steps:
      - uses: actions/checkout@v7

      - name: Install linkctl
        env:
          BINARY: linkctl-darwin-arm64
        run: |
          mkdir -p "$RUNNER_TEMP/bin" && cd "$RUNNER_TEMP/bin"
          url="https://github.com/space-code/linkctl/releases/download/$LINKCTL_VERSION"
          curl -fsSL --remote-name-all "$url/$BINARY" "$url/checksums.txt"
          grep " $BINARY\$" checksums.txt | shasum -a 256 -c -
          install -m 755 "$BINARY" linkctl
          echo "$PWD" >> "$GITHUB_PATH"

      - name: Check the links
        run: |
          linkctl debug --project ./MyApp.xcodeproj
          linkctl debug https://example.com/profile --project ./MyApp.xcodeproj
```

Set `LINKCTL_VERSION` to the [release](https://github.com/space-code/linkctl/releases) you want to use.

`ubuntu-latest` with `BINARY: linkctl-linux-amd64` also works. If a tool such as CocoaPods or XcodeGen creates the project or its `.xcconfig` files, run it before linkctl.

These checks cover the configuration that lets a link open the app. To check which screen the app shows, use UI tests.

## Limitations

- Without `--target`, `check-app` and `debug` check the iOS app targets only. Extensions, frameworks, watch apps and App Clips are checked when you name them.
- Build settings are read without Xcode by default, so values that only Xcode knows are reported as unknown, such as a bundle ID with `$(SDK_VERSION)`, and conditions for one SDK version, such as `[sdk=iphoneos18.0]`, are ignored. Use [`--xcodebuild`](#read-build-settings-with-xcode) if the project needs them. Conditions for one architecture, such as `[arch=arm64]`, are ignored in both cases.
- `validate` checks the AASA file itself. It does not check whether the link's path matches the rules in it, use `debug` for that.
- `validate` requests the file directly from your server, while iOS loads it through Apple's CDN, which may still serve an older version. `debug` checks both and warns when the results differ.
- `open` reports that the simulator accepted the link, not which app opened it.
- `cache-reset` clears the simulator's cache only. Apple's CDN may still serve an older AASA file afterwards.

## Communication

- 🐛 **Found a bug?** [Open an issue](https://github.com/space-code/linkctl/issues/new)
- 💡 **Have a feature request?** [Open an issue](https://github.com/space-code/linkctl/issues/new)
- 🔒 **Security issue?** Email nv3212@gmail.com

## Contributing

Contributions are welcome! Open an issue to discuss a bug or an idea, or send a pull request.

### Development Setup

Bootstrap the development environment (requires [mise](https://mise.jdx.dev)):

```sh
make tools           # install the pinned dev tools
make install-hooks   # install the pre-commit hook
```

Before opening a pull request, run the full development cycle:

```sh
make dev   # format, vet, lint, test, build
```

Pushing a `v*` tag builds the binaries and publishes a GitHub release.

## Author

**Nikita Vasilev**
- Email: nv3212@gmail.com
- GitHub: [@ns-vasilev](https://github.com/ns-vasilev)

## License

linkctl is released under the MIT license. See [LICENSE](LICENSE) for details.

---

<div align="center">

**[⬆ back to top](#linkctl)**

Made with ❤️ by [space-code](https://github.com/space-code)

</div>
