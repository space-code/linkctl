package debug

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"

	"github.com/space-code/linkctl/internal/debug"
	"github.com/space-code/linkctl/internal/parser"
	"github.com/space-code/linkctl/internal/reporter"
	"github.com/space-code/linkctl/pkg/cmdutil"
	"github.com/spf13/cobra"
)

type options struct {
	debug.Options

	asJSON bool
}

func NewCmdDebug(f *cmdutil.Factory) *cobra.Command {
	return newCmdDebug(f, nil)
}

func newCmdDebug(f *cmdutil.Factory, transport http.RoundTripper) *cobra.Command {
	opts := &options{}

	cmd := &cobra.Command{
		Use:   "debug [link]",
		Short: "Check a deep link, or all domains of a project, in the app and on the server",
		Long: `Runs the checks of check-app and validate for a deep link, then checks that the
apple-app-site-association file on the server lists the app and that its rules
('components' or 'paths') let the link open the app.

Without a link, checks every domain and custom scheme that the project registers and
lists the rules that open the app. It cannot know which links you use, so check the
important ones by passing them. Domains for shared passwords and passkeys
('webcredentials') are checked too: their file must list the app.

Devices load that file from Apple's CDN, so its copy there is compared too. A copy that
is out of date is a warning, because Apple updates it within 24 hours.

Custom schemes have no server side, so only the app is checked for them.

Exits with code 0 when no check fails (warnings are allowed), 1 otherwise.`,
		Example: `  linkctl debug --project ./MyApp.xcodeproj
  linkctl debug https://example.com/profile --project ./MyApp.xcodeproj
  linkctl debug https://example.com/profile -p . --target MyApp --configuration Release
  linkctl debug "myapp://profile" --json`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return runProject(f, transport, opts)
			}
			return run(f, transport, args[0], opts)
		},
	}

	cmd.Flags().StringVarP(&opts.Project, "project", "p", ".", "Path to .xcodeproj or a directory containing one")
	cmd.Flags().StringVarP(&opts.Target, "target", "t", "", "Xcode target name to check (default: all iOS app targets)")
	cmd.Flags().StringVarP(&opts.Configuration, "configuration", "c", "", "Xcode build configuration name (e.g. Debug, Release)")
	cmd.Flags().BoolVar(&opts.UseXcodebuild, "xcodebuild", false, "Read build settings with xcodebuild (requires Xcode, may download Swift packages)")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false, "Output results as JSON")

	return cmd
}

func run(f *cmdutil.Factory, transport http.RoundTripper, rawLink string, opts *options) error {
	link, err := parser.Parse(rawLink)
	if err != nil {
		return fmt.Errorf("invalid link: %w", err)
	}

	report, err := debug.Run(link, opts.Options, transport)
	if err != nil {
		return fmt.Errorf("debug: %w", err)
	}

	if opts.asJSON {
		if err := printJSON(f, report); err != nil {
			return err
		}
	} else {
		reporter.PrintDebugReport(f.IOStreams.Out, f.IOStreams.ColorScheme(), report)
	}

	if !report.OK {
		os.Exit(1)
	}
	return nil
}

func runProject(f *cmdutil.Factory, transport http.RoundTripper, opts *options) error {
	report, err := debug.RunProject(opts.Options, transport)
	if err != nil {
		return fmt.Errorf("debug: %w", err)
	}

	if opts.asJSON {
		if err := printJSON(f, report); err != nil {
			return err
		}
	} else {
		reporter.PrintProjectReport(f.IOStreams.Out, f.IOStreams.ColorScheme(), report)
	}

	if !report.OK {
		os.Exit(1)
	}
	return nil
}

func printJSON(f *cmdutil.Factory, report any) error {
	enc := json.NewEncoder(f.IOStreams.Out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		return fmt.Errorf("encoding JSON: %w", err)
	}
	return nil
}
